//go:build unit

package service

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type stubImageStorage struct {
	saved map[string][]byte
	err   error
}

func (s *stubImageStorage) Save(_ context.Context, key, _ string, data []byte) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	if s.saved == nil {
		s.saved = map[string][]byte{}
	}
	s.saved[key] = data
	return "https://cdn.example.com/" + key, nil
}

func offloadBody(t *testing.T) []byte {
	t.Helper()
	return []byte(`{"created":1,"data":[{"b64_json":"` +
		base64.StdEncoding.EncodeToString([]byte("png-bytes")) + `","revised_prompt":"a cat"}]}`)
}

func offloadService(storage ImageStorage) *OpenAIGatewayService {
	svc := &OpenAIGatewayService{}
	uploader := NewImageResultUploader(storage, "images/", 1<<20, nil)
	svc.SetImageStorageResolver(func() (*ImageResultUploader, bool) { return uploader, true })
	return svc
}

func TestOpenAIImagesURLBody_HostsWhenStorageConfigured(t *testing.T) {
	storage := &stubImageStorage{}
	body := offloadService(storage).openAIImagesURLBody(context.Background(), offloadBody(t), "png")

	url := gjson.GetBytes(body, "data.0.url").String()
	require.True(t, strings.HasPrefix(url, "https://cdn.example.com/images/"), url)
	require.False(t, gjson.GetBytes(body, "data.0.b64_json").Exists(), "hosting replaces the inline copy")
	require.Equal(t, "a cat", gjson.GetBytes(body, "data.0.revised_prompt").String())
	require.Len(t, storage.saved, 1)
	for _, data := range storage.saved {
		require.Equal(t, []byte("png-bytes"), data, "the stored object is the decoded image")
	}
}

// The images are generated and the quota already spent by this point, so a
// storage outage must degrade to the old inline behaviour, never fail.
func TestOpenAIImagesURLBody_FallsBackToDataURIOnStorageFailure(t *testing.T) {
	svc := offloadService(&stubImageStorage{err: errors.New("bucket unreachable")})
	body := svc.openAIImagesURLBody(context.Background(), offloadBody(t), "png")

	url := gjson.GetBytes(body, "data.0.url").String()
	require.True(t, strings.HasPrefix(url, "data:image/png;base64,"), url)
	require.False(t, gjson.GetBytes(body, "data.0.b64_json").Exists())
}

func TestOpenAIImagesURLBody_FallsBackWhenStorageDisabled(t *testing.T) {
	svc := &OpenAIGatewayService{}
	svc.SetImageStorageResolver(func() (*ImageResultUploader, bool) { return nil, false })
	body := svc.openAIImagesURLBody(context.Background(), offloadBody(t), "png")
	require.True(t, strings.HasPrefix(gjson.GetBytes(body, "data.0.url").String(), "data:image/png;base64,"))

	// No resolver at all behaves the same, so an unwired deployment keeps
	// the behaviour it had before object storage existed.
	plain := (&OpenAIGatewayService{}).openAIImagesURLBody(context.Background(), offloadBody(t), "png")
	require.True(t, strings.HasPrefix(gjson.GetBytes(plain, "data.0.url").String(), "data:image/png;base64,"))
}

func TestOpenAIImagesURLBody_MultipleImages(t *testing.T) {
	storage := &stubImageStorage{}
	one := base64.StdEncoding.EncodeToString([]byte("first"))
	two := base64.StdEncoding.EncodeToString([]byte("second"))
	body := []byte(`{"created":1,"data":[{"b64_json":"` + one + `"},{"b64_json":"` + two + `"}]}`)

	body = offloadService(storage).openAIImagesURLBody(context.Background(), body, "png")
	require.Len(t, storage.saved, 2, "every image is hosted, not just the first")
	require.True(t, gjson.GetBytes(body, "data.0.url").Exists())
	require.True(t, gjson.GetBytes(body, "data.1.url").Exists())
}
