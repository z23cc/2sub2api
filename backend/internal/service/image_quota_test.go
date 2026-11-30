//go:build unit

package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type fakeImageQuotaRepo struct {
	consumes []ImageQuotaConsume
	upserts  []ImageQuotaObservation
}

func (f *fakeImageQuotaRepo) ConsumeImageQuota(_ context.Context, c ImageQuotaConsume) error {
	f.consumes = append(f.consumes, c)
	return nil
}

func (f *fakeImageQuotaRepo) UpsertImageQuotaWindow(_ context.Context, o ImageQuotaObservation) error {
	f.upserts = append(f.upserts, o)
	return nil
}

func (f *fakeImageQuotaRepo) GetImageQuotaWindow(_ context.Context, _ int64, _, _ string) (*AccountImageQuotaWindow, error) {
	return nil, nil
}

func TestObserveImageQuotaSuccessMapsBackends(t *testing.T) {
	cases := []struct {
		name        string
		account     *Account
		endpoint    string
		wantBackend string
		wantKind    string
	}{
		{"api key", &Account{ID: 401, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, "/v1/images/generations", ImageBackendOpenAIAPI, ImageQuotaKindAPIPayg},
		{"oauth direct", &Account{ID: 402, Platform: PlatformOpenAI, Type: AccountTypeOAuth}, "/backend-api/codex/images/generations", ImageBackendOpenAICodexDirect, ImageQuotaKindCodexImage},
		{"oauth responses", &Account{ID: 403, Platform: PlatformOpenAI, Type: AccountTypeOAuth}, "/backend-api/codex/responses", ImageBackendOpenAIResponses, ImageQuotaKindCodexImage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &fakeImageQuotaRepo{}
			svc := &OpenAIGatewayService{imageQuotaRepo: repo}
			svc.observeImageQuotaSuccess(context.Background(), tc.account, &OpenAIForwardResult{ImageCount: 2, UpstreamEndpoint: tc.endpoint})
			require.Len(t, repo.consumes, 1)
			got := repo.consumes[0]
			require.Equal(t, tc.account.ID, got.AccountID)
			require.Equal(t, tc.wantBackend, got.BackendID)
			require.Equal(t, tc.wantKind, got.QuotaKind)
			require.Equal(t, 2, got.Images)
		})
	}

	// No images or non-OpenAI accounts report nothing.
	repo := &fakeImageQuotaRepo{}
	svc := &OpenAIGatewayService{imageQuotaRepo: repo}
	svc.observeImageQuotaSuccess(context.Background(), &Account{ID: 404, Platform: PlatformOpenAI, Type: AccountTypeOAuth}, &OpenAIForwardResult{ImageCount: 0})
	svc.observeImageQuotaSuccess(context.Background(), &Account{ID: 405, Platform: PlatformAnthropic, Type: AccountTypeOAuth}, &OpenAIForwardResult{ImageCount: 1})
	require.Empty(t, repo.consumes)
}

func TestImageQuotaHandlersZeroRemaining(t *testing.T) {
	t.Run("plan forbidden", func(t *testing.T) {
		repo := &modelNotFoundAccountRepoStub{}
		quota := &fakeImageQuotaRepo{}
		limits := &RateLimitService{accountRepo: repo, imageQuotaRepo: quota}
		account := &Account{ID: 406, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
		before := time.Now()
		handled := limits.HandleOpenAIImagePlanForbidden(WithOpenAIImageGenerationIntent(context.Background()), account, http.StatusForbidden, openAIImagesPlanForbiddenBody)
		require.True(t, handled)
		require.Len(t, quota.upserts, 1)
		got := quota.upserts[0]
		require.Equal(t, account.ID, got.AccountID)
		require.Equal(t, ImageBackendOpenAICodexDirect, got.BackendID)
		require.Equal(t, ImageQuotaKindCodexImage, got.QuotaKind)
		require.NotNil(t, got.Remaining)
		require.Equal(t, 0, *got.Remaining)
		require.Equal(t, openAIImagePlanForbiddenReason, got.LastErrorCode)
		require.NotNil(t, got.ResetsAt)
		require.WithinDuration(t, before.Add(6*time.Hour), *got.ResetsAt, 5*time.Second)
	})

	t.Run("image rate limit", func(t *testing.T) {
		repo := &modelNotFoundAccountRepoStub{}
		quota := &fakeImageQuotaRepo{}
		limits := &RateLimitService{accountRepo: repo, imageQuotaRepo: quota}
		account := &Account{ID: 407, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
		body := []byte(`{"error":{"type":"rate_limit_exceeded","message":"Rate limit reached for gpt-image-2-codex (for limit gpt-image) on input-images per min. Please try again in 2s."}}`)
		before := time.Now()
		handled := limits.HandleOpenAIImageRateLimit(context.Background(), account, http.StatusTooManyRequests, http.Header{}, body)
		require.True(t, handled)
		require.Len(t, quota.upserts, 1)
		got := quota.upserts[0]
		require.Equal(t, 0, *got.Remaining)
		require.Equal(t, openAIImageRateLimitReason, got.LastErrorCode)
		require.WithinDuration(t, before.Add(2*time.Second), *got.ResetsAt, time.Second)
	})

	t.Run("capability loss", func(t *testing.T) {
		repo := &modelNotFoundAccountRepoStub{}
		quota := &fakeImageQuotaRepo{}
		limits := &RateLimitService{accountRepo: repo, imageQuotaRepo: quota}
		account := &Account{ID: 408, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
		body := []byte(`{"error":{"message":"Tool choice 'image_generation' not found in 'tools' parameter.","param":"tool_choice","type":"invalid_request_error"}}`)
		handled := limits.HandleOpenAIImageCapabilityLoss(context.Background(), account, http.StatusBadRequest, body)
		require.True(t, handled)
		require.Len(t, quota.upserts, 1)
		require.Equal(t, 0, *quota.upserts[0].Remaining)
		require.Equal(t, openAIImageCapabilityLossReason, quota.upserts[0].LastErrorCode)
	})
}

func TestImageQuotaExhausted(t *testing.T) {
	now := time.Now()
	zero := 0
	three := 3
	future := now.Add(time.Hour)
	past := now.Add(-time.Hour)

	require.False(t, ImageQuotaExhausted(nil, now))
	require.False(t, ImageQuotaExhausted(&AccountImageQuotaWindow{AccountID: 1}, now), "unknown remaining must not block")
	require.False(t, ImageQuotaExhausted(&AccountImageQuotaWindow{Remaining: &three}, now))
	require.True(t, ImageQuotaExhausted(&AccountImageQuotaWindow{Remaining: &zero, ResetsAt: &future}, now))
	require.True(t, ImageQuotaExhausted(&AccountImageQuotaWindow{Remaining: &zero}, now), "exhausted with unknown reset stays exhausted")
	require.False(t, ImageQuotaExhausted(&AccountImageQuotaWindow{Remaining: &zero, ResetsAt: &past}, now), "reset already passed")
	require.False(t, ImageQuotaExhausted(&AccountImageQuotaWindow{Remaining: &zero, ResetsAt: &future, Confidence: ImageQuotaConfidenceStale}, now), "stale observations must not block")
}
