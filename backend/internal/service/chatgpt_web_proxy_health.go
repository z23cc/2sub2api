package service

import (
	"errors"
	"log/slog"
	"net"
	"time"
)

// chatgptWebProxyConnectFailure reports whether err is a failure to reach the
// account's proxy, i.e. the request never left this host. Only that class of
// failure says anything about the egress: a 429 "too many messages", a slow
// render or a poll timeout is the account's or ChatGPT's problem, and counting
// those would quarantine a perfectly healthy proxy on account quota.
//
// http.Transport reports it as *net.OpError{Op: "proxyconnect"}, which survives
// the client's %w wrapping, so this is a typed check rather than a string match.
func chatgptWebProxyConnectFailure(err error) bool {
	var opErr *net.OpError
	return errors.As(err, &opErr) && opErr.Op == "proxyconnect"
}

// observeChatGPTWebProxyOutcome feeds the shared, proxy-ID keyed circuit that
// the account scheduler already consults (it rejects candidates with reason
// "proxy_stream_quarantined"). Quarantining the proxy is what takes every
// account behind it out of rotation at once.
//
// Without this the web backend's transport failures were invisible to the rest
// of the gateway. A non-quota failure is deliberately not punished on the
// account, so a dead proxy left its accounts fully schedulable: every request
// re-picked them and paid another dial timeout. Production on 2026-11-30 showed
// 4 accounts behind 2 dead proxies re-selected 221-223 times each in 50 minutes,
// at 20.7 s per attempt.
//
// recordOpenAIProxyStreamDisconnect is deliberately NOT reused here: it drops
// any error matching context.DeadlineExceeded, and http.Transport's proxyconnect
// dial timeout — the exact production failure — does match it.
//
// egressProxyID must be the proxy the request actually used; zero means the
// request went direct and the circuit must learn nothing from it.
func (s *OpenAIGatewayService) observeChatGPTWebProxyOutcome(account *Account, egressProxyID int64, err error) {
	if s == nil || egressProxyID <= 0 {
		return
	}
	circuit := s.getOpenAIProxyStreamCircuit()
	if circuit == nil {
		return
	}
	if err == nil {
		// The whole flow completed through this proxy, so it is demonstrably
		// healthy; drop any failures counted against it.
		circuit.recordSuccess(egressProxyID)
		return
	}
	if !chatgptWebProxyConnectFailure(err) {
		// Reached the proxy, so this tells us nothing about the egress. Neither
		// blame nor clear it.
		return
	}
	tripped, until := circuit.recordFailure(egressProxyID, time.Now())
	if !tripped {
		return
	}
	accountID := int64(0)
	if account != nil {
		accountID = account.ID
	}
	slog.Warn("chatgpt_web_proxy_quarantined",
		"proxy_id", egressProxyID,
		"account_id", accountID,
		"until", until,
		"error", err,
	)
}
