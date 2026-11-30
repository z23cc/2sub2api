package service

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/tidwall/gjson"
)

const openAIImagePlanForbiddenReason = "openai_image_plan_forbidden"

// isOpenAIImagesPlanForbidden recognizes the ChatGPT/Codex image endpoint's
// bare plan denial: a free-plan OAuth account drawing through Codex gets
// 403 {"detail":"Forbidden"}. That is a stable plan fact, not evidence the
// credential is broken, so it must only pause image generation on the
// account, never feed the escalating whole-account 403 handling.
//
// The match stays deliberately narrow: it requires this request's
// image-generation intent (a text request with the same body keeps the
// generic 403 path), an OpenAI OAuth-like account, and the exact bare
// detail. Structured image permission denials are already handled by
// isOpenAIImagePermissionError and keep their existing cooldown.
func isOpenAIImagesPlanForbidden(ctx context.Context, account *Account, statusCode int, body []byte) bool {
	if account == nil || statusCode != http.StatusForbidden {
		return false
	}
	if !account.IsOpenAIOAuthLike() {
		return false
	}
	if !OpenAIImageGenerationIntentFromContext(ctx) {
		return false
	}
	if !gjson.ValidBytes(body) {
		return false
	}
	return strings.TrimSpace(gjson.GetBytes(body, "detail").String()) == "Forbidden"
}

// HandleOpenAIImagePlanForbidden pauses only the account's image generation
// for the configured plan-forbidden cooldown and reports whether the error
// was consumed. It never temp-unschedules or disables the account.
func (s *RateLimitService) HandleOpenAIImagePlanForbidden(ctx context.Context, account *Account, statusCode int, responseBody []byte) bool {
	if s == nil || account == nil || s.accountRepo == nil {
		return false
	}
	if account.Platform != PlatformOpenAI {
		return false
	}
	if !account.ShouldHandleErrorCode(statusCode) {
		slog.Info("openai_image_plan_forbidden_skipped_by_error_code_policy", "account_id", account.ID, "status_code", statusCode)
		return false
	}
	if !isOpenAIImagesPlanForbidden(ctx, account, statusCode, responseBody) {
		return false
	}

	cooldown := time.Duration(openAIImagesPlanForbiddenDefaultCooldownMinutes) * time.Minute
	if s.settingService != nil {
		settings, err := s.settingService.GetOpenAIImagesPlanForbiddenCooldownSettings(ctx)
		if err != nil {
			slog.Warn("openai_image_plan_forbidden_setting_read_failed", "account_id", account.ID, "error", err)
		} else if settings != nil && settings.CooldownMinutes > 0 {
			cooldown = time.Duration(settings.CooldownMinutes) * time.Minute
		}
	}
	resetAt := time.Now().Add(cooldown)
	s.zeroImageQuota(ctx, account, resetAt, openAIImagePlanForbiddenReason)
	if err := s.accountRepo.SetModelRateLimit(ctx, account.ID, openAIImageGenerationRateLimitKey, resetAt, openAIImagePlanForbiddenReason); err != nil {
		slog.Warn("openai_image_plan_forbidden_set_model_rate_limit_failed", "account_id", account.ID, "scope", openAIImageGenerationRateLimitKey, "error", err)
		return true
	}
	slog.Info("openai_image_plan_forbidden", "account_id", account.ID, "scope", openAIImageGenerationRateLimitKey, "reset_at", resetAt, "reset_in", time.Until(resetAt).Truncate(time.Second))
	return true
}
