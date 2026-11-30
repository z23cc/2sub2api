package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAccountImageQuotaWindowsMigration(t *testing.T) {
	content, err := FS.ReadFile("394_account_image_quota_windows.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")

	require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS account_image_quota_windows")
	require.Contains(t, sql, "account_id BIGINT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE")
	require.Contains(t, sql, "backend_id VARCHAR(32) NOT NULL")
	require.Contains(t, sql, "quota_kind VARCHAR(32) NOT NULL")
	require.Contains(t, sql, "UNIQUE (account_id, backend_id, quota_kind)")
	require.Contains(t, sql, "remaining INT")
	require.Contains(t, sql, "resets_at TIMESTAMPTZ")
	require.Contains(t, sql, "observed_at TIMESTAMPTZ NOT NULL")
	require.Contains(t, sql, "CREATE INDEX IF NOT EXISTS idx_account_image_quota_backend_remaining ON account_image_quota_windows(backend_id, remaining, resets_at)")
	require.Contains(t, sql, "CREATE INDEX IF NOT EXISTS idx_account_image_quota_resets_at ON account_image_quota_windows(resets_at)")
}
