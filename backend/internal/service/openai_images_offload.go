package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"
)

// SetImageStorageResolver binds the object storage used to host images
// returned in url format. Without it, url responses stay inline data URIs.
func (s *OpenAIGatewayService) SetImageStorageResolver(resolver ImageStorageResolver) {
	if s == nil {
		return
	}
	s.imageStorageResolver = resolver
}

// offloadImagesToObjectStorage uploads the response's images and rewrites
// each item to a hosted url, dropping b64_json. It reports false when
// storage is not configured or the upload failed, and in that case the body
// comes back untouched so the caller can fall back to a data URI.
//
// A storage failure must never fail the request: by this point the images
// are generated and the account's quota is already spent.
func (s *OpenAIGatewayService) offloadImagesToObjectStorage(ctx context.Context, body []byte) ([]byte, bool) {
	if s == nil || s.imageStorageResolver == nil || len(body) == 0 {
		return body, false
	}
	uploader, enabled := s.imageStorageResolver()
	if !enabled || uploader == nil {
		return body, false
	}
	objectID := "img_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	rewritten, err := uploader.Rewrite(ctx, objectID, body)
	if err != nil {
		slog.Warn("openai_images_offload_failed", "object_id", objectID, "error", err)
		return body, false
	}
	return rewritten, true
}

// openAIImagesURLBody renders the images response in url format: a hosted
// link when object storage is configured, otherwise the inline data URI
// this endpoint has always returned.
func (s *OpenAIGatewayService) openAIImagesURLBody(ctx context.Context, body []byte, outputFormat string) []byte {
	if rewritten, ok := s.offloadImagesToObjectStorage(ctx, body); ok {
		return rewritten
	}
	return openAIImagesDataURIBody(body, outputFormat)
}

// openAIImagesDataURIBody converts every b64_json item into a data URI.
func openAIImagesDataURIBody(body []byte, outputFormat string) []byte {
	for i, item := range gjson.GetBytes(body, "data").Array() {
		format := item.Get("output_format").String()
		if format == "" {
			format = outputFormat
		}
		body = codexDirectImageURL(body, fmt.Sprintf("data.%d.", i), format)
	}
	return body
}
