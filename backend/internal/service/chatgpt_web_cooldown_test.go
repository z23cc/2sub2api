//go:build unit

package service

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The exact 429 body production returns for a spent image allowance.
func capExceededError() error {
	return fmt.Errorf("chatgpt_web conversation: %w", &chatgptWebUpstreamError{
		StatusCode: http.StatusTooManyRequests,
		Path:       "/backend-api/f/conversation",
		Body: []byte(`{"detail":{"message":"You have sent too many messages to the model. Please try again later.",` +
			`"code":"model_cap_exceeded","clears_in":5744}}`),
	})
}

func TestQuotaReset_UsesUpstreamClearsIn(t *testing.T) {
	now := time.Now()
	resetAt, confidence := chatgptWebQuotaReset(capExceededError(), now)

	require.Equal(t, now.Add(5744*time.Second), resetAt,
		"upstream stated the window, so it is used verbatim")
	require.Equal(t, ImageQuotaConfidenceAuthoritative, confidence)
	require.Greater(t, resetAt.Sub(now), time.Hour,
		"the real window is longer than the hour this used to assume")
}

func TestQuotaReset_FallsBackWhenUpstreamSaysNothing(t *testing.T) {
	now := time.Now()
	for name, err := range map[string]error{
		"no clears_in": fmt.Errorf("x: %w", &chatgptWebUpstreamError{
			StatusCode: 429, Body: []byte(`{"detail":{"code":"model_cap_exceeded"}}`)}),
		"not an upstream error": errors.New("chatgpt_web: rate limit exceeded"),
		"empty body":            fmt.Errorf("x: %w", &chatgptWebUpstreamError{StatusCode: 429}),
	} {
		resetAt, confidence := chatgptWebQuotaReset(err, now)
		require.Equal(t, now.Add(chatgptWebQuotaCooldown), resetAt, name)
		require.Equal(t, ImageQuotaConfidenceEstimated, confidence,
			"%s: a guess must not be filed as authoritative", name)
	}
}

// clears_in is remote input. One absurd value must not park an account for
// good, nor let a zero-length window spin.
func TestQuotaReset_ClampsAbsurdValues(t *testing.T) {
	now := time.Now()
	for name, tc := range map[string]struct {
		clearsIn string
		want     time.Duration
	}{
		"a year":        {"31536000", chatgptWebMaxQuotaCooldown},
		"one second":    {"1", chatgptWebMinQuotaCooldown},
		"within bounds": {"3600", time.Hour},
	} {
		err := fmt.Errorf("x: %w", &chatgptWebUpstreamError{StatusCode: 429,
			Body: []byte(`{"detail":{"code":"model_cap_exceeded","clears_in":` + tc.clearsIn + `}}`)})
		resetAt, confidence := chatgptWebQuotaReset(err, now)
		require.Equal(t, now.Add(tc.want), resetAt, name)
		require.Equal(t, ImageQuotaConfidenceAuthoritative, confidence, name)
	}
	// A negative or zero value is upstream saying nothing useful.
	err := fmt.Errorf("x: %w", &chatgptWebUpstreamError{StatusCode: 429,
		Body: []byte(`{"detail":{"clears_in":0}}`)})
	_, confidence := chatgptWebQuotaReset(err, now)
	require.Equal(t, ImageQuotaConfidenceEstimated, confidence)
}

// A short rate limit and a spent daily cap say "too many requests" in the same
// words. Upstream's code is what tells them apart.
func TestIsQuotaError_PrefersUpstreamCodeOverMessageFragments(t *testing.T) {
	require.True(t, chatgptWebIsQuotaError(capExceededError()))

	shortLimit := fmt.Errorf("chatgpt_web conversation: %w", &chatgptWebUpstreamError{
		StatusCode: 429, Path: "/backend-api/f/conversation",
		Body: []byte(`{"detail":{"message":"Too many requests. Please try again later.","code":"rate_limit_exceeded"}}`),
	})
	require.False(t, chatgptWebIsQuotaError(shortLimit),
		"a seconds-long rate limit must not spend the account's allowance")

	// No code at all: the message fragments remain the fallback.
	require.True(t, chatgptWebIsQuotaError(fmt.Errorf("x: %w", &chatgptWebUpstreamError{
		StatusCode: 429, Body: []byte(`{"detail":"You have sent too many messages"}`)})))
	require.False(t, chatgptWebIsQuotaError(errors.New("chatgpt_web: network timeout")))
	require.False(t, chatgptWebIsQuotaError(nil))
}

func TestUpstreamError_PreservesLegacyMessages(t *testing.T) {
	// The message-fragment classifiers still read these strings, so the typed
	// error must render exactly what the old fmt.Errorf produced.
	plain := &chatgptWebUpstreamError{StatusCode: 429, Path: "/backend-api/f/conversation", Body: []byte(`{"a":1}`)}
	require.Equal(t, `chatgpt_web: HTTP 429 on /backend-api/f/conversation: {"a":1}`, plain.Error())

	unauthorized := &chatgptWebUpstreamError{StatusCode: 401, Path: "/x",
		Body: []byte(`{"detail":"Unauthorized"}`), message: "chatgpt_web: access token invalidated (401)"}
	require.Equal(t, "chatgpt_web: access token invalidated (401)", unauthorized.Error())
	require.Equal(t, []byte(`{"detail":"Unauthorized"}`), unauthorized.Body,
		"the body is kept so the gateway's OAuth 401 handling can read it")
}

func TestUpstreamErrorFrom_UnwrapsThroughWrapping(t *testing.T) {
	inner := &chatgptWebUpstreamError{StatusCode: 401, Body: []byte(`{"detail":"Unauthorized"}`)}
	wrapped := fmt.Errorf("chatgpt_web chat_requirements: %w", fmt.Errorf("sentinel: %w", inner))

	got := chatgptWebUpstreamErrorFrom(wrapped)
	require.NotNil(t, got)
	require.Equal(t, 401, got.StatusCode)
	require.Nil(t, chatgptWebUpstreamErrorFrom(errors.New("plain")))
	require.Nil(t, chatgptWebUpstreamErrorFrom(nil))
}

func TestUpstreamError_ErrorCode(t *testing.T) {
	for body, want := range map[string]string{
		`{"detail":{"code":"model_cap_exceeded"}}`: "model_cap_exceeded",
		`{"code":"rate_limit_exceeded"}`:           "rate_limit_exceeded",
		`{"error":{"code":"token_revoked"}}`:       "token_revoked",
		`{"detail":"Unauthorized"}`:                "",
		`not json`:                                 "",
	} {
		require.Equal(t, want, (&chatgptWebUpstreamError{Body: []byte(body)}).ErrorCode(), body)
	}
}
