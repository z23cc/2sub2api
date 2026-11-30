package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// chatgptWebImageBackend implements ImageBackend for free ChatGPT
// accounts using the web interface (chatgpt.com). It sits behind the
// image backend router and only activates when the router is enabled
// and the group policy includes "chatgpt_web".
type chatgptWebImageBackend struct {
	svc *OpenAIGatewayService
}

func NewChatGPTWebImageBackend(svc *OpenAIGatewayService) ImageBackend {
	return &chatgptWebImageBackend{svc: svc}
}

const (
	// chatgptWebQuotaCooldown is how long an account stays off the web
	// backend after it reports its image allowance spent. The web UI does
	// not publish a reset time, so this is a conservative re-probe delay.
	chatgptWebQuotaCooldown = time.Hour
	// chatgptWebQuotaExhaustedReason is the last_error_code recorded on the
	// account's web_image_gen quota window.
	chatgptWebQuotaExhaustedReason = "chatgpt_web_quota_exhausted"
	// chatgptWebOutputFormat is what the web interface returns; the
	// download step hands back a PNG.
	chatgptWebOutputFormat = "png"
)

func (b *chatgptWebImageBackend) ID() string { return ImageBackendChatGPTWeb }

// SupportsAccount returns true for OAuth / SetupToken accounts on OpenAI.
// Free accounts that cannot use the Codex images endpoint (plan_forbidden)
// can still draw through the web interface.
func (b *chatgptWebImageBackend) SupportsAccount(account *Account) bool {
	if account == nil || account.Platform != PlatformOpenAI {
		return false
	}
	switch account.Type {
	case AccountTypeOAuth, AccountTypeSetupToken:
		return true
	default:
		return false
	}
}

func (b *chatgptWebImageBackend) Generate(ctx context.Context, c *gin.Context, in *ImageGenerateInput) (*OpenAIForwardResult, error) {
	startTime := time.Now()
	account := in.Account

	// Resolve the access token (may refresh if expired).
	token, _, err := b.svc.GetAccessToken(ctx, account)
	if err != nil {
		return nil, fmt.Errorf("chatgpt_web: access token: %w", err)
	}

	// Resolve proxy. egressProxyID stays zero when the request goes direct, so
	// the proxy circuit is only ever told about a proxy that was actually used.
	proxyURL := ""
	var egressProxyID int64
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
		egressProxyID = account.Proxy.ID
	}

	// Pick model: the web interface uses different model slugs.
	model := chatgptWebResolveModel(in.Parsed.Model, in.MappedModel)

	prompt := in.Parsed.Prompt
	if prompt == "" {
		return nil, fmt.Errorf("chatgpt_web: empty prompt")
	}

	slog.Info("chatgpt_web_generate_start",
		"account_id", account.ID,
		"model", model,
		"prompt_len", len(prompt),
	)

	client := newChatGPTWebClient(b.svc.httpUpstream, token, account.ID, account.Concurrency, proxyURL)

	// Resolve and upload whatever this request wants edited, before the
	// conversation starts. If any of it fails the request must not continue:
	// a prompt-only turn here answers an edit with a brand-new picture and
	// bills it, which is what silently happened to 88 production requests.
	attachments, err := b.uploadInputImages(ctx, client, in.Parsed)
	if err != nil {
		b.svc.observeChatGPTWebProxyOutcome(account, egressProxyID, err)
		slog.Warn("chatgpt_web_input_images_failed",
			"account_id", account.ID,
			"error", err,
			"duration_ms", time.Since(startTime).Milliseconds(),
		)
		return nil, ErrImageBackendFallback
	}

	imageData, conversationID, err := client.generateImage(ctx, prompt, model, attachments)

	// Tell the shared proxy circuit what this egress just did. A non-quota
	// failure is not punished on the account, so without this a dead proxy kept
	// its accounts fully schedulable and every request re-picked them for
	// another dial timeout.
	b.svc.observeChatGPTWebProxyOutcome(account, egressProxyID, err)

	// Best-effort cleanup: delete the conversation so it doesn't clutter
	// the account's history. Use a background context because the caller
	// may have already disconnected.
	if conversationID != "" {
		go func() {
			cleanCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			client.deleteConversation(cleanCtx, conversationID)
		}()
	}

	if err != nil {
		slog.Warn("chatgpt_web_generate_failed",
			"account_id", account.ID,
			"conversation_id", conversationID,
			"error", err,
			"duration_ms", time.Since(startTime).Milliseconds(),
		)
		// A quota refusal is this backend's own exhaustion, not the
		// account's. Record it against web_image_gen so the account stops
		// being scheduled for chatgpt_web while its other backends stay
		// usable, then let the router try the next candidate.
		if chatgptWebIsQuotaError(err) {
			resetAt := time.Now().Add(chatgptWebQuotaCooldown)
			if outcomeErr := b.svc.applyImageBackendOutcome(
				WithImageBackendID(ctx, ImageBackendChatGPTWeb),
				account, ImageErrQuotaExhausted, resetAt, chatgptWebQuotaExhaustedReason,
			); outcomeErr != nil {
				slog.Warn("chatgpt_web_quota_outcome_failed",
					"account_id", account.ID, "error", outcomeErr)
			}
			return nil, ErrImageBackendFallback
		}
		// Everything else here — PoW, sentinel, transport, an unexpected
		// upstream shape — is this backend being flaky, not the account
		// being at fault. Hand the request on rather than punishing the
		// account or failing the client outright; with no other candidate
		// the handler moves to the next account.
		return nil, ErrImageBackendFallback
	}

	slog.Info("chatgpt_web_generate_success",
		"account_id", account.ID,
		"conversation_id", conversationID,
		"image_bytes", len(imageData),
		"duration_ms", time.Since(startTime).Milliseconds(),
	)

	// Build and write the OpenAI-compatible JSON response to the client.
	body := chatgptWebBuildResponseBody(imageData, in.Parsed.Prompt, "")
	if strings.EqualFold(strings.TrimSpace(in.Parsed.ResponseFormat), "url") {
		body = b.svc.openAIImagesURLBody(ctx, body, chatgptWebOutputFormat)
	}
	c.Header("Content-Type", "application/json")
	c.Data(http.StatusOK, "application/json", body)

	result := &OpenAIForwardResult{
		Model:            in.Parsed.Model,
		UpstreamModel:    model,
		UpstreamEndpoint: "chatgpt_web/backend-api/f/conversation",
		ImageCount:       1,
		ImageEndpoint:    true,
		ImageSize:        NormalizeImageBillingTierOrDefault(in.Parsed.Size),
		Duration:         time.Since(startTime),
		ResponseHeaders:  http.Header{"Content-Type": {"application/json"}},
	}
	stampImageBackendResult(result, ImageBackendChatGPTWeb)
	return result, nil
}

// chatgptWebUnsupportedReason reports why this backend cannot serve the
// request, or "" when it can. A reason keeps it out of the router's candidate
// list, so the request either finds a backend that can honour the field or
// fails honestly — instead of being answered with the field ignored.
//
// Edits themselves are supported: the input images are uploaded to the web
// interface. A mask is not, because the web interface has no equivalent of the
// API's masked edit, and silently dropping it would answer a different
// question than the one asked.
func chatgptWebUnsupportedReason(parsed *OpenAIImagesRequest) string {
	if parsed == nil {
		return ""
	}
	if parsed.MaskUpload != nil || strings.TrimSpace(parsed.MaskImageURL) != "" {
		return "mask"
	}
	return ""
}

// uploadInputImages resolves every image an edit request carries and uploads
// it to the web interface's file service. It returns nil for a plain
// generation, which keeps that path byte-identical to before.
//
// Any failure is returned, never swallowed: the caller must decline rather
// than draw something new from the prompt alone.
func (b *chatgptWebImageBackend) uploadInputImages(ctx context.Context, client *chatgptWebClient, parsed *OpenAIImagesRequest) ([]chatgptWebAttachment, error) {
	if parsed == nil || !parsed.IsEdits() {
		return nil, nil
	}
	type inputImage struct {
		data     []byte
		mimeType string
		fileName string
	}
	inputs := make([]inputImage, 0, len(parsed.Uploads)+len(parsed.InputImageURLs))
	// Multipart uploads arrive as bytes already.
	for _, upload := range parsed.Uploads {
		inputs = append(inputs, inputImage{
			data: upload.Data, mimeType: upload.ContentType, fileName: upload.FileName,
		})
	}
	// JSON requests and the chat-completions bridge arrive as urls, usually
	// base64 data urls.
	for _, rawURL := range parsed.InputImageURLs {
		data, mimeType, err := chatgptWebResolveImageURL(ctx, rawURL)
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, inputImage{data: data, mimeType: mimeType})
	}
	if len(inputs) == 0 {
		return nil, fmt.Errorf("chatgpt_web: edits request carries no input image")
	}

	attachments := make([]chatgptWebAttachment, 0, len(inputs))
	for _, input := range inputs {
		attachment, err := client.uploadImage(ctx, input.data, input.mimeType, input.fileName)
		if err != nil {
			return nil, err
		}
		attachments = append(attachments, attachment)
	}
	return attachments, nil
}

// chatgptWebImageModelSlugs maps the image models this backend knows onto the
// web interface's own slug: it draws through "gpt-4o" in picture_v2 mode.
//
// Because the slug comes from here and never from the account, an OAuth
// account's model_mapping — which describes what its Codex upstream serves —
// says nothing about whether this backend can draw for it. See
// imageBackendGate.servesIgnoringAccountModelMapping.
var chatgptWebImageModelSlugs = map[string]string{
	"gpt-image-2": "gpt-4o",
	"gpt-image-1": "gpt-4o",
	"dall-e-3":    "gpt-4o",
	"dall-e-2":    "gpt-4o",
}

// chatgptWebServesImageModel reports whether this backend has an explicit web
// slug for the model. Only those may bypass the account's model allowlist:
// anything else reaches the web interface unchanged and fails there, which
// would turn a clean 404 into a scheduled account and a wasted attempt.
func chatgptWebServesImageModel(model string) bool {
	_, ok := chatgptWebImageModelSlugs[strings.TrimSpace(model)]
	return ok
}

// chatgptWebResolveModel maps the requested model to a ChatGPT web model slug.
func chatgptWebResolveModel(requestModel, mappedModel string) string {
	model := strings.TrimSpace(requestModel)
	if mapped := strings.TrimSpace(mappedModel); mapped != "" {
		model = mapped
	}
	if slug, ok := chatgptWebImageModelSlugs[model]; ok {
		return slug
	}
	return model
}

// chatgptWebBuildResponseBody constructs the OpenAI images API compatible
// JSON response from raw image bytes.
//
// responseFormat "url" is handled by the caller through the shared
// openAIImagesURLBody, so both backends answer a url request the same
// way: a hosted link when object storage is configured, a data URI when
// it is not. Anything else keeps b64_json, the API default.
func chatgptWebBuildResponseBody(imageData []byte, prompt, responseFormat string) []byte {
	b64 := base64.StdEncoding.EncodeToString(imageData)
	responseBody := map[string]any{
		"created": time.Now().Unix(),
		"data": []any{
			map[string]any{
				"b64_json":       b64,
				"revised_prompt": prompt,
			},
		},
	}
	body, _ := json.Marshal(responseBody)
	if strings.EqualFold(strings.TrimSpace(responseFormat), "url") {
		// The web backend always produces PNG; reuse the shared converter
		// so both backends answer a url request identically.
		body = codexDirectImageURL(body, "data.0.", chatgptWebOutputFormat)
	}
	return body
}

// chatgptWebIsQuotaError checks if the error indicates the account has
// exhausted its web image generation quota.
func chatgptWebIsQuotaError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, fragment := range []string{
		"rate limit", "too many", "quota", "limit reached",
		"exceeded", "try again later",
	} {
		if strings.Contains(msg, fragment) {
			return true
		}
	}
	return false
}
