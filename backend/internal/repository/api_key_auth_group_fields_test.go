//go:build unit

package repository

import (
	"os"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
)

// GetByKeyForAuth selects an explicit column list, and the gateway reads
// the loaded group straight off apiKey.Group while routing. A column left
// out of that list fails silently: the field stays nil through the auth
// snapshot and all the way into account selection, with nothing to see in
// a log. image_backend_policy was missing that way, and the image router
// behaved as though every group had no policy.
//
// These are the group columns scheduling depends on. Adding one to the
// domain model is not enough; it has to be loaded here too.
func TestGetByKeyForAuthSelectsSchedulingGroupFields(t *testing.T) {
	source, err := os.ReadFile("api_key_repo.go")
	require.NoError(t, err)

	authQuery := regexp.
		MustCompile(`(?s)func \(r \*apiKeyRepository\) GetByKeyForAuth.*?\n}`).
		Find(source)
	require.NotEmpty(t, authQuery, "GetByKeyForAuth must be present")

	for _, field := range []string{
		"group.FieldImageBackendPolicy",
		"group.FieldModelRouting",
		"group.FieldModelRoutingEnabled",
	} {
		require.Contains(t, string(authQuery), field,
			"%s is read during account selection and must be loaded for auth", field)
	}
}
