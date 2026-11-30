package repository

import (
	"context"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// GetImageBackendHealth merges three sources per image backend: successful
// usage rows, ops error rows, and current quota windows.
func (r *opsRepository) GetImageBackendHealth(ctx context.Context, since time.Time) ([]*service.ImageBackendHealthRow, error) {
	byBackend := make(map[string]*service.ImageBackendHealthRow)
	var order []string
	rowFor := func(backendID string) *service.ImageBackendHealthRow {
		if backendID == "" {
			backendID = "unknown"
		}
		row, ok := byBackend[backendID]
		if !ok {
			row = &service.ImageBackendHealthRow{BackendID: backendID}
			byBackend[backendID] = row
			order = append(order, backendID)
		}
		return row
	}

	usageRows, err := r.db.QueryContext(ctx, `
		SELECT COALESCE(NULLIF(image_backend, ''), 'unknown') AS backend_id,
			COUNT(*) AS requests,
			COALESCE(SUM(image_count), 0) AS images,
			COALESCE(percentile_cont(0.50) WITHIN GROUP (ORDER BY duration_ms) FILTER (WHERE duration_ms IS NOT NULL), 0) AS p50_ms,
			COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY duration_ms) FILTER (WHERE duration_ms IS NOT NULL), 0) AS p95_ms
		FROM usage_logs
		WHERE created_at >= $1 AND image_count > 0
		GROUP BY backend_id`, since)
	if err != nil {
		return nil, err
	}
	for usageRows.Next() {
		var backendID string
		row := &service.ImageBackendHealthRow{}
		if err := usageRows.Scan(&backendID, &row.Requests, &row.Images, &row.DurationP50Ms, &row.DurationP95Ms); err != nil {
			_ = usageRows.Close()
			return nil, err
		}
		target := rowFor(backendID)
		target.Requests, target.Images = row.Requests, row.Images
		target.DurationP50Ms, target.DurationP95Ms = row.DurationP50Ms, row.DurationP95Ms
	}
	if err := usageRows.Err(); err != nil {
		_ = usageRows.Close()
		return nil, err
	}
	_ = usageRows.Close()

	errorRows, err := r.db.QueryContext(ctx, `
		SELECT image_backend AS backend_id,
			COUNT(*) AS failures,
			COUNT(DISTINCT account_id) AS accounts,
			COALESCE(MAX(error_type), '') AS top_error_type
		FROM ops_error_logs
		WHERE created_at >= $1 AND image_backend IS NOT NULL AND image_backend <> ''
		GROUP BY backend_id`, since)
	if err != nil {
		return nil, err
	}
	for errorRows.Next() {
		var backendID, topError string
		var failures, accounts int64
		if err := errorRows.Scan(&backendID, &failures, &accounts, &topError); err != nil {
			_ = errorRows.Close()
			return nil, err
		}
		target := rowFor(backendID)
		target.Failures, target.FailedAccounts, target.TopErrorType = failures, accounts, topError
	}
	if err := errorRows.Err(); err != nil {
		_ = errorRows.Close()
		return nil, err
	}
	_ = errorRows.Close()

	quotaRows, err := r.db.QueryContext(ctx, `
		SELECT backend_id,
			COALESCE(SUM(remaining), 0) AS remaining_total,
			COUNT(*) FILTER (WHERE remaining = 0 AND (resets_at IS NULL OR resets_at > NOW())) AS exhausted_accounts
		FROM account_image_quota_windows
		GROUP BY backend_id`)
	if err != nil {
		return nil, err
	}
	for quotaRows.Next() {
		var backendID string
		var remaining, exhausted int64
		if err := quotaRows.Scan(&backendID, &remaining, &exhausted); err != nil {
			_ = quotaRows.Close()
			return nil, err
		}
		target := rowFor(backendID)
		target.RemainingTotal, target.ExhaustedAccounts = remaining, exhausted
	}
	if err := quotaRows.Err(); err != nil {
		_ = quotaRows.Close()
		return nil, err
	}
	_ = quotaRows.Close()

	out := make([]*service.ImageBackendHealthRow, 0, len(order))
	for _, backendID := range order {
		out = append(out, byBackend[backendID])
	}
	return out, nil
}
