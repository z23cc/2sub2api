package repository

import (
	"context"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

// UpsertImageQuotaWindow stores one passive image quota observation.
// Nil pointer fields keep the previously stored value so partial
// observations (only remaining, only a reset time) do not erase data
// learned earlier.
func (r *accountRepository) UpsertImageQuotaWindow(ctx context.Context, obs service.ImageQuotaObservation) error {
	if obs.AccountID <= 0 || obs.BackendID == "" || obs.QuotaKind == "" {
		return nil
	}
	windowKind := obs.WindowKind
	if windowKind == "" {
		windowKind = service.ImageQuotaWindowUnknown
	}
	observedAt := obs.ObservedAt
	if observedAt.IsZero() {
		observedAt = time.Now()
	}
	_, err := r.sql.ExecContext(ctx, `
		INSERT INTO account_image_quota_windows
			(account_id, backend_id, quota_kind, window_kind, limit_total, remaining, used,
			 resets_at, window_started_at, observed_at, source, confidence, last_error_code)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		ON CONFLICT (account_id, backend_id, quota_kind) DO UPDATE SET
			window_kind = EXCLUDED.window_kind,
			limit_total = COALESCE(EXCLUDED.limit_total, account_image_quota_windows.limit_total),
			remaining = COALESCE(EXCLUDED.remaining, account_image_quota_windows.remaining),
			used = COALESCE(EXCLUDED.used, account_image_quota_windows.used),
			resets_at = COALESCE(EXCLUDED.resets_at, account_image_quota_windows.resets_at),
			window_started_at = COALESCE(EXCLUDED.window_started_at, account_image_quota_windows.window_started_at),
			observed_at = EXCLUDED.observed_at,
			source = EXCLUDED.source,
			confidence = EXCLUDED.confidence,
			last_error_code = COALESCE(EXCLUDED.last_error_code, account_image_quota_windows.last_error_code),
			updated_at = NOW()`,
		obs.AccountID, obs.BackendID, obs.QuotaKind, windowKind,
		obs.LimitTotal, obs.Remaining, obs.Used,
		obs.ResetsAt, obs.WindowStartedAt, observedAt,
		obs.Source, obs.Confidence, obs.LastErrorCode,
	)
	return err
}

// ConsumeImageQuota atomically records produced images: usage always
// accumulates, and a known remaining count decrements towards zero. An
// unknown remaining count stays unknown.
func (r *accountRepository) ConsumeImageQuota(ctx context.Context, consume service.ImageQuotaConsume) error {
	if consume.AccountID <= 0 || consume.BackendID == "" || consume.QuotaKind == "" || consume.Images <= 0 {
		return nil
	}
	_, err := r.sql.ExecContext(ctx, `
		INSERT INTO account_image_quota_windows
			(account_id, backend_id, quota_kind, window_kind, used, observed_at, source, confidence)
		VALUES ($1, $2, $3, 'unknown', $4, NOW(), 'success_consume', 'estimated')
		ON CONFLICT (account_id, backend_id, quota_kind) DO UPDATE SET
			used = COALESCE(account_image_quota_windows.used, 0) + EXCLUDED.used,
			remaining = CASE
				WHEN account_image_quota_windows.remaining IS NULL THEN NULL
				ELSE GREATEST(account_image_quota_windows.remaining - EXCLUDED.used, 0)
			END,
			observed_at = NOW(),
			source = 'success_consume',
			confidence = 'estimated',
			updated_at = NOW()`,
		consume.AccountID, consume.BackendID, consume.QuotaKind, consume.Images,
	)
	return err
}

// GetImageQuotaWindow reads the current snapshot for one account/backend.
func (r *accountRepository) GetImageQuotaWindow(ctx context.Context, accountID int64, backendID, quotaKind string) (*service.AccountImageQuotaWindow, error) {
	rows, err := r.sql.QueryContext(ctx, `
		SELECT account_id, backend_id, quota_kind, window_kind, limit_total, remaining, used,
			resets_at, window_started_at, observed_at, source, confidence, COALESCE(last_error_code, '')
		FROM account_image_quota_windows
		WHERE account_id = $1 AND backend_id = $2 AND quota_kind = $3`,
		accountID, backendID, quotaKind,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return nil, rows.Err()
	}
	var w service.AccountImageQuotaWindow
	if err := rows.Scan(
		&w.AccountID, &w.BackendID, &w.QuotaKind, &w.WindowKind, &w.LimitTotal, &w.Remaining, &w.Used,
		&w.ResetsAt, &w.WindowStartedAt, &w.ObservedAt, &w.Source, &w.Confidence, &w.LastErrorCode,
	); err != nil {
		return nil, err
	}
	return &w, nil
}

// ListImageQuotaWindows returns the current window for each of the given
// accounts on one backend, keyed by account id.
//
// An account with no row is absent from the map rather than present with a
// zero value: an unobserved window never blocks scheduling (design decision
// D4), so "no row" means usable, not exhausted, and the caller must be able to
// tell the two apart.
func (r *accountRepository) ListImageQuotaWindows(ctx context.Context, accountIDs []int64, backendID string) (map[int64]*service.AccountImageQuotaWindow, error) {
	if len(accountIDs) == 0 || backendID == "" {
		return map[int64]*service.AccountImageQuotaWindow{}, nil
	}
	rows, err := r.sql.QueryContext(ctx, `
		SELECT account_id, backend_id, quota_kind, window_kind, limit_total, remaining, used,
			resets_at, window_started_at, observed_at, source, confidence, COALESCE(last_error_code, '')
		FROM account_image_quota_windows
		WHERE account_id = ANY($1) AND backend_id = $2`,
		pq.Array(accountIDs), backendID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	windows := make(map[int64]*service.AccountImageQuotaWindow, len(accountIDs))
	for rows.Next() {
		var w service.AccountImageQuotaWindow
		if err := rows.Scan(
			&w.AccountID, &w.BackendID, &w.QuotaKind, &w.WindowKind, &w.LimitTotal, &w.Remaining, &w.Used,
			&w.ResetsAt, &w.WindowStartedAt, &w.ObservedAt, &w.Source, &w.Confidence, &w.LastErrorCode,
		); err != nil {
			return nil, err
		}
		windows[w.AccountID] = &w
	}
	return windows, rows.Err()
}
