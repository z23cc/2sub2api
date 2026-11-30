//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/stretchr/testify/require"
)

// recordingUpstream captures every request the client sends so a test can
// assert on the exact wire shape.
type recordingUpstream struct {
	requests []*http.Request
	bodies   [][]byte
	respond  func(req *http.Request) (*http.Response, error)
}

func (u *recordingUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	body := []byte{}
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(body))
	}
	u.requests = append(u.requests, req)
	u.bodies = append(u.bodies, body)
	return u.respond(req)
}

func (u *recordingUpstream) DoWithTLS(req *http.Request, proxyURL string, id int64, c int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, id, c)
}

func jsonResponse(status int, payload string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(payload)),
	}
}

// testPNG returns a real, decodable PNG so dimension probing is exercised for
// what it is rather than stubbed.
func testPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func uploadTestClient(upstream HTTPUpstream) *chatgptWebClient {
	return newChatGPTWebClient(upstream, "test-access-token", 7, 1, "")
}

func TestUploadImage_ThreeStepFlow(t *testing.T) {
	data := testPNG(t, 64, 32)
	upstream := &recordingUpstream{}
	upstream.respond = func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodPost && req.URL.Path == "/backend-api/files":
			return jsonResponse(200, `{"status":"success","file_id":"file-abc123","upload_url":"https://blob.example.com/put?sig=xyz"}`), nil
		case req.Method == http.MethodPut:
			return jsonResponse(201, ``), nil
		case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/uploaded"):
			return jsonResponse(200, `{"status":"success","download_url":"https://files.example.com/file-abc123"}`), nil
		}
		return nil, fmt.Errorf("unexpected request %s %s", req.Method, req.URL)
	}

	attachment, err := uploadTestClient(upstream).uploadImage(context.Background(), data, "image/png", "")
	require.NoError(t, err)

	require.Equal(t, "file-abc123", attachment.FileID)
	require.Equal(t, "image/png", attachment.MimeType)
	require.Equal(t, len(data), attachment.Size)
	require.Equal(t, 64, attachment.Width, "dimensions come from the real PNG header")
	require.Equal(t, 32, attachment.Height)
	require.True(t, strings.HasSuffix(attachment.FileName, ".png"))

	require.Len(t, upstream.requests, 3, "reserve, put, confirm")

	// 1. reserve
	reserve := map[string]any{}
	require.NoError(t, json.Unmarshal(upstream.bodies[0], &reserve))
	require.Equal(t, "multimodal", reserve["use_case"])
	require.Equal(t, float64(len(data)), reserve["file_size"])
	require.Equal(t, false, reserve["reset_rate_limits"])
	require.Equal(t, float64(-480), reserve["timezone_offset_min"])
	require.NotEmpty(t, reserve["file_name"])

	// 2. the blob PUT
	put := upstream.requests[1]
	require.Equal(t, "https://blob.example.com/put?sig=xyz", put.URL.String())
	require.Equal(t, "BlockBlob", put.Header.Get("X-Ms-Blob-Type"))
	require.Equal(t, "2020-04-08", put.Header.Get("X-Ms-Version"))
	require.Equal(t, "image/png", put.Header.Get("Content-Type"))
	require.Equal(t, data, upstream.bodies[1], "the raw bytes go to storage")

	// 3. confirm
	require.Equal(t, "/backend-api/files/file-abc123/uploaded", upstream.requests[2].URL.Path)
}

// The storage URL is a different host carrying its own signature. Sending the
// account's bearer token or device identity there would leak them.
func TestUploadImage_BlobPutCarriesNoAccountCredentials(t *testing.T) {
	upstream := &recordingUpstream{}
	upstream.respond = func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPut {
			return jsonResponse(201, ``), nil
		}
		return jsonResponse(200, `{"file_id":"file-1","upload_url":"https://blob.example.com/put"}`), nil
	}
	_, err := uploadTestClient(upstream).uploadImage(context.Background(), testPNG(t, 8, 8), "image/png", "")
	require.NoError(t, err)

	put := upstream.requests[1]
	for _, header := range []string{
		"Authorization", "OAI-Device-Id", "OAI-DID", "OAI-Session-Id", "OAI-Language",
		"OpenAI-Sentinel-Chat-Requirements-Token", "OpenAI-Sentinel-Proof-Token",
		"OpenAI-Sentinel-Turnstile-Token", "X-OpenAI-Target-Path",
	} {
		require.Empty(t, put.Header.Get(header), "%s must not reach the storage host", header)
	}
}

func TestUploadImage_StorageFailureIsReported(t *testing.T) {
	upstream := &recordingUpstream{}
	upstream.respond = func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPut {
			return jsonResponse(403, `AuthenticationFailed`), nil
		}
		return jsonResponse(200, `{"file_id":"file-1","upload_url":"https://blob.example.com/put"}`), nil
	}
	_, err := uploadTestClient(upstream).uploadImage(context.Background(), testPNG(t, 8, 8), "image/png", "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "403")
	require.Len(t, upstream.requests, 2, "a failed PUT must not be confirmed")
}

func TestUploadImage_RejectsNonImageAndOversized(t *testing.T) {
	client := uploadTestClient(&recordingUpstream{respond: func(*http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("must not be called")
	}})
	_, err := client.uploadImage(context.Background(), []byte("%PDF-1.4 not an image"), "application/pdf", "")
	require.ErrorContains(t, err, "not an image")

	_, err = client.uploadImage(context.Background(), make([]byte, chatgptWebMaxInputImageBytes+1), "image/png", "")
	require.ErrorContains(t, err, "over the")

	_, err = client.uploadImage(context.Background(), nil, "image/png", "")
	require.ErrorContains(t, err, "empty")
}

// The conversation turn is what the private API validates, so its shape is
// asserted field by field against what the web composer sends.
func TestStartImageConversation_MultimodalShapeWithAttachments(t *testing.T) {
	upstream := &recordingUpstream{}
	upstream.respond = func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{},
			Body: io.NopCloser(strings.NewReader("data: {\"conversation_id\":\"conv-1\"}\n\ndata: [DONE]\n\n"))}, nil
	}
	client := uploadTestClient(upstream)
	attachments := []chatgptWebAttachment{
		{FileID: "file-aaa", FileName: "a.png", MimeType: "image/png", Size: 1234, Width: 800, Height: 600},
	}

	conversationID, err := client.startImageConversation(context.Background(), "make it blue", "gpt-4o", attachments)
	require.NoError(t, err)
	require.Equal(t, "conv-1", conversationID)

	payload := map[string]any{}
	require.NoError(t, json.Unmarshal(upstream.bodies[0], &payload))
	message := payload["messages"].([]any)[0].(map[string]any)
	content := message["content"].(map[string]any)

	require.Equal(t, "multimodal_text", content["content_type"])
	parts := content["parts"].([]any)
	require.Len(t, parts, 2, "one image pointer, then the prompt")

	pointer := parts[0].(map[string]any)
	require.Equal(t, "image_asset_pointer", pointer["content_type"])
	require.Equal(t, "file-service://file-aaa", pointer["asset_pointer"])
	require.Equal(t, float64(1234), pointer["size_bytes"])
	require.Equal(t, float64(800), pointer["width"])
	require.Equal(t, float64(600), pointer["height"])
	require.Equal(t, "make it blue", parts[1], "the prompt follows the images")

	files := message["metadata"].(map[string]any)["attachments"].([]any)
	require.Len(t, files, 1)
	file := files[0].(map[string]any)
	require.Equal(t, "file-aaa", file["id"])
	require.Equal(t, "a.png", file["name"])
	require.Equal(t, "image/png", file["mime_type"])
	require.Equal(t, float64(1234), file["size"])
}

// Without attachments the turn must stay byte-identical to the generation-only
// form that is already serving production.
func TestStartImageConversation_PlainTextShapeUnchanged(t *testing.T) {
	upstream := &recordingUpstream{}
	upstream.respond = func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{},
			Body: io.NopCloser(strings.NewReader("data: {\"conversation_id\":\"c\"}\n\ndata: [DONE]\n\n"))}, nil
	}
	_, err := uploadTestClient(upstream).startImageConversation(context.Background(), "a cat", "gpt-4o", nil)
	require.NoError(t, err)

	payload := map[string]any{}
	require.NoError(t, json.Unmarshal(upstream.bodies[0], &payload))
	message := payload["messages"].([]any)[0].(map[string]any)
	content := message["content"].(map[string]any)
	require.Equal(t, "text", content["content_type"])
	require.Equal(t, []any{"a cat"}, content["parts"])
	_, hasAttachments := message["metadata"].(map[string]any)["attachments"]
	require.False(t, hasAttachments, "no attachments key on a plain generation")
}

func TestResolveImageURL_DataURIAndRejections(t *testing.T) {
	raw := testPNG(t, 4, 4)
	data, mimeType, err := chatgptWebResolveImageURL(context.Background(),
		"data:image/png;base64,"+base64.StdEncoding.EncodeToString(raw))
	require.NoError(t, err)
	require.Equal(t, raw, data)
	require.Equal(t, "image/png", mimeType)

	for name, url := range map[string]string{
		"empty":        "",
		"not base64":   "data:image/png,rawbytes",
		"bad scheme":   "ftp://example.com/a.png",
		"file scheme":  "file:///etc/passwd",
		"malformed":    "data:image/png;base64",
		"bad encoding": "data:image/png;base64,!!!!",
	} {
		_, _, err := chatgptWebResolveImageURL(context.Background(), url)
		require.Error(t, err, name)
	}
}

func TestChatGPTWebUnsupportedReason_MaskOnly(t *testing.T) {
	require.Empty(t, chatgptWebUnsupportedReason(nil))
	require.Empty(t, chatgptWebUnsupportedReason(&OpenAIImagesRequest{Endpoint: openAIImagesEditsEndpoint}),
		"a plain edit is supported now")
	require.Equal(t, "mask", chatgptWebUnsupportedReason(&OpenAIImagesRequest{
		Endpoint: openAIImagesEditsEndpoint, MaskImageURL: "https://example.com/m.png"}))
	require.Equal(t, "mask", chatgptWebUnsupportedReason(&OpenAIImagesRequest{
		Endpoint: openAIImagesEditsEndpoint, MaskUpload: &OpenAIImagesUpload{Data: []byte("x")}}))
}

// The edit path puts the client's own image into the conversation. If image
// collection ever stopped distinguishing author and generation metadata, the
// backend would hand the caller back their own input as the "edited" result —
// the same silent wrong answer in a new form.
func TestGeneratedImageIDs_IgnoresTheUsersOwnAttachment(t *testing.T) {
	detail := map[string]any{"messages": []any{
		// What uploadInputImages just attached.
		map[string]any{
			"author":   map[string]any{"role": "user"},
			"metadata": map[string]any{"attachments": []any{map[string]any{"id": "file-user-input"}}},
			"content": map[string]any{
				"content_type": "multimodal_text",
				"parts": []any{
					map[string]any{
						"content_type":  "image_asset_pointer",
						"asset_pointer": "file-service://file-user-input",
					},
					"make it blue",
				},
			},
		},
		// What the model drew in response.
		map[string]any{
			"author":   map[string]any{"role": "tool", "name": "image_gen"},
			"metadata": map[string]any{"image_gen_async": true},
			"content": map[string]any{
				"content_type": "multimodal_text",
				"parts": []any{map[string]any{
					"content_type":  "image_asset_pointer",
					"asset_pointer": "sediment://file-generated",
					"metadata":      map[string]any{"generation": true},
				}},
			},
		},
	}}

	require.Equal(t, []string{"file-generated"}, chatgptWebGeneratedImageIDs(detail),
		"only the generated image may be returned, never the caller's input")
}
