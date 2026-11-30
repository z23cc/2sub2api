package admin

import (
	"net/http"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
)

type imageBackendHealthItem struct {
	BackendID         string  `json:"backend_id"`
	Requests          int64   `json:"requests"`
	Images            int64   `json:"images"`
	Failures          int64   `json:"failures"`
	FailedAccounts    int64   `json:"failed_accounts"`
	TopErrorType      string  `json:"top_error_type,omitempty"`
	SuccessRate       float64 `json:"success_rate"`
	DurationP50Ms     float64 `json:"duration_p50_ms"`
	DurationP95Ms     float64 `json:"duration_p95_ms"`
	RemainingTotal    int64   `json:"remaining_total"`
	ExhaustedAccounts int64   `json:"exhausted_accounts"`
}

// GetImageBackendHealth returns per-image-backend health over a window.
// GET /api/v1/admin/ops/image-backends/health?window=24h (1h|24h|7d)
func (h *OpsHandler) GetImageBackendHealth(c *gin.Context) {
	if h.opsService == nil {
		response.Error(c, http.StatusServiceUnavailable, "Ops service not available")
		return
	}
	window := 24 * time.Hour
	switch c.Query("window") {
	case "", "24h":
	case "1h":
		window = time.Hour
	case "7d":
		window = 7 * 24 * time.Hour
	default:
		response.BadRequest(c, "window must be 1h, 24h or 7d")
		return
	}
	rows, err := h.opsService.GetImageBackendHealth(c.Request.Context(), time.Now().Add(-window))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	items := make([]imageBackendHealthItem, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		items = append(items, imageBackendHealthItem{
			BackendID:         row.BackendID,
			Requests:          row.Requests,
			Images:            row.Images,
			Failures:          row.Failures,
			FailedAccounts:    row.FailedAccounts,
			TopErrorType:      row.TopErrorType,
			SuccessRate:       row.SuccessRate(),
			DurationP50Ms:     row.DurationP50Ms,
			DurationP95Ms:     row.DurationP95Ms,
			RemainingTotal:    row.RemainingTotal,
			ExhaustedAccounts: row.ExhaustedAccounts,
		})
	}
	response.Success(c, gin.H{"window": window.String(), "items": items})
}
