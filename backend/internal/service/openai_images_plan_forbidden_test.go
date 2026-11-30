//go:build unit

package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

var openAIImagesPlanForbiddenBody = []byte(`{"detail":"Forbidden"}`)

func TestIsOpenAIImagesPlanForbidden(t *testing.T) {
	oauth := &Account{ID: 301, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	imageCtx := WithOpenAIImageGenerationIntent(context.Background())

	require.True(t, isOpenAIImagesPlanForbidden(imageCtx, oauth, http.StatusForbidden, openAIImagesPlanForbiddenBody))

	// Without image-generation intent the same body keeps the generic 403 path.
	require.False(t, isOpenAIImagesPlanForbidden(context.Background(), oauth, http.StatusForbidden, openAIImagesPlanForbiddenBody))
	// API-key accounts do not use the Codex plan gate.
	require.False(t, isOpenAIImagesPlanForbidden(imageCtx, &Account{ID: 302, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, http.StatusForbidden, openAIImagesPlanForbiddenBody))
	// Other platforms are untouched.
	require.False(t, isOpenAIImagesPlanForbidden(imageCtx, &Account{ID: 303, Platform: PlatformAnthropic, Type: AccountTypeOAuth}, http.StatusForbidden, openAIImagesPlanForbiddenBody))
	// Only 403, only the bare Forbidden detail.
	require.False(t, isOpenAIImagesPlanForbidden(imageCtx, oauth, http.StatusUnauthorized, openAIImagesPlanForbiddenBody))
	require.False(t, isOpenAIImagesPlanForbidden(imageCtx, oauth, http.StatusForbidden, []byte(`{"detail":"Unauthorized"}`)))
	require.False(t, isOpenAIImagesPlanForbidden(imageCtx, oauth, http.StatusForbidden, []byte(`<html>Forbidden</html>`)))
	require.False(t, isOpenAIImagesPlanForbidden(imageCtx, oauth, http.StatusForbidden, []byte(`{"error":{"type":"permission_error","message":"Image generation is not enabled for this group"}}`)))
	require.False(t, isOpenAIImagesPlanForbidden(imageCtx, nil, http.StatusForbidden, openAIImagesPlanForbiddenBody))
}

func TestOpenAIImagePlanForbidden403NeverDisablesTextAccount(t *testing.T) {
	for _, gateway := range []bool{false, true} {
		name := "shared handler"
		if gateway {
			name = "gateway fastpath"
		}
		t.Run(name, func(t *testing.T) {
			repo := &modelNotFoundAccountRepoStub{}
			counter := &openAI403CounterCacheStub{counts: []int64{3}}
			limits := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
			limits.SetOpenAI403CounterCache(counter)
			svc := &OpenAIGatewayService{rateLimitService: limits}
			limits.SetAccountRuntimeBlocker(svc)
			account := &Account{
				ID: 304, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
				Status: StatusActive, Schedulable: true, Concurrency: 1,
				Credentials: map[string]any{"access_token": "token-123"},
			}
			ctx := WithOpenAIImageGenerationIntent(context.Background())
			before := time.Now()
			for range 3 {
				var disabled bool
				if gateway {
					disabled = svc.handleOpenAIAccountUpstreamError(ctx, account, http.StatusForbidden, http.Header{}, openAIImagesPlanForbiddenBody, "gpt-image-2")
				} else {
					disabled = limits.HandleUpstreamError(ctx, account, http.StatusForbidden, http.Header{}, openAIImagesPlanForbiddenBody, "gpt-image-2")
				}
				require.False(t, disabled)
			}
			require.Len(t, repo.modelRateLimitCalls, 3)
			for _, call := range repo.modelRateLimitCalls {
				require.Equal(t, account.ID, call.accountID)
				require.Equal(t, openAIImageGenerationRateLimitKey, call.scope)
				require.Equal(t, openAIImagePlanForbiddenReason, call.reason)
				require.WithinDuration(t, before.Add(6*time.Hour), call.resetAt, 5*time.Second)
			}
			require.Zero(t, repo.tempCalls, "image plan 403 must not temp-unschedule the whole account")
			require.Equal(t, []int64{3}, counter.counts, "must not consume the account 403 streak")
			require.False(t, svc.isOpenAIAccountRuntimeBlocked(account))
			require.True(t, account.IsSchedulableForModelWithContext(context.Background(), "gpt-5.5"))
		})
	}
}

func TestOpenAIText403StillConsumesStreak(t *testing.T) {
	// Same account and body, but a text request (no image intent) must retain
	// the generic 403 behaviour: the decoupling must not mask real bans.
	repo := &modelNotFoundAccountRepoStub{}
	counter := &openAI403CounterCacheStub{counts: []int64{1, 2, 3}}
	limits := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	limits.SetOpenAI403CounterCache(counter)
	account := &Account{
		ID: 305, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Status: StatusActive, Schedulable: true, Concurrency: 1,
		Credentials: map[string]any{"access_token": "token-123"},
	}

	// Generic 403 handling reports shouldDisable=true from the first strike
	// (temp-unschedule), and consumes one streak count per response.
	require.True(t, limits.HandleUpstreamError(context.Background(), account, http.StatusForbidden, http.Header{}, openAIImagesPlanForbiddenBody, "gpt-5.5"))
	require.True(t, limits.HandleUpstreamError(context.Background(), account, http.StatusForbidden, http.Header{}, openAIImagesPlanForbiddenBody, "gpt-5.5"))
	require.True(t, limits.HandleUpstreamError(context.Background(), account, http.StatusForbidden, http.Header{}, openAIImagesPlanForbiddenBody, "gpt-5.5"))
	require.Empty(t, counter.counts, "text 403 must consume the account 403 streak")
	require.Equal(t, 2, repo.tempCalls, "first two text strikes temp-unschedule the whole account")
	require.Empty(t, repo.modelRateLimitCalls)
}

func TestRateLimitService_HandleOpenAIImagePlanForbiddenUsesConfiguredCooldown(t *testing.T) {
	repo := &modelNotFoundAccountRepoStub{}
	settingRepo := newMockSettingRepo()
	settingRepo.data[SettingKeyOpenAIImagesPlanForbiddenCooldownSettings] = `{"cooldown_minutes":45}`
	limits := &RateLimitService{accountRepo: repo}
	limits.SetSettingService(NewSettingService(settingRepo, &config.Config{}))
	account := &Account{ID: 306, Platform: PlatformOpenAI, Type: AccountTypeOAuth}

	before := time.Now()
	handled := limits.HandleOpenAIImagePlanForbidden(WithOpenAIImageGenerationIntent(context.Background()), account, http.StatusForbidden, openAIImagesPlanForbiddenBody)

	require.True(t, handled)
	require.Len(t, repo.modelRateLimitCalls, 1)
	call := repo.modelRateLimitCalls[0]
	require.Equal(t, openAIImageGenerationRateLimitKey, call.scope)
	require.Equal(t, openAIImagePlanForbiddenReason, call.reason)
	require.WithinDuration(t, before.Add(45*time.Minute), call.resetAt, time.Second)
}

func TestOpenAIGatewayServiceForwardImages_PlanForbiddenFailsOverWithoutDisablingAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &modelNotFoundAccountRepoStub{}
	body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat"}`)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req

	svc := &OpenAIGatewayService{
		rateLimitService: &RateLimitService{accountRepo: repo},
		httpUpstream: &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusForbidden,
				Header:     http.Header{"X-Request-Id": []string{"req_img_plan_forbidden"}},
				Body:       io.NopCloser(strings.NewReader(`{"detail":"Forbidden"}`)),
			},
		},
	}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	account := &Account{
		ID: 307, Name: "openai-oauth-free", Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "token-123"},
	}

	result, err := svc.ForwardImages(WithOpenAIImageGenerationIntent(context.Background()), c, account, body, parsed, "")

	require.Nil(t, result)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusForbidden, failoverErr.StatusCode)
	require.False(t, failoverErr.RetryableOnSameAccount)
	require.Len(t, repo.modelRateLimitCalls, 1)
	require.Equal(t, openAIImagePlanForbiddenReason, repo.modelRateLimitCalls[0].reason)
	require.Zero(t, repo.tempCalls)
	require.False(t, svc.isOpenAIAccountRuntimeBlocked(account))
}
