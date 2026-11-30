//go:build unit

package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func outcomeAccount(id int64) *Account {
	return &Account{ID: id, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
}

// The backend a punishment names must come from the caller, not from the
// account type. Inferring it is what let a codex refusal pause an
// account's other image backends.
func TestApplyImageBackendOutcome_AttributesToContextBackend(t *testing.T) {
	accounts := &modelNotFoundAccountRepoStub{}
	quota := &fakeImageQuotaRepo{}
	svc := &OpenAIGatewayService{accountRepo: accounts, imageQuotaRepo: quota}
	resetAt := time.Now().Add(time.Hour)

	err := svc.applyImageBackendOutcome(
		WithImageBackendID(context.Background(), ImageBackendChatGPTWeb),
		outcomeAccount(701), ImageErrQuotaExhausted, resetAt, "web_spent",
	)
	require.NoError(t, err)

	require.Len(t, quota.upserts, 1)
	require.Equal(t, ImageBackendChatGPTWeb, quota.upserts[0].BackendID)
	require.Equal(t, ImageQuotaKindWebImage, quota.upserts[0].QuotaKind,
		"quota kind follows the backend, never the account type")
	require.Equal(t, 0, *quota.upserts[0].Remaining)
	require.Equal(t, "web_spent", quota.upserts[0].LastErrorCode)
}

// Without a backend on the context — the router is off, or this is a
// legacy path — attribution falls back to today's inference, so behaviour
// with the router disabled is unchanged.
func TestApplyImageBackendOutcome_FallsBackToLegacyInference(t *testing.T) {
	accounts := &modelNotFoundAccountRepoStub{}
	quota := &fakeImageQuotaRepo{}
	svc := &OpenAIGatewayService{accountRepo: accounts, imageQuotaRepo: quota}

	require.NoError(t, svc.applyImageBackendOutcome(
		context.Background(), outcomeAccount(702), ImageErrRateLimited, time.Now().Add(time.Hour), "throttled",
	))

	require.Len(t, quota.upserts, 1)
	require.Equal(t, ImageBackendOpenAICodexDirect, quota.upserts[0].BackendID)
	require.Equal(t, ImageQuotaKindCodexImage, quota.upserts[0].QuotaKind)
}

// The legacy account-level cooldown keeps being written, because it stays
// authoritative while the router is disabled.
func TestApplyImageBackendOutcome_StillWritesLegacyCooldown(t *testing.T) {
	accounts := &modelNotFoundAccountRepoStub{}
	svc := &OpenAIGatewayService{accountRepo: accounts, imageQuotaRepo: &fakeImageQuotaRepo{}}
	resetAt := time.Now().Add(30 * time.Minute)

	require.NoError(t, svc.applyImageBackendOutcome(
		context.Background(), outcomeAccount(703), ImageErrPlanForbidden, resetAt, openAIImagePlanForbiddenReason,
	))

	require.Len(t, accounts.modelRateLimitCalls, 1)
	require.Equal(t, openAIImageGenerationRateLimitKey, accounts.modelRateLimitCalls[0].scope)
	require.Equal(t, openAIImagePlanForbiddenReason, accounts.modelRateLimitCalls[0].reason)
	require.WithinDuration(t, resetAt, accounts.modelRateLimitCalls[0].resetAt, time.Second)
}

// Classes that are not an image pause must not touch account state at all.
func TestApplyImageBackendOutcome_NonPausingClassesWriteNothing(t *testing.T) {
	for _, class := range []ImageErrorClass{ImageErrAuthInvalid, ImageErrRequestInvalid, ImageErrTransient} {
		accounts := &modelNotFoundAccountRepoStub{}
		quota := &fakeImageQuotaRepo{}
		svc := &OpenAIGatewayService{accountRepo: accounts, imageQuotaRepo: quota}

		require.NoError(t, svc.applyImageBackendOutcome(
			context.Background(), outcomeAccount(704), class, time.Now().Add(time.Hour), "x",
		))
		require.Empty(t, quota.upserts, "class %s must not pause a backend", class)
		require.Empty(t, accounts.modelRateLimitCalls, "class %s must not cool the account", class)
	}
}

func TestImageQuotaKindForBackend(t *testing.T) {
	require.Equal(t, ImageQuotaKindAPIPayg, imageQuotaKindForBackend(ImageBackendOpenAIAPI))
	require.Equal(t, ImageQuotaKindCodexImage, imageQuotaKindForBackend(ImageBackendOpenAICodexDirect))
	require.Equal(t, ImageQuotaKindCodexImage, imageQuotaKindForBackend(ImageBackendOpenAIResponses))
	require.Equal(t, ImageQuotaKindWebImage, imageQuotaKindForBackend(ImageBackendChatGPTWeb))
	require.Equal(t, ImageQuotaKindExcelBPSImage, imageQuotaKindForBackend(ImageBackendExcelBPS))
	require.Equal(t, "", imageQuotaKindForBackend("nope"))
}

// Writer parity: every punish site must record a per-backend window, not
// only the legacy key. The balance and OAuth-unavailable paths wrote only
// the key, which is why the legacy veto could not simply be removed.
func TestImagePunishSites_AllRecordAQuotaWindow(t *testing.T) {
	t.Run("plan_forbidden", func(t *testing.T) {
		accounts := &modelNotFoundAccountRepoStub{}
		quota := &fakeImageQuotaRepo{}
		limits := &RateLimitService{accountRepo: accounts}
		limits.imageQuotaRepo = quota

		handled := limits.HandleOpenAIImagePlanForbidden(
			WithOpenAIImageGenerationIntent(context.Background()),
			outcomeAccount(711), http.StatusForbidden, openAIImagesPlanForbiddenBody,
		)
		require.True(t, handled)
		require.Len(t, quota.upserts, 1)
		require.Equal(t, openAIImagePlanForbiddenReason, quota.upserts[0].LastErrorCode)
	})

	t.Run("insufficient_balance", func(t *testing.T) {
		accounts := &modelNotFoundAccountRepoStub{}
		quota := &fakeImageQuotaRepo{}
		svc := &OpenAIGatewayService{accountRepo: accounts, imageQuotaRepo: quota}

		svc.coolOpenAIImagesInsufficientBalance(context.Background(), outcomeAccount(712))

		require.Len(t, quota.upserts, 1, "balance cooldown must record a window")
		require.Len(t, accounts.modelRateLimitCalls, 1, "and keep the legacy cooldown")
	})

	t.Run("oauth_tool_unavailable", func(t *testing.T) {
		accounts := &modelNotFoundAccountRepoStub{}
		quota := &fakeImageQuotaRepo{}
		svc := &OpenAIGatewayService{accountRepo: accounts, imageQuotaRepo: quota}

		svc.coolOpenAIImagesOAuthTool(context.Background(), outcomeAccount(713))

		require.Len(t, quota.upserts, 1, "oauth-unavailable cooldown must record a window")
		require.Len(t, accounts.modelRateLimitCalls, 1, "and keep the legacy cooldown")
	})
}

// A chatgpt_web quota refusal belongs to that backend only.
func TestChatGPTWebQuotaError_RecordsWebWindowOnly(t *testing.T) {
	accounts := &modelNotFoundAccountRepoStub{}
	quota := &fakeImageQuotaRepo{}
	svc := &OpenAIGatewayService{accountRepo: accounts, imageQuotaRepo: quota}

	require.NoError(t, svc.applyImageBackendOutcome(
		WithImageBackendID(context.Background(), ImageBackendChatGPTWeb),
		outcomeAccount(714), ImageErrQuotaExhausted,
		time.Now().Add(chatgptWebQuotaCooldown), chatgptWebQuotaExhaustedReason,
	))

	require.Len(t, quota.upserts, 1)
	require.Equal(t, ImageBackendChatGPTWeb, quota.upserts[0].BackendID)
	require.NotEqual(t, ImageBackendOpenAICodexDirect, quota.upserts[0].BackendID,
		"a web refusal must never be attributed to codex")
}

// The router names the backend on the request context; account-state
// writes happen on a derived context built by openAIAccountStateContext.
// That derivation must keep values, or every punishment silently falls
// back to the codex inference.
func TestImageBackendID_SurvivesAccountStateContext(t *testing.T) {
	ctx := WithImageBackendID(context.Background(), ImageBackendExcelBPS)
	stateCtx, cancel := openAIAccountStateContext(ctx)
	defer cancel()

	require.Equal(t, ImageBackendExcelBPS, imageBackendIDFromContext(stateCtx),
		"account-state context must carry backend attribution")
}

// chatgpt_web must not write the shared account-level cooldown: that key
// holds one reset_at for every backend, so a short web cooldown would
// overwrite codex's longer plan-forbidden one and ground codex.
func TestApplyImageBackendOutcome_WebBackendSkipsLegacyCooldown(t *testing.T) {
	accounts := &modelNotFoundAccountRepoStub{}
	quota := &fakeImageQuotaRepo{}
	svc := &OpenAIGatewayService{accountRepo: accounts, imageQuotaRepo: quota}

	require.NoError(t, svc.applyImageBackendOutcome(
		WithImageBackendID(context.Background(), ImageBackendChatGPTWeb),
		outcomeAccount(721), ImageErrQuotaExhausted, time.Now().Add(time.Hour), "web_spent",
	))

	require.Len(t, quota.upserts, 1, "the web window is still recorded")
	require.Equal(t, ImageBackendChatGPTWeb, quota.upserts[0].BackendID)
	require.Empty(t, accounts.modelRateLimitCalls,
		"the shared account-level cooldown belongs to router-off backends only")
}

// Codex keeps writing it, because the router-off path reads it.
func TestApplyImageBackendOutcome_CodexKeepsLegacyCooldown(t *testing.T) {
	accounts := &modelNotFoundAccountRepoStub{}
	quota := &fakeImageQuotaRepo{}
	svc := &OpenAIGatewayService{accountRepo: accounts, imageQuotaRepo: quota}

	require.NoError(t, svc.applyImageBackendOutcome(
		WithImageBackendID(context.Background(), ImageBackendOpenAICodexDirect),
		outcomeAccount(722), ImageErrPlanForbidden, time.Now().Add(6*time.Hour), openAIImagePlanForbiddenReason,
	))

	require.Len(t, quota.upserts, 1)
	require.Len(t, accounts.modelRateLimitCalls, 1)
}
