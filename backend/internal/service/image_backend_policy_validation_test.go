//go:build unit

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// parseImageBackendPolicy ignores what it does not recognise, so without
// validation a typo is invisible: the group keeps the default routing and
// nothing says why. Reject it at the admin boundary instead.
func TestValidateImageBackendPolicy(t *testing.T) {
	require.NoError(t, ValidateImageBackendPolicy(nil), "no policy is the default, not an error")
	require.NoError(t, ValidateImageBackendPolicy(map[string][]string{}))
	require.NoError(t, ValidateImageBackendPolicy(map[string][]string{
		"order":    {ImageBackendChatGPTWeb, ImageBackendOpenAICodexDirect},
		"disabled": {ImageBackendExcelBPS},
	}))

	err := ValidateImageBackendPolicy(map[string][]string{"order": {"chatgpt-web"}})
	require.Error(t, err, "a hyphenated typo must not pass silently")
	require.Contains(t, err.Error(), "unknown backend")

	err = ValidateImageBackendPolicy(map[string][]string{"prefer": {ImageBackendChatGPTWeb}})
	require.Error(t, err, "only order and disabled are meaningful")
	require.Contains(t, err.Error(), "unknown key")

	err = ValidateImageBackendPolicy(map[string][]string{"disabled": {"openai_codex"}})
	require.Error(t, err)
}

func TestIsKnownImageBackendID(t *testing.T) {
	for _, id := range []string{
		ImageBackendOpenAIAPI, ImageBackendOpenAICodexDirect, ImageBackendOpenAIResponses,
		ImageBackendExcelBPS, ImageBackendChatGPTWeb,
	} {
		require.True(t, IsKnownImageBackendID(id), id)
	}
	for _, id := range []string{"", "codex", "chatgpt-web", "gpt_web"} {
		require.False(t, IsKnownImageBackendID(id), id)
	}
}

// A policy naming a backend the router can actually produce must survive
// validation and still select that backend, so validation and routing
// cannot drift apart.
func TestValidatedPolicyStillRoutes(t *testing.T) {
	raw := map[string][]string{
		"order":    {ImageBackendChatGPTWeb},
		"disabled": {ImageBackendOpenAICodexDirect},
	}
	require.NoError(t, ValidateImageBackendPolicy(raw))

	svc := &OpenAIGatewayService{}
	candidates := svc.imageBackendCandidates(
		&Account{ID: 901, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
		&OpenAIImagesRequest{Model: "gpt-image-2"},
		parseImageBackendPolicy(raw),
	)
	require.Len(t, candidates, 1)
	require.Equal(t, ImageBackendChatGPTWeb, candidates[0].ID())
}
