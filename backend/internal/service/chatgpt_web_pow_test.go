//go:build unit

package service

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestChatGPTWebPOW_BuildPToken(t *testing.T) {
	pow := chatgptWebPOW{}
	token := pow.buildPToken(
		chatgptWebUserAgent,
		[]string{"https://chatgpt.com/backend-api/sentinel/sdk.js"},
		"test-build",
	)
	require.True(t, strings.HasPrefix(token, "gAAAAAC"), "pToken must start with gAAAAAC")
	require.Greater(t, len(token), 20)
}

func TestChatGPTWebPOW_BuildConfig(t *testing.T) {
	pow := chatgptWebPOW{}
	config := pow.buildConfig(
		chatgptWebUserAgent,
		[]string{"https://chatgpt.com/backend-api/sentinel/sdk.js"},
		"test-build",
	)
	require.Len(t, config, 25, "config must have 25 elements")
	require.Equal(t, chatgptWebUserAgent, config[4])
	require.Equal(t, "test-build", config[6])
}

func TestChatGPTWebScriptSrcParser(t *testing.T) {
	html := `<!DOCTYPE html><html data-build="abc123" data-seq="42"><head><script src="https://cdn.example.com/app.js"></script></head><body></body></html>`
	parser := chatgptWebScriptSrcParser{}
	err := parser.parse(strings.NewReader(html))
	require.NoError(t, err)
	require.Equal(t, "abc123", parser.DataBuild)
	require.Equal(t, "42", parser.BuildNumber)
	require.Contains(t, parser.ScriptSources, "https://cdn.example.com/app.js")
}

func TestChatGPTWebTurnstile_XORString(t *testing.T) {
	ts := chatgptWebTurnstile{}
	// XOR with empty key returns original.
	require.Equal(t, "hello", ts.xorString("hello", ""))
	// XOR twice with same key returns original.
	xored := ts.xorString("hello", "key")
	require.Equal(t, "hello", ts.xorString(xored, "key"))
}

func TestChatGPTWebTurnstile_ToString(t *testing.T) {
	ts := chatgptWebTurnstile{}
	require.Equal(t, "undefined", ts.toString(nil))
	require.Equal(t, "hello", ts.toString("hello"))
	require.Equal(t, "42", ts.toString(float64(42)))
	require.Equal(t, "42", ts.toString(42))
	require.Equal(t, "True", ts.toString(true))
	require.Equal(t, "False", ts.toString(false))
	require.Equal(t, "[object Math]", ts.toString("window.Math"))
}
