//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestImageQuotaConsumeUpsertsUsage(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := newAccountRepositoryWithSQL(nil, db, nil)
	mock.ExpectExec("INSERT INTO account_image_quota_windows").
		WithArgs(int64(7), service.ImageBackendOpenAICodexDirect, service.ImageQuotaKindCodexImage, 2).
		WillReturnResult(sqlmock.NewResult(0, 1))

	err = repo.ConsumeImageQuota(context.Background(), service.ImageQuotaConsume{
		AccountID: 7, BackendID: service.ImageBackendOpenAICodexDirect, QuotaKind: service.ImageQuotaKindCodexImage, Images: 2,
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestImageQuotaUpsertZeroRemaining(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := newAccountRepositoryWithSQL(nil, db, nil)
	remaining := 0
	resetAt := time.Now().Add(6 * time.Hour)
	mock.ExpectExec("INSERT INTO account_image_quota_windows").
		WithArgs(
			int64(8), service.ImageBackendOpenAICodexDirect, service.ImageQuotaKindCodexImage, "unknown",
			(*int)(nil), &remaining, (*int)(nil), &resetAt, (*time.Time)(nil),
			sqlmock.AnyArg(), service.ImageQuotaSourceErrorHint, service.ImageQuotaConfidenceAuthoritative,
			service.ImageErrorCodePlanForbidden,
		).
		WillReturnResult(sqlmock.NewResult(0, 1))

	err = repo.UpsertImageQuotaWindow(context.Background(), service.ImageQuotaObservation{
		AccountID: 8, BackendID: service.ImageBackendOpenAICodexDirect, QuotaKind: service.ImageQuotaKindCodexImage,
		WindowKind: "unknown", Remaining: &remaining, ResetsAt: &resetAt,
		Source: service.ImageQuotaSourceErrorHint, Confidence: service.ImageQuotaConfidenceAuthoritative,
		LastErrorCode: service.ImageErrorCodePlanForbidden,
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
