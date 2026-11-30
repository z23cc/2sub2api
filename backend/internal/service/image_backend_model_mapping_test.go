//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// A group-3 style account: provisioned from the shared template whose
// model_mapping lists only the text models, so its Codex upstream cannot serve
// gpt-image-2. chatgpt_web can, because it supplies the web slug itself.
func codexOnlyMappingAccount() *Account {
	return &Account{
		ID: 158, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Credentials: map[string]any{"model_mapping": map[string]any{
			"gpt-6-luna":        "gpt-6-luna",
			"gpt-reserve":       "gpt-reserve",
			"gpt-5.6-luna":      "gpt-5.6-luna",
			"gpt-5.6-terra":     "gpt-5.6-terra",
			"codex-auto-review": "codex-auto-review",
		}},
	}
}

func chatgptWebOnlyGroup() *Group {
	return &Group{ID: 3, ImageBackendPolicy: map[string][]string{
		"order":    {ImageBackendChatGPTWeb},
		"disabled": {ImageBackendOpenAICodexDirect, ImageBackendExcelBPS, ImageBackendOpenAIAPI},
	}}
}

// The mapping must stay the honest signal when no router is in play, otherwise
// turning the router off would change who is schedulable.
func TestImageModelNotSupported_StillVetoesWithRouterOff(t *testing.T) {
	account := codexOnlyMappingAccount()
	require.False(t, account.IsModelSupported("gpt-image-2"), "precondition: mapping lacks the model")

	reason := openAIImageRequestRejection(WithOpenAIImagesEndpoint(context.Background()), account, "gpt-image-2")
	require.Equal(t, "image_model_not_supported", reason,
		"with no gate on the context the legacy veto must be unchanged")
}

// The production bug: 46 of group 3's 110 accounts were filtered out by a
// mapping that the backend serving them never reads.
func TestImageModelNotSupported_SkippedWhenChatGPTWebServes(t *testing.T) {
	svc := gateService(&gateQuotaRepo{})
	account := codexOnlyMappingAccount()
	parsed := &OpenAIImagesRequest{Model: "gpt-image-2"}

	ctx := svc.WithImageBackendGate(
		WithOpenAIImagesEndpoint(context.Background()), chatgptWebOnlyGroup(), parsed)
	require.NotNil(t, imageBackendGateFromContext(ctx), "precondition: router enabled")

	require.Empty(t, openAIImageRequestRejection(ctx, account, "gpt-image-2"),
		"chatgpt_web supplies the web slug itself, so the account stays eligible")
}

// A group that does not order chatgpt_web gets no bypass: there the mapping
// really does decide what the account's Codex upstream can serve.
func TestImageModelNotSupported_NoBypassWithoutChatGPTWebInPolicy(t *testing.T) {
	svc := gateService(&gateQuotaRepo{})
	account := codexOnlyMappingAccount()
	parsed := &OpenAIImagesRequest{Model: "gpt-image-2"}

	ctx := svc.WithImageBackendGate(WithOpenAIImagesEndpoint(context.Background()),
		&Group{ID: 2}, parsed)
	require.Equal(t, "image_model_not_supported",
		openAIImageRequestRejection(ctx, account, "gpt-image-2"))
}

// Only models with an explicit web slug bypass the allowlist. Anything else
// would reach the web interface unchanged and fail there, so a clean 404 must
// not become a scheduled account.
func TestImageModelNotSupported_OnlyModelsChatGPTWebCanDraw(t *testing.T) {
	svc := gateService(&gateQuotaRepo{})
	account := codexOnlyMappingAccount()

	for _, model := range []string{"gpt-image-2.6-sunburst", "gpt-image-2.5-flare"} {
		ctx := svc.WithImageBackendGate(WithOpenAIImagesEndpoint(context.Background()),
			chatgptWebOnlyGroup(), &OpenAIImagesRequest{Model: model})
		require.Equal(t, "image_model_not_supported",
			openAIImageRequestRejection(ctx, account, model),
			"%s has no web slug, so the account must stay filtered", model)
	}
}

func TestChatGPTWebServesImageModel(t *testing.T) {
	for _, model := range []string{"gpt-image-2", "gpt-image-1", "dall-e-3", "dall-e-2", " gpt-image-2 "} {
		require.True(t, chatgptWebServesImageModel(model), model)
		require.Equal(t, "gpt-4o", chatgptWebResolveModel(model, ""), "resolves to the web slug")
	}
	for _, model := range []string{"gpt-image-2.6-sunburst", "gpt-6.2-sol", ""} {
		require.False(t, chatgptWebServesImageModel(model), model)
	}
	// An admin model mapping still wins over the requested name.
	require.Equal(t, "gpt-4o", chatgptWebResolveModel("gpt-6.2-sol", "dall-e-3"))
}
