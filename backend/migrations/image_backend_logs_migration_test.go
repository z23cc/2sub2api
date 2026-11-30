package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestImageBackendLogsMigration(t *testing.T) {
	content, err := FS.ReadFile("396_image_backend_logs.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")

	require.Contains(t, sql, "ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS image_backend VARCHAR(32)")
	require.Contains(t, sql, "ALTER TABLE ops_error_logs ADD COLUMN IF NOT EXISTS image_backend VARCHAR(32)")
}
