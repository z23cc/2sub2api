package service

import (
	"context"
	"log/slog"
	"strings"
	"time"
)

// ImageErrorClass is the stage-1 §1.2 outcome classification. Upstream
// error handlers report a class; only ApplyImageBackendOutcome turns one
// into account state. No backend writes that state itself, and every
// punishment names the backend it applies to, so a refusal from one
// backend can never pause an account's other image backends.
type ImageErrorClass string

const (
	// ImageErrPlanForbidden: this account's plan refuses images on this
	// backend. A stable plan fact, never evidence the credential broke.
	ImageErrPlanForbidden ImageErrorClass = "plan_forbidden"
	// ImageErrQuotaExhausted: the backend's image allowance is spent
	// until the window resets.
	ImageErrQuotaExhausted ImageErrorClass = "quota_exhausted"
	// ImageErrRateLimited: a short upstream throttle.
	ImageErrRateLimited ImageErrorClass = "rate_limited"
	// ImageErrAuthInvalid: the credential is broken. Handled by the
	// account-level paths; it is not an image-only pause.
	ImageErrAuthInvalid ImageErrorClass = "auth_invalid"
	// ImageErrRequestInvalid: the request is wrong. Never punishes.
	ImageErrRequestInvalid ImageErrorClass = "request_invalid"
	// ImageErrTransient: 5xx or network. Switch account, pause nothing.
	ImageErrTransient ImageErrorClass = "transient"
)

// pausesBackend reports whether the class records the account as unable to
// draw on one backend until resetAt. The rest belong to the account-level
// or request-level paths and must not write image state.
func (c ImageErrorClass) pausesBackend() bool {
	switch c {
	case ImageErrPlanForbidden, ImageErrQuotaExhausted, ImageErrRateLimited:
		return true
	default:
		return false
	}
}

type imageBackendIDContextKey struct{}

// WithImageBackendID records the backend serving this request so an error
// handler further down the chain attributes the failure to it instead of
// guessing from the account type. The router sets it per candidate.
func WithImageBackendID(ctx context.Context, backendID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(backendID) == "" {
		return ctx
	}
	return context.WithValue(ctx, imageBackendIDContextKey{}, backendID)
}

func imageBackendIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(imageBackendIDContextKey{}).(string)
	return id
}

// imageQuotaKindForBackend maps a backend to the entitlement pool it
// draws from. Returning "" means the backend has no quota window, which
// makes it ineligible for an outcome write.
func imageQuotaKindForBackend(backendID string) string {
	switch backendID {
	case ImageBackendOpenAIAPI:
		return ImageQuotaKindAPIPayg
	case ImageBackendOpenAICodexDirect, ImageBackendOpenAIResponses:
		return ImageQuotaKindCodexImage
	case ImageBackendChatGPTWeb:
		return ImageQuotaKindWebImage
	case ImageBackendExcelBPS:
		return ImageQuotaKindExcelBPSImage
	default:
		return ""
	}
}

// imageBackendUsesLegacyCooldown reports whether a punishment on this
// backend also belongs in the account-level openai:image_generation key.
//
// That key holds a single reset_at shared by every backend, and it exists
// only to keep the router-off path behaving as before. The router-off
// path never reaches chatgpt_web, so writing it from there would buy
// nothing and cost a lot: a short web cooldown would overwrite codex's
// longer plan-forbidden cooldown, and the account's codex path would be
// grounded on every non-gated route — the mirror of the bug this work
// removes.
func imageBackendUsesLegacyCooldown(backendID string) bool {
	return backendID != ImageBackendChatGPTWeb
}

// resolveImageOutcomeBackend names the backend a punishment applies to.
// The router puts it on the context; without it — the router is disabled,
// or this is a legacy path — we keep today's account-type inference, so
// behaviour with the router off is unchanged.
func resolveImageOutcomeBackend(ctx context.Context, account *Account) (string, string, bool) {
	if id := imageBackendIDFromContext(ctx); id != "" {
		if kind := imageQuotaKindForBackend(id); kind != "" {
			return id, kind, true
		}
	}
	return imageQuotaBackendForAccount(account, "")
}

// applyImageBackendOutcome is the single writer of "this account cannot
// draw on this backend until resetAt" (stage-1 §1.2). It keeps the two
// stores in step: the per-backend quota window, which the router phase
// reads, and the legacy account-level openai:image_generation cooldown,
// which stays authoritative while the router is disabled.
//
// The returned error is the legacy cooldown write's, because that is the
// one callers already branch on. A failed window write is logged and
// never fails the call: quota observation is best-effort by design.
func applyImageBackendOutcome(
	ctx context.Context,
	accountRepo AccountRepository,
	quotaRepo ImageQuotaRepository,
	account *Account,
	class ImageErrorClass,
	resetAt time.Time,
	reason string,
	confidence ...string,
) error {
	if accountRepo == nil || account == nil || !class.pausesBackend() {
		return nil
	}
	// The other punish sites still derive resetAt from their own rules and keep
	// claiming authoritative; only a caller that knows whether upstream stated
	// the reset time passes this.
	recordedConfidence := ImageQuotaConfidenceAuthoritative
	if len(confidence) > 0 && strings.TrimSpace(confidence[0]) != "" {
		recordedConfidence = confidence[0]
	}
	backendID, quotaKind, ok := resolveImageOutcomeBackend(ctx, account)
	if ok && quotaRepo != nil {
		remaining := 0
		obs := ImageQuotaObservation{
			AccountID:     account.ID,
			BackendID:     backendID,
			QuotaKind:     quotaKind,
			WindowKind:    ImageQuotaWindowUnknown,
			Remaining:     &remaining,
			Source:        ImageQuotaSourceErrorHint,
			Confidence:    recordedConfidence,
			LastErrorCode: reason,
		}
		if !resetAt.IsZero() {
			obs.ResetsAt = &resetAt
		}
		if err := quotaRepo.UpsertImageQuotaWindow(ctx, obs); err != nil {
			slog.Warn("image_backend_outcome_window_failed",
				"account_id", account.ID, "backend_id", backendID, "error", err)
		}
	}
	if !imageBackendUsesLegacyCooldown(backendID) {
		slog.Info("image_backend_outcome",
			"account_id", account.ID, "backend_id", backendID,
			"class", string(class), "reason", reason, "reset_at", resetAt,
			"legacy_cooldown", false,
		)
		return nil
	}
	if err := accountRepo.SetModelRateLimit(ctx, account.ID, openAIImageGenerationRateLimitKey, resetAt, reason); err != nil {
		return err
	}
	slog.Info("image_backend_outcome",
		"account_id", account.ID,
		"backend_id", backendID,
		"class", string(class),
		"reason", reason,
		"reset_at", resetAt,
	)
	return nil
}

// applyImageBackendOutcome records an image outcome from the rate-limit
// service's handlers. See the package-level writer for the semantics.
func (s *RateLimitService) applyImageBackendOutcome(ctx context.Context, account *Account, class ImageErrorClass, resetAt time.Time, reason string, confidence ...string) error {
	if s == nil {
		return nil
	}
	return applyImageBackendOutcome(ctx, s.accountRepo, s.imageQuotaRepo, account, class, resetAt, reason, confidence...)
}

// applyImageBackendOutcome records an image outcome from the gateway's
// own cooldown paths. See the package-level writer for the semantics.
func (s *OpenAIGatewayService) applyImageBackendOutcome(ctx context.Context, account *Account, class ImageErrorClass, resetAt time.Time, reason string, confidence ...string) error {
	if s == nil {
		return nil
	}
	return applyImageBackendOutcome(ctx, s.accountRepo, s.imageQuotaRepo, account, class, resetAt, reason, confidence...)
}
