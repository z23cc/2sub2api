//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestGetImageBackendHealthMergesSources(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &opsRepository{db: db}
	since := time.Now().Add(-24 * time.Hour)

	mock.ExpectQuery("FROM usage_logs").
		WithArgs(since).
		WillReturnRows(sqlmock.NewRows([]string{"backend_id", "requests", "images", "p50_ms", "p95_ms"}).
			AddRow("openai_codex_direct", 10, 12, 1000.0, 5000.0).
			AddRow("openai_api", 4, 4, 800.0, 2000.0))
	mock.ExpectQuery("FROM ops_error_logs").
		WithArgs(since).
		WillReturnRows(sqlmock.NewRows([]string{"backend_id", "failures", "accounts", "top_error_type"}).
			AddRow("openai_codex_direct", 3, 2, "upstream_error"))
	mock.ExpectQuery("FROM account_image_quota_windows").
		WillReturnRows(sqlmock.NewRows([]string{"backend_id", "remaining_total", "exhausted_accounts"}).
			AddRow("openai_codex_direct", 25, 1))

	rows, err := repo.GetImageBackendHealth(context.Background(), since)
	require.NoError(t, err)
	require.Len(t, rows, 2)

	byBackend := map[string]int{}
	for i, row := range rows {
		byBackend[row.BackendID] = i
	}
	codex := rows[byBackend["openai_codex_direct"]]
	require.Equal(t, int64(10), codex.Requests)
	require.Equal(t, int64(12), codex.Images)
	require.Equal(t, int64(3), codex.Failures)
	require.Equal(t, int64(2), codex.FailedAccounts)
	require.Equal(t, "upstream_error", codex.TopErrorType)
	require.Equal(t, int64(25), codex.RemainingTotal)
	require.Equal(t, int64(1), codex.ExhaustedAccounts)
	require.InDelta(t, 0.769, codex.SuccessRate(), 0.001)

	api := rows[byBackend["openai_api"]]
	require.Equal(t, int64(4), api.Requests)
	require.Zero(t, api.Failures)
	require.InDelta(t, 1.0, api.SuccessRate(), 0.001)
	require.NoError(t, mock.ExpectationsWereMet())
}
