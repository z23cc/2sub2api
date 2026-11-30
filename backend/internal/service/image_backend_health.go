package service

import (
	"context"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// resultImageBackend resolves which image backend produced a result: the
// router-stamped value wins, otherwise it is derived from the account type
// and the upstream endpoint actually used (legacy path).
func resultImageBackend(account *Account, result *OpenAIForwardResult) string {
	if account == nil || result == nil || result.ImageCount <= 0 {
		return ""
	}
	if backend := strings.TrimSpace(result.ImageBackend); backend != "" {
		return backend
	}
	backendID, _, ok := imageQuotaBackendForAccount(account, result.UpstreamEndpoint)
	if !ok {
		return ""
	}
	return backendID
}

const opsImageBackendContextKey = "ops_image_backend"

// SetOpsImageBackend stamps the image backend for ops error logging.
func SetOpsImageBackend(c *gin.Context, backendID string) {
	if c == nil || strings.TrimSpace(backendID) == "" {
		return
	}
	c.Set(opsImageBackendContextKey, backendID)
}

// OpsImageBackendFromContext reads the stamp, empty when unknown.
func OpsImageBackendFromContext(c *gin.Context) string {
	if c == nil {
		return ""
	}
	value, ok := c.Get(opsImageBackendContextKey)
	if !ok {
		return ""
	}
	backendID, _ := value.(string)
	return backendID
}

// ImageBackendHealthRow is one backend's aggregated health over a window.
type ImageBackendHealthRow struct {
	BackendID         string  `json:"backend_id"`
	Requests          int64   `json:"requests"`
	Images            int64   `json:"images"`
	Failures          int64   `json:"failures"`
	FailedAccounts    int64   `json:"failed_accounts"`
	TopErrorType      string  `json:"top_error_type,omitempty"`
	DurationP50Ms     float64 `json:"duration_p50_ms"`
	DurationP95Ms     float64 `json:"duration_p95_ms"`
	RemainingTotal    int64   `json:"remaining_total"`
	ExhaustedAccounts int64   `json:"exhausted_accounts"`
}

func (r *ImageBackendHealthRow) SuccessRate() float64 {
	total := r.Requests + r.Failures
	if total <= 0 {
		return 0
	}
	return float64(r.Requests) / float64(total)
}

type imageBackendHealthRepository interface {
	GetImageBackendHealth(ctx context.Context, since time.Time) ([]*ImageBackendHealthRow, error)
}

// GetImageBackendHealth aggregates usage, error, and quota sources per
// image backend. Returns nil when the repository cannot serve it.
func (s *OpsService) GetImageBackendHealth(ctx context.Context, since time.Time) ([]*ImageBackendHealthRow, error) {
	if s == nil || s.opsRepo == nil {
		return nil, nil
	}
	repo, ok := s.opsRepo.(imageBackendHealthRepository)
	if !ok {
		return nil, nil
	}
	return repo.GetImageBackendHealth(ctx, since)
}
