package service

import (
	"context"
	"log/slog"
	"strings"
	"time"
)

// Image backend identifiers recorded on per-account image quota windows.
// The stage-1 image backend registry (next phase) reuses these IDs; the
// quota store only needs stable strings.
const (
	ImageBackendOpenAIAPI         = "openai_api"
	ImageBackendOpenAICodexDirect = "openai_codex_direct"
	ImageBackendOpenAIResponses   = "openai_responses"
	ImageBackendExcelBPS          = "excel_bps"
	ImageBackendChatGPTWeb        = "chatgpt_web"
)

// Image quota kinds: what pool of upstream image entitlement a window tracks.
const (
	ImageQuotaKindCodexImage    = "codex_image"
	ImageQuotaKindAPIPayg       = "api_payg"
	ImageQuotaKindWebImage      = "web_image_gen"
	ImageQuotaKindExcelBPSImage = "excel_bps_image"
)

const (
	ImageQuotaWindowRolling = "rolling"
	ImageQuotaWindowFixed   = "fixed"
	ImageQuotaWindowUnknown = "unknown"
)

const (
	ImageQuotaSourceUpstreamHeader = "upstream_header"
	ImageQuotaSourceUpstreamQuota  = "upstream_quota_api"
	ImageQuotaSourceSuccessConsume = "success_consume"
	ImageQuotaSourceErrorHint      = "error_hint"
	ImageQuotaSourceManual         = "manual"
)

const (
	ImageQuotaConfidenceAuthoritative = "authoritative"
	ImageQuotaConfidenceEstimated     = "estimated"
	ImageQuotaConfidenceStale         = "stale"
)

// ImageErrorCodePlanForbidden is the last_error_code recorded when an
// account's plan refused image generation (see PR-1).
const ImageErrorCodePlanForbidden = openAIImagePlanForbiddenReason

// AccountImageQuotaWindow is the current per-account, per-backend image
// quota snapshot. Remaining == nil means the upstream never told us a
// number; that is unknown capacity, never zero capacity.
type AccountImageQuotaWindow struct {
	AccountID       int64
	BackendID       string
	QuotaKind       string
	WindowKind      string
	LimitTotal      *int
	Remaining       *int
	Used            *int
	ResetsAt        *time.Time
	WindowStartedAt *time.Time
	ObservedAt      time.Time
	Source          string
	Confidence      string
	LastErrorCode   string
}

// ImageQuotaObservation is one passive observation written through the
// quota repository. Pointer fields left nil keep the stored value.
type ImageQuotaObservation struct {
	AccountID       int64
	BackendID       string
	QuotaKind       string
	WindowKind      string
	LimitTotal      *int
	Remaining       *int
	Used            *int
	ResetsAt        *time.Time
	WindowStartedAt *time.Time
	ObservedAt      time.Time
	Source          string
	Confidence      string
	LastErrorCode   string
}

// ImageQuotaConsume records images successfully produced so the stored
// window can decrement a known remaining count and accumulate usage.
type ImageQuotaConsume struct {
	AccountID int64
	BackendID string
	QuotaKind string
	Images    int
}

// ImageQuotaRepository is the optional quota-window store. It is kept
// separate from AccountRepository so existing repository fakes do not
// need to implement it; production wiring type-asserts for it.
type ImageQuotaRepository interface {
	UpsertImageQuotaWindow(ctx context.Context, obs ImageQuotaObservation) error
	ConsumeImageQuota(ctx context.Context, consume ImageQuotaConsume) error
	GetImageQuotaWindow(ctx context.Context, accountID int64, backendID, quotaKind string) (*AccountImageQuotaWindow, error)
}

type imageQuotaCacheKey struct {
	accountID int64
	backendID string
	quotaKind string
}

type imageQuotaCacheEntry struct {
	blocked   bool
	expiresAt time.Time
}

const imageQuotaBlockCacheTTL = 15 * time.Second

// imageQuotaBlocksAccount reports whether the account's image quota
// window authoritatively blocks scheduling. Only consulted while the
// image backend router is enabled, and cached briefly so candidate
// filtering does not hit the store per request.
func (s *OpenAIGatewayService) imageQuotaBlocksAccount(ctx context.Context, account *Account) bool {
	if s == nil || s.imageQuotaRepo == nil || account == nil || !s.imageBackendRouterEnabled(ctx) {
		return false
	}
	// When the request carries a routing gate, ask it instead: it weighs
	// every backend the group would route to, where this path only ever
	// read the codex window regardless of the group's policy.
	if gate := imageBackendGateFromContext(ctx); gate != nil {
		return gate.allBackendsPaused(ctx, account, "")
	}
	backendID, quotaKind, ok := imageQuotaBackendForAccount(account, "")
	if !ok {
		return false
	}
	return s.imageQuotaWindowBlocked(ctx, account.ID, backendID, quotaKind)
}

// imageQuotaWindowBlocked reports whether one account/backend window is
// authoritatively exhausted, memoized for imageQuotaBlockCacheTTL. Every
// scheduling read goes through here: candidate filtering runs per pool
// account per request, so an uncached read would be a query per account.
func (s *OpenAIGatewayService) imageQuotaWindowBlocked(ctx context.Context, accountID int64, backendID, quotaKind string) bool {
	if s == nil || s.imageQuotaRepo == nil || backendID == "" || quotaKind == "" {
		return false
	}
	key := imageQuotaCacheKey{accountID: accountID, backendID: backendID, quotaKind: quotaKind}
	now := time.Now()
	s.imageQuotaCacheMu.Lock()
	if entry, hit := s.imageQuotaCache[key]; hit && now.Before(entry.expiresAt) {
		s.imageQuotaCacheMu.Unlock()
		return entry.blocked
	}
	s.imageQuotaCacheMu.Unlock()

	window, err := s.imageQuotaRepo.GetImageQuotaWindow(ctx, accountID, backendID, quotaKind)
	blocked := err == nil && ImageQuotaExhausted(window, now)

	s.imageQuotaCacheMu.Lock()
	if s.imageQuotaCache == nil {
		s.imageQuotaCache = make(map[imageQuotaCacheKey]imageQuotaCacheEntry)
	}
	s.imageQuotaCache[key] = imageQuotaCacheEntry{blocked: blocked, expiresAt: now.Add(imageQuotaBlockCacheTTL)}
	s.imageQuotaCacheMu.Unlock()
	return blocked
}

// ImageQuotaExhausted reports whether a window authoritatively blocks
// scheduling. Unknown remaining, already-reset windows, and stale
// observations never block (design decision D4).
func ImageQuotaExhausted(w *AccountImageQuotaWindow, now time.Time) bool {
	if w == nil || w.Remaining == nil || *w.Remaining > 0 {
		return false
	}
	if w.Confidence == ImageQuotaConfidenceStale {
		return false
	}
	if w.ResetsAt != nil && !w.ResetsAt.After(now) {
		return false
	}
	return true
}

// imageQuotaBackendForAccount maps an account (and the upstream endpoint
// actually used, when known) to the quota backend/kind pair. Until the
// stage-1 router lands, the account type is the source of truth.
func imageQuotaBackendForAccount(account *Account, upstreamEndpoint string) (backendID, quotaKind string, ok bool) {
	if account == nil || account.Platform != PlatformOpenAI {
		return "", "", false
	}
	switch account.Type {
	case AccountTypeAPIKey:
		return ImageBackendOpenAIAPI, ImageQuotaKindAPIPayg, true
	case AccountTypeOAuth, AccountTypeSetupToken:
		if strings.Contains(upstreamEndpoint, "chatgpt_web") {
			return ImageBackendChatGPTWeb, ImageQuotaKindWebImage, true
		}
		if strings.Contains(upstreamEndpoint, "/images/generations") {
			return ImageBackendOpenAICodexDirect, ImageQuotaKindCodexImage, true
		}
		if strings.Contains(upstreamEndpoint, "/responses") {
			return ImageBackendOpenAIResponses, ImageQuotaKindCodexImage, true
		}
		return ImageBackendOpenAICodexDirect, ImageQuotaKindCodexImage, true
	default:
		return "", "", false
	}
}

// observeImageQuotaSuccess passively records produced images against the
// account's quota window. Best-effort: failures are logged, never billed
// or surfaced to the request.
func (s *OpenAIGatewayService) observeImageQuotaSuccess(ctx context.Context, account *Account, result *OpenAIForwardResult) {
	if s == nil || s.imageQuotaRepo == nil || account == nil || result == nil || result.ImageCount <= 0 {
		return
	}
	backendID, quotaKind, ok := imageQuotaBackendForAccount(account, result.UpstreamEndpoint)
	if !ok {
		return
	}
	if err := s.imageQuotaRepo.ConsumeImageQuota(ctx, ImageQuotaConsume{
		AccountID: account.ID, BackendID: backendID, QuotaKind: quotaKind, Images: result.ImageCount,
	}); err != nil {
		slog.Warn("image_quota_consume_failed", "account_id", account.ID, "backend_id", backendID, "error", err)
	}
}

// Zeroing a window after an image error now goes through
// applyImageBackendOutcome, which names the backend explicitly instead of
// inferring it from the account type (stage-1 §1.2).
