//go:build unit

package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// realProxyConnectError produces the exact error shape a dead proxy yields in
// production — `proxyconnect tcp: dial tcp <ip>:<port>: i/o timeout` — by
// dialing a black-holed address through http.Transport. Constructing it by
// hand (errors.New("i/o timeout")) would prove nothing: the whole point is
// that the real error carries *net.OpError and matches context.DeadlineExceeded.
func realProxyConnectError(t *testing.T) error {
	t.Helper()
	tr := &http.Transport{
		Proxy:       http.ProxyURL(&url.URL{Scheme: "http", Host: "10.255.255.1:50101"}),
		DialContext: (&net.Dialer{Timeout: 50 * time.Millisecond}).DialContext,
	}
	req, err := http.NewRequest(http.MethodGet, "https://chatgpt.com/", nil)
	require.NoError(t, err)
	_, err = tr.RoundTrip(req)
	require.Error(t, err, "dialing a black-holed proxy must fail")
	// Wrapped the way chatgptWebClient.generateImage wraps it.
	return fmt.Errorf("chatgpt_web chat_requirements: %w", err)
}

func TestChatGPTWebProxyConnectFailure_CatchesRealDialFailure(t *testing.T) {
	require.True(t, chatgptWebProxyConnectFailure(realProxyConnectError(t)))
}

func TestChatGPTWebProxyConnectFailure_IgnoresNonEgressErrors(t *testing.T) {
	for name, err := range map[string]error{
		"quota 429": fmt.Errorf("chatgpt_web conversation: %w",
			errors.New(`chatgpt_web: HTTP 429 on /backend-api/f/conversation: {"detail":{"message":"You have sent too many messages"}}`)),
		"poll timeout":  fmt.Errorf("chatgpt_web poll_images: %w", errors.New("chatgpt_web: image generation timed out")),
		"too many reqs": fmt.Errorf("chatgpt_web poll_images: %w", errors.New(`chatgpt_web: HTTP 429: {"detail":"Too many requests"}`)),
		"auth 401":      errors.New("chatgpt_web: access token invalidated (401)"),
		"nil-ish":       errors.New("some other failure"),
	} {
		require.False(t, chatgptWebProxyConnectFailure(err), "%s must not blame the proxy", name)
	}
}

// The end-to-end point of the change: two real dial failures quarantine the
// proxy, and the scheduler's own predicate then rejects every account behind it.
func TestObserveChatGPTWebProxyOutcome_QuarantinesAndStopsScheduling(t *testing.T) {
	svc := &OpenAIGatewayService{}
	const proxyID int64 = 33
	proxy := &Proxy{ID: proxyID, FallbackMode: FallbackModeNone}
	account := &Account{ID: 153, Platform: PlatformOpenAI, ProxyID: &proxy.ID, Proxy: proxy}
	ctx := context.Background()

	require.False(t, svc.isOpenAIProxyStreamQuarantined(ctx, account), "healthy to start")

	dialErr := realProxyConnectError(t)
	// Default threshold is 2 failures inside a 60s window. The 3s collapse
	// window merges bursts, so space these out the way 20.7s attempts are.
	svc.observeChatGPTWebProxyOutcome(account, proxyID, dialErr)
	require.False(t, svc.isOpenAIProxyStreamQuarantined(ctx, account), "one failure is not enough")

	svc.getOpenAIProxyStreamCircuit().recordFailure(proxyID, time.Now().Add(10*time.Second))
	require.True(t, svc.isOpenAIProxyStreamQuarantined(ctx, account),
		"two failures must quarantine the proxy and unschedule its accounts")

	// A success proves the egress works again and releases every account on it.
	svc.observeChatGPTWebProxyOutcome(account, proxyID, nil)
	require.False(t, svc.isOpenAIProxyStreamQuarantined(ctx, account), "success clears the quarantine")
}

func TestObserveChatGPTWebProxyOutcome_QuotaErrorsNeverQuarantine(t *testing.T) {
	svc := &OpenAIGatewayService{}
	const proxyID int64 = 34
	proxy := &Proxy{ID: proxyID, FallbackMode: FallbackModeNone}
	account := &Account{ID: 211, Platform: PlatformOpenAI, ProxyID: &proxy.ID, Proxy: proxy}

	quota := fmt.Errorf("chatgpt_web conversation: %w",
		errors.New(`chatgpt_web: HTTP 429: {"detail":{"message":"You have sent too many messages"}}`))
	for i := 0; i < 10; i++ {
		svc.observeChatGPTWebProxyOutcome(account, proxyID, quota)
	}
	require.False(t, svc.isOpenAIProxyStreamQuarantined(context.Background(), account),
		"account quota must never take the shared proxy out of rotation")
}

// A direct request carries no proxy identity, so it must not blame or heal one.
func TestObserveChatGPTWebProxyOutcome_DirectEgressIsIgnored(t *testing.T) {
	svc := &OpenAIGatewayService{}
	const proxyID int64 = 35
	proxy := &Proxy{ID: proxyID, FallbackMode: FallbackModeNone}
	account := &Account{ID: 182, Platform: PlatformOpenAI, ProxyID: &proxy.ID, Proxy: proxy}

	dialErr := realProxyConnectError(t)
	svc.observeChatGPTWebProxyOutcome(account, 0, dialErr)
	svc.observeChatGPTWebProxyOutcome(account, 0, dialErr)
	require.False(t, svc.isOpenAIProxyStreamQuarantined(context.Background(), account))
}
