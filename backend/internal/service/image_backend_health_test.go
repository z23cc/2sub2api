//go:build unit

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResultImageBackend(t *testing.T) {
	apiAccount := &Account{ID: 601, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	oauthAccount := &Account{ID: 602, Platform: PlatformOpenAI, Type: AccountTypeOAuth}

	// Explicit backend stamped by the router wins.
	require.Equal(t, ImageBackendExcelBPS, resultImageBackend(apiAccount, &OpenAIForwardResult{ImageCount: 1, ImageBackend: ImageBackendExcelBPS}))
	// Legacy path derives from account type and upstream endpoint.
	require.Equal(t, ImageBackendOpenAIAPI, resultImageBackend(apiAccount, &OpenAIForwardResult{ImageCount: 1}))
	require.Equal(t, ImageBackendOpenAICodexDirect, resultImageBackend(oauthAccount, &OpenAIForwardResult{ImageCount: 1, UpstreamEndpoint: "/backend-api/codex/images/generations"}))
	require.Equal(t, ImageBackendOpenAIResponses, resultImageBackend(oauthAccount, &OpenAIForwardResult{ImageCount: 1, UpstreamEndpoint: "/backend-api/codex/responses"}))
	// Non-image results stay empty.
	require.Equal(t, "", resultImageBackend(apiAccount, &OpenAIForwardResult{}))
	require.Equal(t, "", resultImageBackend(nil, &OpenAIForwardResult{ImageCount: 1}))
}
