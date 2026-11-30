package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	// chatgptWebUploadUseCase is what the web composer sends for an image
	// attached to a message, as opposed to a profile picture or a library file.
	chatgptWebUploadUseCase = "multimodal"
	// chatgptWebMaxInputImageBytes bounds a decoded data URI and a fetched http
	// image alike. The web interface refuses far smaller files than this; the
	// limit is here so a hostile input cannot make us buffer unbounded bytes.
	chatgptWebMaxInputImageBytes = 24 << 20
	// chatgptWebInputImageTimeout bounds fetching one client-supplied image URL.
	chatgptWebInputImageTimeout = 20 * time.Second
)

// chatgptWebInputImageClient fetches client-supplied http(s) image URLs. The
// URL comes from the request body, so this must be the SSRF-safe client: a
// plain fetch would let a caller reach postgres, redis or the host's metadata
// service from inside the container network.
//
// It deliberately does not go through the account's proxy: this is our own
// fetch of a third-party URL, not part of the ChatGPT session.
var chatgptWebInputImageClient = newSSRFSafeHTTPClient(chatgptWebInputImageTimeout)

// chatgptWebInputImage is one image the caller wants edited, already resolved
// to bytes but not yet uploaded.
type chatgptWebInputImage struct {
	Data     []byte
	MimeType string
	FileName string
}

// uploadInputImages uploads every input image for one request. It must run
// after chatRequirements: the file service rejects a request that carries
// neither the client build/version from bootstrap nor the sentinel tokens.
func (c *chatgptWebClient) uploadInputImages(ctx context.Context, inputs []chatgptWebInputImage) ([]chatgptWebAttachment, error) {
	if len(inputs) == 0 {
		return nil, nil
	}
	attachments := make([]chatgptWebAttachment, 0, len(inputs))
	for _, input := range inputs {
		attachment, err := c.uploadImage(ctx, input.Data, input.MimeType, input.FileName)
		if err != nil {
			return nil, err
		}
		attachments = append(attachments, attachment)
	}
	return attachments, nil
}

// chatgptWebAttachment is one image already uploaded to the web interface's
// file service, in the shape the conversation message refers to it by.
type chatgptWebAttachment struct {
	FileID   string
	FileName string
	MimeType string
	Size     int
	Width    int
	Height   int
}

// uploadImage puts one image into the web interface's file service and returns
// the attachment a conversation message can reference. The three steps mirror
// what the web composer does: reserve a file, PUT the bytes to the storage URL
// it hands back, then tell the backend the upload finished.
func (c *chatgptWebClient) uploadImage(ctx context.Context, data []byte, mimeType, fileName string) (chatgptWebAttachment, error) {
	if len(data) == 0 {
		return chatgptWebAttachment{}, fmt.Errorf("chatgpt_web: empty input image")
	}
	if len(data) > chatgptWebMaxInputImageBytes {
		return chatgptWebAttachment{}, fmt.Errorf("chatgpt_web: input image is %d bytes, over the %d byte limit",
			len(data), chatgptWebMaxInputImageBytes)
	}
	if mimeType = strings.TrimSpace(mimeType); mimeType == "" {
		mimeType = http.DetectContentType(data)
	}
	if !strings.HasPrefix(strings.ToLower(mimeType), "image/") {
		return chatgptWebAttachment{}, fmt.Errorf("chatgpt_web: input %q is not an image", mimeType)
	}
	if fileName = strings.TrimSpace(fileName); fileName == "" {
		fileName = uuid.NewString() + chatgptWebImageExtension(mimeType)
	}

	fileID, uploadURL, err := c.reserveUpload(ctx, fileName, len(data))
	if err != nil {
		return chatgptWebAttachment{}, err
	}
	if err := c.putUploadBytes(ctx, uploadURL, data, mimeType); err != nil {
		return chatgptWebAttachment{}, err
	}
	if err := c.confirmUpload(ctx, fileID); err != nil {
		return chatgptWebAttachment{}, err
	}

	width, height := chatgptWebImageDimensions(data)
	return chatgptWebAttachment{
		FileID: fileID, FileName: fileName, MimeType: mimeType,
		Size: len(data), Width: width, Height: height,
	}, nil
}

// reserveUpload asks the backend for a file slot and the storage URL to put the
// bytes at.
func (c *chatgptWebClient) reserveUpload(ctx context.Context, fileName string, size int) (fileID, uploadURL string, err error) {
	body, _ := json.Marshal(map[string]any{
		"file_name":           fileName,
		"file_size":           size,
		"reset_rate_limits":   false,
		"timezone_offset_min": -480,
		"use_case":            chatgptWebUploadUseCase,
	})
	resp, err := c.doRetry(ctx, http.MethodPost, "/backend-api/files", body)
	if err != nil {
		return "", "", fmt.Errorf("chatgpt_web upload_reserve: %w", err)
	}
	defer resp.Body.Close()
	var reserved struct {
		FileID    string `json:"file_id"`
		UploadURL string `json:"upload_url"`
		Status    string `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&reserved); err != nil {
		return "", "", fmt.Errorf("chatgpt_web upload_reserve decode: %w", err)
	}
	if reserved.FileID == "" || reserved.UploadURL == "" {
		return "", "", fmt.Errorf("chatgpt_web: upload_reserve returned no file_id/upload_url (status %q)", reserved.Status)
	}
	return reserved.FileID, reserved.UploadURL, nil
}

// putUploadBytes sends the image to the storage URL. It builds its own headers
// instead of using applyHeaders: that URL is on a different host and carries
// its own signature, so the account's bearer token and device identity must
// never travel with it. It still goes out through the account's proxy, so the
// upload leaves from the same address as the rest of the session — and a dead
// proxy here produces the same wrapped proxyconnect error the circuit reads.
func (c *chatgptWebClient) putUploadBytes(ctx context.Context, uploadURL string, data []byte, mimeType string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, uploadURL, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("chatgpt_web upload_put: %w", err)
	}
	req.ContentLength = int64(len(data))
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Content-Type", mimeType)
	req.Header.Set("X-Ms-Blob-Type", "BlockBlob")
	req.Header.Set("X-Ms-Version", "2020-04-08")
	req.Header.Set("User-Agent", chatgptWebUserAgent)
	req.Header.Set("Origin", chatgptWebBaseURL)
	req.Header.Set("Referer", chatgptWebBaseURL+"/")

	resp, err := c.upstream.Do(req, c.proxyURL, c.accountID, c.concurrency)
	if err != nil {
		return fmt.Errorf("chatgpt_web upload_put: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("chatgpt_web: upload storage returned HTTP %d: %s", resp.StatusCode, string(detail))
	}
	return nil
}

// confirmUpload is what makes the uploaded file referenceable by a message.
func (c *chatgptWebClient) confirmUpload(ctx context.Context, fileID string) error {
	resp, err := c.doRetry(ctx, http.MethodPost, "/backend-api/files/"+fileID+"/uploaded", []byte("{}"))
	if err != nil {
		return fmt.Errorf("chatgpt_web upload_confirm: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return nil
}

func chatgptWebImageExtension(mimeType string) string {
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	default:
		return ".png"
	}
}

// chatgptWebImageDimensions reports the image's pixel size, or 0x0 when it
// cannot be read. The attachment is accepted either way; the numbers only tell
// the web interface how to lay its thumbnail out.
func chatgptWebImageDimensions(data []byte) (int, int) {
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		return cfg.Width, cfg.Height
	}
	// The standard decoders do not cover WebP; reuse the header probe the
	// images endpoint already has.
	if len(data) >= 30 {
		if width, height, ok := detectOpenAIWebPDimensions(data[:30]); ok {
			return width, height
		}
	}
	return 0, 0
}

// chatgptWebResolveImageURL turns one entry of the request's input images into
// bytes. Both forms the gateway produces are accepted: a base64 data URI, which
// is what the chat-completions bridge emits, and an http(s) URL, which is
// fetched through the SSRF-safe client.
func chatgptWebResolveImageURL(ctx context.Context, raw string) ([]byte, string, error) {
	raw = strings.TrimSpace(raw)
	lowered := strings.ToLower(raw)
	switch {
	case raw == "":
		return nil, "", fmt.Errorf("chatgpt_web: empty input image url")

	case strings.HasPrefix(lowered, "data:"):
		comma := strings.IndexByte(raw, ',')
		if comma < 0 {
			return nil, "", fmt.Errorf("chatgpt_web: malformed data url")
		}
		meta := raw[len("data:"):comma]
		if !strings.Contains(strings.ToLower(meta), "base64") {
			return nil, "", fmt.Errorf("chatgpt_web: only base64 data urls are supported")
		}
		mimeType := meta
		if idx := strings.IndexByte(meta, ';'); idx >= 0 {
			mimeType = meta[:idx]
		}
		data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw[comma+1:]))
		if err != nil {
			return nil, "", fmt.Errorf("chatgpt_web: decode data url: %w", err)
		}
		return data, strings.TrimSpace(mimeType), nil

	case strings.HasPrefix(lowered, "http://"), strings.HasPrefix(lowered, "https://"):
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
		if err != nil {
			return nil, "", fmt.Errorf("chatgpt_web: fetch input image: %w", err)
		}
		resp, err := chatgptWebInputImageClient.Do(req)
		if err != nil {
			return nil, "", fmt.Errorf("chatgpt_web: fetch input image: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, "", fmt.Errorf("chatgpt_web: input image url returned HTTP %d", resp.StatusCode)
		}
		// One byte over the limit is read on purpose, so an oversized body is
		// rejected instead of being silently truncated into a corrupt image.
		data, err := io.ReadAll(io.LimitReader(resp.Body, chatgptWebMaxInputImageBytes+1))
		if err != nil {
			return nil, "", fmt.Errorf("chatgpt_web: read input image: %w", err)
		}
		if len(data) > chatgptWebMaxInputImageBytes {
			return nil, "", fmt.Errorf("chatgpt_web: input image exceeds %d bytes", chatgptWebMaxInputImageBytes)
		}
		return data, strings.TrimSpace(resp.Header.Get("Content-Type")), nil
	}
	return nil, "", fmt.Errorf("chatgpt_web: unsupported input image url scheme")
}
