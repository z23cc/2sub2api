//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// gateQuotaRepo serves windows keyed by backend so a test can exhaust one
// backend and leave another usable.
type gateQuotaRepo struct {
	fakeImageQuotaRepo
	exhausted map[string]bool
}

func (r *gateQuotaRepo) GetImageQuotaWindow(_ context.Context, accountID int64, backendID, quotaKind string) (*AccountImageQuotaWindow, error) {
	if !r.exhausted[backendID] {
		return nil, nil // unknown remaining never blocks (D4)
	}
	zero := 0
	future := time.Now().Add(time.Hour)
	return &AccountImageQuotaWindow{
		AccountID: accountID, BackendID: backendID, QuotaKind: quotaKind,
		Remaining: &zero, ResetsAt: &future, Confidence: ImageQuotaConfidenceAuthoritative,
	}, nil
}

func gateService(repo *gateQuotaRepo) *OpenAIGatewayService {
	return &OpenAIGatewayService{imageQuotaRepo: repo, settingService: routerEnabledSettingService()}
}

func gateAccount(id int64) *Account {
	return &Account{ID: id, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
}

// Group 2 shape: no policy, so codex is the only candidate and an
// exhausted codex window still rules the account out — the same decision
// the legacy account-level cooldown made. This is the backward
// compatibility the whole change rests on.
func TestImageBackendGate_NoPolicyStillBlocksOnCodex(t *testing.T) {
	repo := &gateQuotaRepo{exhausted: map[string]bool{ImageBackendOpenAICodexDirect: true}}
	svc := gateService(repo)
	ctx := svc.WithImageBackendGate(context.Background(), &Group{ID: 2}, &OpenAIImagesRequest{Model: "gpt-image-2"})

	gate := imageBackendGateFromContext(ctx)
	require.NotNil(t, gate, "router is enabled, so a gate must exist")
	require.Equal(t, []string{ImageBackendOpenAICodexDirect}, gate.candidateIDs(gateAccount(801), "gpt-image-2"))
	require.True(t, gate.allBackendsPaused(ctx, gateAccount(801), "gpt-image-2"))
	require.Equal(t, "image_quota_exhausted", openAIImageRequestRejection(ctx, gateAccount(801), "gpt-image-2"))
}

// Group 3 shape: chatgpt_web is ordered, so a spent codex window must not
// ground the account. This is the defect that blocked the whole rollout.
func TestImageBackendGate_CodexExhaustionDoesNotGroundWebBackend(t *testing.T) {
	repo := &gateQuotaRepo{exhausted: map[string]bool{ImageBackendOpenAICodexDirect: true}}
	svc := gateService(repo)
	group := &Group{ID: 3, ImageBackendPolicy: map[string][]string{
		"order": {ImageBackendChatGPTWeb, ImageBackendOpenAICodexDirect},
	}}
	ctx := svc.WithImageBackendGate(context.Background(), group, &OpenAIImagesRequest{Model: "gpt-image-2"})

	gate := imageBackendGateFromContext(ctx)
	require.Equal(t, ImageBackendChatGPTWeb, gate.candidateIDs(gateAccount(802), "gpt-image-2")[0])
	require.False(t, gate.allBackendsPaused(ctx, gateAccount(802), "gpt-image-2"),
		"chatgpt_web is still usable, so the account stays schedulable")
	require.Equal(t, "", openAIImageRequestRejection(ctx, gateAccount(802), "gpt-image-2"))
}

// Both spent means genuinely out.
func TestImageBackendGate_AllBackendsExhaustedBlocks(t *testing.T) {
	repo := &gateQuotaRepo{exhausted: map[string]bool{
		ImageBackendOpenAICodexDirect: true, ImageBackendChatGPTWeb: true,
	}}
	svc := gateService(repo)
	group := &Group{ID: 3, ImageBackendPolicy: map[string][]string{
		"order": {ImageBackendChatGPTWeb, ImageBackendOpenAICodexDirect},
	}}
	ctx := svc.WithImageBackendGate(context.Background(), group, &OpenAIImagesRequest{Model: "gpt-image-2"})

	require.True(t, imageBackendGateFromContext(ctx).allBackendsPaused(ctx, gateAccount(803), "gpt-image-2"))
	require.Equal(t, "image_quota_exhausted", openAIImageRequestRejection(ctx, gateAccount(803), "gpt-image-2"))
}

// With the router off no gate is built, so the legacy account-level
// cooldown keeps deciding exactly as before.
func TestImageBackendGate_RouterDisabledKeepsLegacyPath(t *testing.T) {
	svc := &OpenAIGatewayService{imageQuotaRepo: &gateQuotaRepo{}}
	ctx := svc.WithImageBackendGate(context.Background(), &Group{ID: 2}, &OpenAIImagesRequest{Model: "gpt-image-2"})
	require.Nil(t, imageBackendGateFromContext(ctx), "no gate while the router is off")

	account := gateAccount(804)
	setAccountModelRateLimitSnapshot(account, openAIImageGenerationRateLimitKey,
		time.Now().Add(time.Hour), openAIImagePlanForbiddenReason, time.Now())
	account.Credentials = map[string]any{"model_mapping": map[string]any{"gpt-image-2": "gpt-image-2"}}

	require.Equal(t, "image_model_rate_limited",
		openAIImageRequestRejection(WithOpenAIImagesEndpoint(ctx), account, "gpt-image-2"))
}

// Account selection runs before the request is always parsed; a missing
// parsed request must not collapse the candidate set and block everyone.
func TestImageBackendGate_ToleratesMissingParsedRequest(t *testing.T) {
	repo := &gateQuotaRepo{}
	svc := gateService(repo)
	ctx := svc.WithImageBackendGate(context.Background(), &Group{ID: 3, ImageBackendPolicy: map[string][]string{
		"order": {ImageBackendChatGPTWeb},
	}}, nil)

	gate := imageBackendGateFromContext(ctx)
	require.NotEmpty(t, gate.candidateIDs(gateAccount(805), "gpt-image-2"))
	require.False(t, gate.allBackendsPaused(ctx, gateAccount(805), "gpt-image-2"))
}

// The shared account-level image cooldown reaches the scheduler through
// the model rate-limit key list too, not only through the image gates.
// In the router phase it must drop out there as well, or a codex refusal
// still grounds the account under the generic "model_rate_limited" reason.
func TestModelRateLimitKeys_DropImageCooldownInRouterPhase(t *testing.T) {
	account := gateAccount(806)
	account.Credentials = map[string]any{"model_mapping": map[string]any{"gpt-image-2": "gpt-image-2"}}

	legacyCtx := WithOpenAIImagesEndpoint(WithOpenAIImageGenerationIntent(context.Background()))
	require.Contains(t, account.modelRateLimitKeysForRequest(legacyCtx, "gpt-image-2"),
		openAIImageGenerationRateLimitKey, "router off: the shared cooldown still applies")

	svc := gateService(&gateQuotaRepo{})
	gatedCtx := svc.WithImageBackendGate(legacyCtx, &Group{ID: 3, ImageBackendPolicy: map[string][]string{
		"order": {ImageBackendChatGPTWeb},
	}}, &OpenAIImagesRequest{Model: "gpt-image-2"})
	require.NotContains(t, account.modelRateLimitKeysForRequest(gatedCtx, "gpt-image-2"),
		openAIImageGenerationRateLimitKey, "router on: per-backend windows decide instead")
}
