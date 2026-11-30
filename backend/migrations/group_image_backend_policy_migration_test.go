package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGroupImageBackendPolicyMigration(t *testing.T) {
	content, err := FS.ReadFile("395_group_image_backend_policy.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")

	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS image_backend_policy JSONB")
	require.Contains(t, sql, "ALTER TABLE groups")
}
