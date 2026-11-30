//go:build unit

package service

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/tidwall/gjson"

	"github.com/stretchr/testify/require"
)

func TestChatGPTWebBackend_ID(t *testing.T) {
	svc := &OpenAIGatewayService{}
	backend := NewChatGPTWebImageBackend(svc)
	require.Equal(t, "chatgpt_web", backend.ID())
}

func TestChatGPTWebBackend_SupportsAccount(t *testing.T) {
	svc := &OpenAIGatewayService{}
	backend := NewChatGPTWebImageBackend(svc)

	require.True(t, backend.SupportsAccount(&Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}))
	require.True(t, backend.SupportsAccount(&Account{Platform: PlatformOpenAI, Type: AccountTypeSetupToken}))
	require.False(t, backend.SupportsAccount(&Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}))
	require.False(t, backend.SupportsAccount(nil))
	require.False(t, backend.SupportsAccount(&Account{Platform: "anthropic", Type: AccountTypeOAuth}))
}

func TestChatGPTWebBackend_RegisteredInRegistry(t *testing.T) {
	svc := &OpenAIGatewayService{}
	registry := svc.defaultImageBackendRegistry()
	backend, ok := registry.Get(ImageBackendChatGPTWeb)
	require.True(t, ok, "chatgpt_web must be registered")
	require.Equal(t, "chatgpt_web", backend.ID())
}

func TestChatGPTWebBackend_OptInViaPolicyOrder(t *testing.T) {
	svc := &OpenAIGatewayService{}
	parsed := &OpenAIImagesRequest{Model: "gpt-image-2"}
	oauthAccount := &Account{ID: 601, Platform: PlatformOpenAI, Type: AccountTypeOAuth}

	// Without policy, chatgpt_web is NOT in the default candidates.
	candidates := svc.imageBackendCandidates(oauthAccount, parsed, nil)
	for _, c := range candidates {
		require.NotEqual(t, ImageBackendChatGPTWeb, c.ID(),
			"chatgpt_web must not be in defaults without policy")
	}

	// With policy that orders chatgpt_web, it appears.
	policy := parseImageBackendPolicy(map[string][]string{
		"order": {ImageBackendChatGPTWeb, ImageBackendOpenAICodexDirect},
	})
	candidates = svc.imageBackendCandidates(oauthAccount, parsed, policy)
	require.Len(t, candidates, 2)
	require.Equal(t, ImageBackendChatGPTWeb, candidates[0].ID(),
		"chatgpt_web should be first when policy orders it first")
	require.Equal(t, ImageBackendOpenAICodexDirect, candidates[1].ID())
}

func TestChatGPTWebBackend_DisabledByPolicy(t *testing.T) {
	svc := &OpenAIGatewayService{}
	parsed := &OpenAIImagesRequest{Model: "gpt-image-2"}
	oauthAccount := &Account{ID: 602, Platform: PlatformOpenAI, Type: AccountTypeOAuth}

	// Policy orders chatgpt_web but also disables it.
	policy := parseImageBackendPolicy(map[string][]string{
		"order":    {ImageBackendChatGPTWeb},
		"disabled": {ImageBackendChatGPTWeb},
	})
	candidates := svc.imageBackendCandidates(oauthAccount, parsed, policy)
	for _, c := range candidates {
		require.NotEqual(t, ImageBackendChatGPTWeb, c.ID(),
			"disabled backend must not appear")
	}
}

func TestChatGPTWebResolveModel(t *testing.T) {
	tests := []struct {
		request, mapped, want string
	}{
		{"gpt-image-2", "", "gpt-4o"},
		{"gpt-image-1", "", "gpt-4o"},
		{"dall-e-3", "", "gpt-4o"},
		{"dall-e-2", "", "gpt-4o"},
		{"gpt-4o", "", "gpt-4o"},
		{"gpt-image-2", "custom-model", "custom-model"},
		{"gpt-image-2", "gpt-image-2", "gpt-4o"},
	}
	for _, tt := range tests {
		got := chatgptWebResolveModel(tt.request, tt.mapped)
		require.Equal(t, tt.want, got, "resolveModel(%q, %q)", tt.request, tt.mapped)
	}
}

func TestChatGPTWebBuildResponseBody(t *testing.T) {
	body := chatgptWebBuildResponseBody([]byte("fake-png-data"), "draw a cat", "")
	require.Contains(t, string(body), `"b64_json"`)
	require.Contains(t, string(body), `"revised_prompt"`)
	require.Contains(t, string(body), `"created"`)
	require.Contains(t, string(body), `"data"`)
	require.Contains(t, string(body), "draw a cat")
	require.NotContains(t, string(body), `"url"`, "b64_json is the default shape")

	// b64_json stays the shape when the client asks for it explicitly.
	body = chatgptWebBuildResponseBody([]byte("fake-png-data"), "draw a cat", "b64_json")
	require.Contains(t, string(body), `"b64_json"`)
	require.NotContains(t, string(body), `"url"`)
}

// A client asking for url must not silently receive b64_json: it reads
// data[0].url and would get nothing. The web backend cannot host a file,
// so it answers with a data URI, exactly as the Codex path does.
func TestChatGPTWebBuildResponseBody_URLFormat(t *testing.T) {
	for _, format := range []string{"url", "URL", " url "} {
		body := chatgptWebBuildResponseBody([]byte("fake-png-data"), "draw a cat", format)
		url := gjson.GetBytes(body, "data.0.url").String()
		require.True(t, strings.HasPrefix(url, "data:image/png;base64,"), "format %q gave %q", format, url)
		require.Equal(t, base64.StdEncoding.EncodeToString([]byte("fake-png-data")),
			strings.TrimPrefix(url, "data:image/png;base64,"))
		require.False(t, gjson.GetBytes(body, "data.0.b64_json").Exists(),
			"url mode drops b64_json, as the Codex path does")
		require.Equal(t, "draw a cat", gjson.GetBytes(body, "data.0.revised_prompt").String())
	}
}

func TestChatGPTWebIsQuotaError(t *testing.T) {
	require.False(t, chatgptWebIsQuotaError(nil))
	require.True(t, chatgptWebIsQuotaError(errorf("rate limit exceeded")))
	require.True(t, chatgptWebIsQuotaError(errorf("too many requests")))
	require.True(t, chatgptWebIsQuotaError(errorf("quota exceeded")))
	require.False(t, chatgptWebIsQuotaError(errorf("network timeout")))
}

func TestChatGPTWebGeneratedImageIDs(t *testing.T) {
	// A realistic conversation detail with generated images.
	detail := map[string]any{
		"messages": []any{
			map[string]any{
				"author": map[string]any{"role": "tool", "name": "image_gen"},
				"metadata": map[string]any{
					"image_gen_async": true,
				},
				"content": map[string]any{
					"content_type": "multimodal_text",
					"parts": []any{
						map[string]any{
							"content_type":  "image_asset_pointer",
							"asset_pointer": "sediment://file-abc123",
							"metadata": map[string]any{
								"generation": true,
							},
						},
					},
				},
			},
		},
	}
	ids := chatgptWebGeneratedImageIDs(detail)
	require.Equal(t, []string{"file-abc123"}, ids)
}

func TestChatGPTWebGeneratedImageIDs_NoImages(t *testing.T) {
	detail := map[string]any{
		"messages": []any{
			map[string]any{
				"author":   map[string]any{"role": "assistant"},
				"metadata": map[string]any{},
				"content": map[string]any{
					"content_type": "text",
					"parts":        []any{"Here is your image..."},
				},
			},
		},
	}
	ids := chatgptWebGeneratedImageIDs(detail)
	require.Empty(t, ids)
}

func TestImageQuotaBackendForAccount_ChatGPTWeb(t *testing.T) {
	account := &Account{ID: 603, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	backendID, quotaKind, ok := imageQuotaBackendForAccount(account, "chatgpt_web/backend-api/f/conversation")
	require.True(t, ok)
	require.Equal(t, ImageBackendChatGPTWeb, backendID)
	require.Equal(t, ImageQuotaKindWebImage, quotaKind)
}

type testError struct{ msg string }

func (e *testError) Error() string { return e.msg }
func errorf(msg string) error      { return &testError{msg: msg} }
