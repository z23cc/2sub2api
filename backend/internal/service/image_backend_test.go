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

type imageQuotaWindowRepo struct {
	fakeImageQuotaRepo
	windows map[string]*AccountImageQuotaWindow
}

func (f *imageQuotaWindowRepo) GetImageQuotaWindow(_ context.Context, accountID int64, backendID, quotaKind string) (*AccountImageQuotaWindow, error) {
	if f.windows == nil {
		return nil, nil
	}
	w, ok := f.windows[backendID+"/"+quotaKind]
	if !ok || w.AccountID != accountID {
		return nil, nil
	}
	return w, nil
}

func routerEnabledSettingService() *SettingService {
	repo := newMockSettingRepo()
	repo.data[SettingKeyImageBackendRouterEnabled] = "true"
	return NewSettingService(repo, &config.Config{})
}

func TestImageBackendRegistry(t *testing.T) {
	svc := &OpenAIGatewayService{}
	registry := svc.defaultImageBackendRegistry()

	backend, ok := registry.Get(ImageBackendOpenAIAPI)
	require.True(t, ok)
	require.Equal(t, ImageBackendOpenAIAPI, backend.ID())
	_, ok = registry.Get(ImageBackendOpenAICodexDirect)
	require.True(t, ok)
	_, ok = registry.Get(ImageBackendExcelBPS)
	require.True(t, ok)
	_, ok = registry.Get("chatgpt_web")
	require.False(t, ok, "web backend must not be registered in this phase")

	custom := NewImageBackendRegistry(backend, backend)
	require.Len(t, custom.IDs(), 1, "duplicate registrations are ignored")
}

func TestImageBackendCandidates(t *testing.T) {
	svc := &OpenAIGatewayService{}
	parsed := &OpenAIImagesRequest{Model: "gpt-image-2"}

	apiAccount := &Account{ID: 501, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	candidates := svc.imageBackendCandidates(apiAccount, parsed, nil)
	require.Len(t, candidates, 1)
	require.Equal(t, ImageBackendOpenAIAPI, candidates[0].ID())

	oauthAccount := &Account{ID: 502, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	candidates = svc.imageBackendCandidates(oauthAccount, parsed, nil)
	require.Len(t, candidates, 1)
	require.Equal(t, ImageBackendOpenAICodexDirect, candidates[0].ID())

	// Group policy can disable a backend and reorders the rest.
	policy := parseImageBackendPolicy(map[string][]string{
		"order":    {ImageBackendOpenAIAPI},
		"disabled": {ImageBackendOpenAICodexDirect},
	})
	require.Empty(t, svc.imageBackendCandidates(oauthAccount, parsed, policy))
	require.Len(t, svc.imageBackendCandidates(apiAccount, parsed, policy), 1)

	require.Nil(t, parseImageBackendPolicy(nil))
	require.Nil(t, parseImageBackendPolicy(map[string][]string{}))
}

func TestForwardImages_RouterEnabledMatchesLegacyBehavior(t *testing.T) {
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
		settingService:   routerEnabledSettingService(),
		httpUpstream: &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusForbidden,
				Header:     http.Header{"X-Request-Id": []string{"req_router_plan_forbidden"}},
				Body:       io.NopCloser(strings.NewReader(`{"detail":"Forbidden"}`)),
			},
		},
	}
	require.True(t, svc.imageBackendRouterEnabled(context.Background()))
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	account := &Account{
		ID: 503, Name: "openai-oauth-free", Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "token-123"},
	}

	result, err := svc.ForwardImages(WithOpenAIImageGenerationIntent(context.Background()), c, account, body, parsed, "")

	require.Nil(t, result)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusForbidden, failoverErr.StatusCode)
	require.Len(t, repo.modelRateLimitCalls, 1)
	require.Equal(t, openAIImagePlanForbiddenReason, repo.modelRateLimitCalls[0].reason)
}

func TestForwardImages_RouterDisabledUsesLegacyPath(t *testing.T) {
	svc := &OpenAIGatewayService{}
	require.False(t, svc.imageBackendRouterEnabled(context.Background()))
}

func TestScheduler_ImageQuotaExhaustedBlocksOnlyWhenRouterEnabled(t *testing.T) {
	zero := 0
	future := time.Now().Add(time.Hour)
	quotaRepo := &imageQuotaWindowRepo{windows: map[string]*AccountImageQuotaWindow{
		ImageBackendOpenAIAPI + "/" + ImageQuotaKindAPIPayg: {
			AccountID: 504, BackendID: ImageBackendOpenAIAPI, QuotaKind: ImageQuotaKindAPIPayg,
			Remaining: &zero, ResetsAt: &future, Confidence: ImageQuotaConfidenceAuthoritative,
		},
	}}
	account := imageRoutingAccount(504, map[string]any{"gpt-image-2": "gpt-image-2"})
	account.GroupIDs = []int64{9}
	request := OpenAIAccountScheduleRequest{
		Platform: PlatformOpenAI, RequestedModel: "gpt-image-2",
		RequiredImageCapability: OpenAIImagesCapabilityBasic,
	}

	enabledSvc := &OpenAIGatewayService{imageQuotaRepo: quotaRepo, settingService: routerEnabledSettingService()}
	scheduler := &defaultOpenAIAccountScheduler{service: enabledSvc, stats: newOpenAIAccountRuntimeStats()}
	compatible, reason := scheduler.isAccountRequestCompatibleReason(context.Background(), &account, request)
	require.False(t, compatible)
	require.Equal(t, "image_quota_exhausted", reason)

	disabledSvc := &OpenAIGatewayService{imageQuotaRepo: quotaRepo}
	scheduler = &defaultOpenAIAccountScheduler{service: disabledSvc, stats: newOpenAIAccountRuntimeStats()}
	require.True(t, disabledSvc.imageQuotaBlocksAccount(context.Background(), &account) == false)
	compatible, _ = scheduler.isAccountRequestCompatibleReason(context.Background(), &account, request)
	require.True(t, compatible, "quota filtering stays off while the router flag is off")
}
