package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// chatgptWebClient talks to the ChatGPT web interface
// (chatgpt.com/backend-api) using a free or paid account's access token
// routed through its configured proxy.
//
// Unlike the reference implementation (chatgpt2api) which uses
// tls-client directly, this client goes through sub2api's HTTPUpstream
// so the existing concurrency, proxy-lease and observability wiring apply.
type chatgptWebClient struct {
	upstream    HTTPUpstream
	accessToken string
	accountID   int64
	concurrency int
	proxyURL    string

	// Per-request sentinel tokens, populated by chatRequirements.
	sentinel  string
	proof     string
	turnstile string

	// Browser-shaped identifiers.
	deviceID  string
	sessionID string
	build     string
	version   string
}

const (
	chatgptWebBaseURL   = "https://chatgpt.com"
	chatgptWebUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/157.0.0.0 Safari/537.36"

	chatgptWebDefaultDataBuild = "5750d92c02e7d1b6aa2ea1ffdb1c1fb376272952"

	chatgptWebImagePollTimeout      = 120 * time.Second
	chatgptWebImagePollInterval     = 3 * time.Second
	chatgptWebImagePollInitialWait  = 5 * time.Second
	chatgptWebRetryBudget           = 15 * time.Second
	chatgptWebRetryBaseDelay        = 700 * time.Millisecond
	chatgptWebRetryMaxDelay         = 10 * time.Second
	chatgptWebBootstrapCacheTTL     = 6 * time.Hour
)

// Global bootstrap cache: shared across all chatgptWebClient instances.
var (
	chatgptWebBootstrapMu        sync.Mutex
	chatgptWebBootstrapCompleted bool
	chatgptWebBootstrapAt        time.Time
	chatgptWebBootstrapBuild     string
	chatgptWebBootstrapVersion   = chatgptWebDefaultDataBuild
	chatgptWebBootstrapScripts   = []string{"https://chatgpt.com/backend-api/sentinel/sdk.js"}
)

func newChatGPTWebClient(upstream HTTPUpstream, accessToken string, accountID int64, concurrency int, proxyURL string) *chatgptWebClient {
	return &chatgptWebClient{
		upstream:    upstream,
		accessToken: accessToken,
		accountID:   accountID,
		concurrency: concurrency,
		proxyURL:    proxyURL,
		deviceID:    uuid.NewString(),
		sessionID:   uuid.NewString(),
		build:       "",
		version:     chatgptWebDefaultDataBuild,
	}
}

// generateImage runs the full flow: bootstrap → chatRequirements →
// conversation (with picture_v2 hint) → poll for image IDs → download.
// Returns the raw image bytes and the conversation ID (for cleanup).
//
// inputs carry the images an edit request wants changed. They are uploaded
// here rather than by the caller because the file service only accepts a
// request once bootstrap has supplied the client build/version and
// chatRequirements the sentinel tokens; uploading before that answers 401.
//
// An upload failure is returned, never swallowed: continuing would send a
// prompt-only turn and answer an edit with a brand-new picture.
func (c *chatgptWebClient) generateImage(ctx context.Context, prompt string, model string, inputs []chatgptWebInputImage) ([]byte, string, error) {
	if err := c.bootstrap(ctx); err != nil {
		return nil, "", fmt.Errorf("chatgpt_web bootstrap: %w", err)
	}
	if err := c.chatRequirements(ctx); err != nil {
		return nil, "", fmt.Errorf("chatgpt_web chat_requirements: %w", err)
	}
	attachments, err := c.uploadInputImages(ctx, inputs)
	if err != nil {
		return nil, "", err
	}
	conversationID, err := c.startImageConversation(ctx, prompt, model, attachments)
	if err != nil {
		return nil, "", fmt.Errorf("chatgpt_web conversation: %w", err)
	}
	ids, err := c.pollImages(ctx, conversationID)
	if err != nil {
		return nil, conversationID, fmt.Errorf("chatgpt_web poll_images: %w", err)
	}
	if len(ids) == 0 {
		return nil, conversationID, errors.New("chatgpt_web: no image IDs in conversation")
	}
	data, err := c.downloadImage(ctx, conversationID, ids[0])
	if err != nil {
		return nil, conversationID, fmt.Errorf("chatgpt_web download: %w", err)
	}
	return data, conversationID, nil
}

// deleteConversation cleans up after image generation.
func (c *chatgptWebClient) deleteConversation(ctx context.Context, conversationID string) {
	if conversationID == "" {
		return
	}
	req, err := c.buildRequest(ctx, http.MethodDelete, "/backend-api/conversation/id/"+conversationID, nil)
	if err != nil {
		return
	}
	resp, err := c.do(req)
	if err == nil {
		resp.Body.Close()
	}
}

// --- Bootstrap ---

func (c *chatgptWebClient) bootstrap(ctx context.Context) error {
	chatgptWebBootstrapMu.Lock()
	defer chatgptWebBootstrapMu.Unlock()
	if chatgptWebBootstrapCompleted && time.Since(chatgptWebBootstrapAt) < chatgptWebBootstrapCacheTTL {
		c.build, c.version = chatgptWebBootstrapBuild, chatgptWebBootstrapVersion
		return nil
	}
	req, err := c.buildRequest(ctx, http.MethodGet, "/", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("Sec-Fetch-Site", "none")
	req.Header.Set("Sec-Fetch-User", "?1")
	req.Header.Set("Upgrade-Insecure-Requests", "1")
	// Bootstrap is an HTML page fetch, no Authorization header needed.
	req.Header.Del("Authorization")
	resp, err := c.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	parser := chatgptWebScriptSrcParser{}
	if err := parser.parse(resp.Body); err != nil {
		return err
	}
	if parser.DataBuild != "" {
		chatgptWebBootstrapVersion = parser.DataBuild
	}
	if parser.BuildNumber != "" {
		chatgptWebBootstrapBuild = parser.BuildNumber
	}
	if len(parser.ScriptSources) > 0 {
		chatgptWebBootstrapScripts = parser.ScriptSources
	}
	c.build, c.version = chatgptWebBootstrapBuild, chatgptWebBootstrapVersion
	chatgptWebBootstrapAt = time.Now()
	chatgptWebBootstrapCompleted = true
	return nil
}

// --- Sentinel / Chat Requirements ---

func (c *chatgptWebClient) chatRequirements(ctx context.Context) error {
	pow := chatgptWebPOW{}
	pToken := pow.buildPToken(chatgptWebUserAgent, chatgptWebBootstrapScripts, c.version)
	prepareBody, _ := json.Marshal(map[string]string{"p": pToken})
	resp, err := c.doRetry(ctx, http.MethodPost, "/backend-api/sentinel/chat-requirements/prepare", prepareBody)
	if err != nil {
		return err
	}
	var prepare map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&prepare); err != nil {
		resp.Body.Close()
		return err
	}
	resp.Body.Close()

	proof, turnstileToken := "", ""
	if value, ok := prepare["proofofwork"].(map[string]any); ok && value["required"] == true {
		proof, err = pow.buildProofToken(
			fmt.Sprint(value["seed"]),
			fmt.Sprint(value["difficulty"]),
			chatgptWebUserAgent, chatgptWebBootstrapScripts, c.version,
		)
		if err != nil {
			return err
		}
	}
	if value, ok := prepare["turnstile"].(map[string]any); ok && value["required"] == true {
		turnstileToken = (chatgptWebTurnstile{}).solve(fmt.Sprint(value["dx"]), pToken)
	}

	finalizeBody, _ := json.Marshal(map[string]any{
		"prepare_token":   prepare["prepare_token"],
		"proof_token":     proof,
		"turnstile_token": turnstileToken,
	})
	resp, err = c.doRetry(ctx, http.MethodPost, "/backend-api/sentinel/chat-requirements/finalize", finalizeBody)
	if err != nil {
		return err
	}
	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		resp.Body.Close()
		return err
	}
	resp.Body.Close()
	token, _ := result["token"].(string)
	if token == "" {
		return fmt.Errorf("chatgpt_web: missing chat-requirements token: %v", result)
	}
	c.sentinel, c.proof, c.turnstile = token, proof, turnstileToken
	return nil
}

// --- Conversation ---

// startImageConversation posts the user turn that asks for the picture. With
// attachments it sends the multimodal form the web composer uses for an edit:
// the uploaded images as asset pointers, the prompt after them, and the same
// files repeated under metadata.attachments.
func (c *chatgptWebClient) startImageConversation(ctx context.Context, prompt, model string, attachments []chatgptWebAttachment) (string, error) {
	messageID := uuid.NewString()
	content := map[string]any{"content_type": "text", "parts": []any{prompt}}
	messageMetadata := map[string]any{
		"automation_creation_attribution": map[string]any{"origin": "conversation", "flow_id": messageID},
		"system_hints":                    []string{"picture_v2"},
	}
	if len(attachments) > 0 {
		parts := make([]any, 0, len(attachments)+1)
		files := make([]any, 0, len(attachments))
		for _, attachment := range attachments {
			parts = append(parts, map[string]any{
				"content_type":  "image_asset_pointer",
				"asset_pointer": "file-service://" + attachment.FileID,
				"size_bytes":    attachment.Size,
				"width":         attachment.Width,
				"height":        attachment.Height,
			})
			files = append(files, map[string]any{
				"id": attachment.FileID, "size": attachment.Size, "name": attachment.FileName,
				"mime_type": attachment.MimeType, "width": attachment.Width, "height": attachment.Height,
			})
		}
		// The prompt follows the images, which is the order the composer sends.
		parts = append(parts, prompt)
		content = map[string]any{"content_type": "multimodal_text", "parts": parts}
		messageMetadata["attachments"] = files
	}
	messages := []map[string]any{{
		"id":     messageID,
		"author": map[string]any{"role": "user", "name": nil, "metadata": map[string]any{}},
		"create_time": float64(time.Now().UnixNano()) / 1e9,
		"content":     content,
		"metadata":    messageMetadata,
		"channel":   nil,
		"recipient": "all",
		"status":    "finished_successfully",
		"end_turn":  nil,
		"weight":    1,
	}}
	payload := map[string]any{
		"turn_attribution":    map[string]string{"turn_trigger": "composer"},
		"action":              "next",
		"messages":            messages,
		"model":               model,
		"parent_message_id":   "client-created-root",
		"timezone":            "Asia/Shanghai",
		"timezone_offset_min": -480,
		"is_do_not_remember":  false,
		"system_hints":        []string{"picture_v2"},
		"client_contextual_info": map[string]any{
			"app_name":                         "chatgpt.com",
			"app_surface":                      "codex_browser",
			"has_web_push_capabilities":        true,
			"web_push_notification_permission": "default",
		},
		"local_function_names": []string{"local.continue_in_work"},
		"supported_encodings":  []string{"v1"},
		"genui_state_snapshots": []any{},
		"client_prepare_state":  "success",
	}
	body, _ := json.Marshal(payload)
	req, err := c.buildRequest(ctx, http.MethodPost, "/backend-api/f/conversation", body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := c.do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	conversationID, err := c.readConversationSSE(resp.Body)
	return conversationID, err
}

// readConversationSSE parses the SSE stream and extracts the conversation_id.
// For image generation we don't require assistant text.
func (c *chatgptWebClient) readConversationSSE(reader io.Reader) (string, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), 32*1024*1024)
	conversationID := ""
	upstreamError := ""
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		value := strings.TrimPrefix(line, "data: ")
		if value == "[DONE]" {
			break
		}
		var event map[string]any
		if json.Unmarshal([]byte(value), &event) != nil {
			continue
		}
		if errVal := event["error"]; errVal != nil {
			upstreamError = fmt.Sprint(errVal)
		} else if errCode := event["error_code"]; errCode != nil {
			upstreamError = fmt.Sprint(errCode)
		}
		if id, ok := event["conversation_id"].(string); ok {
			conversationID = id
		}
		if nested, ok := event["v"].(map[string]any); ok {
			if id, ok := nested["conversation_id"].(string); ok {
				conversationID = id
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return conversationID, err
	}
	if conversationID == "" {
		return "", fmt.Errorf("chatgpt_web: SSE completed without conversation_id, upstream_error=%s", chatgptWebDefaultString(upstreamError, "none"))
	}
	return conversationID, nil
}

// --- Polling ---

func (c *chatgptWebClient) pollImages(ctx context.Context, conversationID string) ([]string, error) {
	time.Sleep(chatgptWebImagePollInitialWait)
	deadline := time.Now().Add(chatgptWebImagePollTimeout)
	for time.Now().Before(deadline) {
		detail, err := c.conversationDetail(ctx, conversationID)
		if err != nil {
			return nil, err
		}
		ids := chatgptWebGeneratedImageIDs(detail)
		if len(ids) > 0 {
			return ids, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(chatgptWebImagePollInterval):
		}
	}
	return nil, errors.New("chatgpt_web: image generation timed out")
}

func (c *chatgptWebClient) conversationDetail(ctx context.Context, conversationID string) (map[string]any, error) {
	resp, err := c.doRetry(ctx, http.MethodGet, "/backend-api/conversations/"+conversationID+"?num_turns=10&include_has_versions=true", nil)
	if err != nil {
		// Fallback to singular endpoint.
		resp, err = c.doRetry(ctx, http.MethodGet, "/backend-api/conversation/"+conversationID+"?include_model_switcher_metadata=false", nil)
	}
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var result map[string]any
	err = json.NewDecoder(resp.Body).Decode(&result)
	return result, err
}

// --- Download ---

func (c *chatgptWebClient) downloadImage(ctx context.Context, conversationID, fileID string) ([]byte, error) {
	path := "/backend-api/files/download/" + fileID + "?download_intent=false&inline=true"
	if conversationID != "" {
		path += "&conversation_id=" + conversationID
	}
	resp, err := c.doRetry(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	var metadata map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&metadata); err != nil {
		resp.Body.Close()
		return nil, err
	}
	resp.Body.Close()
	downloadURL, _ := metadata["download_url"].(string)
	if downloadURL == "" {
		return nil, errors.New("chatgpt_web: file download URL is missing")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", chatgptWebUserAgent)
	req.Header.Set("Referer", chatgptWebBaseURL+"/library")
	// If the download URL is on chatgpt.com, include the bearer token.
	if strings.HasPrefix(downloadURL, chatgptWebBaseURL) {
		req.Header.Set("Authorization", "Bearer "+c.accessToken)
	}
	resp, err = c.upstream.Do(req, c.proxyURL, c.accountID, c.concurrency)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("chatgpt_web: image download HTTP %d: %s", resp.StatusCode, string(body))
	}
	return io.ReadAll(resp.Body)
}

// --- HTTP helpers ---

func (c *chatgptWebClient) buildRequest(ctx context.Context, method, path string, body []byte) (*http.Request, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, chatgptWebBaseURL+path, reader)
	if err != nil {
		return nil, err
	}
	c.applyHeaders(req, path)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

func (c *chatgptWebClient) applyHeaders(req *http.Request, path string) {
	req.Header.Set("Authorization", "Bearer "+c.accessToken)
	req.Header.Set("User-Agent", chatgptWebUserAgent)
	req.Header.Set("Origin", chatgptWebBaseURL)
	req.Header.Set("Referer", chatgptWebBaseURL+"/")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8,en-US;q=0.7")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Pragma", "no-cache")
	req.Header.Set("Priority", "u=1, i")
	req.Header.Set("Sec-Ch-Ua", `"Not-A.Brand";v="99", "Google Chrome";v="157", "Chromium";v="157"`)
	req.Header.Set("Sec-Ch-Ua-Arch", `"x86"`)
	req.Header.Set("Sec-Ch-Ua-Bitness", `"64"`)
	req.Header.Set("Sec-Ch-Ua-Full-Version", `"157.0.8103.51"`)
	req.Header.Set("Sec-Ch-Ua-Full-Version-List", `"Not-A.Brand";v="99.0.0.0", "Google Chrome";v="157.0.8103.51", "Chromium";v="157.0.8103.51"`)
	req.Header.Set("Sec-Ch-Ua-Mobile", "?0")
	req.Header.Set("Sec-Ch-Ua-Model", `""`)
	req.Header.Set("Sec-Ch-Ua-Platform", `"Windows"`)
	req.Header.Set("Sec-Ch-Ua-Platform-Version", `"19.0.0"`)
	req.Header.Set("OAI-Device-Id", c.deviceID)
	req.Header.Set("OAI-DID", c.deviceID)
	req.Header.Set("OAI-Session-Id", c.sessionID)
	req.Header.Set("OAI-Language", "zh-CN")
	req.Header.Set("Originator", "Codex Browser")
	req.Header.Set("X-OpenAI-Web-Frontend", "codex_webview")
	req.Header.Set("X-OpenAI-Codex-Window-Type", "browser")
	req.Header.Set("X-OpenAI-Rate-Limit-Join-Workspace", "1")
	req.Header.Set("X-OpenAI-Rejoin-Pro-CTA", "1")
	if c.build != "" {
		req.Header.Set("OAI-Client-Build-Number", c.build)
	}
	if c.version != "" {
		req.Header.Set("OAI-Client-Version", c.version)
	}
	req.Header.Set("X-OAI-MCP-Form-Version", "2")
	req.Header.Set("Sec-Fetch-Dest", "empty")
	req.Header.Set("Sec-Fetch-Mode", "cors")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	targetPath := strings.Split(path, "?")[0]
	req.Header.Set("X-OpenAI-Target-Path", targetPath)
	req.Header.Set("X-OpenAI-Target-Route", targetPath)
	if c.sentinel != "" {
		req.Header.Set("OpenAI-Sentinel-Chat-Requirements-Token", c.sentinel)
	}
	if c.proof != "" {
		req.Header.Set("OpenAI-Sentinel-Proof-Token", c.proof)
	}
	if c.turnstile != "" {
		req.Header.Set("OpenAI-Sentinel-Turnstile-Token", c.turnstile)
	}
}

func (c *chatgptWebClient) do(req *http.Request) (*http.Response, error) {
	resp, err := c.upstream.Do(req, c.proxyURL, c.accountID, c.concurrency)
	if err != nil {
		return nil, err
	}
	// Both branches keep their original message so the message-fragment
	// classifiers are unaffected, but carry the body so callers can read
	// upstream's own code / clears_in instead of guessing.
	if resp.StatusCode == http.StatusUnauthorized {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, chatgptWebMaxErrorBodyBytes))
		resp.Body.Close()
		return nil, &chatgptWebUpstreamError{
			StatusCode: resp.StatusCode, Path: req.URL.Path, Body: body,
			message: "chatgpt_web: access token invalidated (401)",
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, chatgptWebMaxErrorBodyBytes))
		resp.Body.Close()
		return nil, &chatgptWebUpstreamError{
			StatusCode: resp.StatusCode, Path: req.URL.Path, Body: body,
		}
	}
	return resp, nil
}

// doRetry retries transient errors with exponential backoff within
// the retry budget. Only for idempotent requests (GET, sentinel).
func (c *chatgptWebClient) doRetry(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	deadline := time.Now().Add(chatgptWebRetryBudget)
	delay := chatgptWebRetryBaseDelay
	for {
		req, err := c.buildRequest(ctx, method, path, body)
		if err != nil {
			return nil, err
		}
		resp, err := c.do(req)
		if err == nil {
			return resp, nil
		}
		if !chatgptWebIsTransientError(err) || time.Now().After(deadline) {
			return nil, err
		}
		slog.Debug("chatgpt_web_retry", "path", path, "error", err, "delay", delay)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
		delay = delay * 2
		if delay > chatgptWebRetryMaxDelay {
			delay = chatgptWebRetryMaxDelay
		}
	}
}

func chatgptWebIsTransientError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, fragment := range []string{
		"eof", "connection reset", "connection refused",
		"broken pipe", "i/o timeout", "tls handshake",
		"stream error", "unexpected eof",
	} {
		if strings.Contains(msg, fragment) {
			return true
		}
	}
	// Retry 429 and 5xx.
	if strings.Contains(msg, "http 429") || strings.Contains(msg, "http 5") {
		return true
	}
	return false
}

// --- Image ID extraction from conversation detail ---

func chatgptWebGeneratedImageIDs(detail map[string]any) []string {
	messages := chatgptWebConversationMessages(detail)
	result := []string{}
	seen := map[string]bool{}
	for _, message := range messages {
		author, _ := message["author"].(map[string]any)
		metadata, _ := message["metadata"].(map[string]any)
		name, _ := author["name"].(string)
		if author["role"] != "tool" && metadata["image_gen_async"] != true && !strings.HasPrefix(name, "t2uay3k") && name != "image_gen" {
			continue
		}
		content, _ := message["content"].(map[string]any)
		parts, _ := content["parts"].([]any)
		for _, rawPart := range parts {
			part, _ := rawPart.(map[string]any)
			partMetadata, _ := part["metadata"].(map[string]any)
			if part["content_type"] != "image_asset_pointer" {
				continue
			}
			if partMetadata["generation"] == nil || partMetadata["generation"] == false {
				continue
			}
			pointer, _ := part["asset_pointer"].(string)
			fileID := strings.TrimPrefix(strings.TrimPrefix(pointer, "sediment://"), "file-service://")
			if fileID == "" || seen[fileID] {
				continue
			}
			seen[fileID] = true
			result = append(result, fileID)
		}
	}
	return result
}

func chatgptWebConversationMessages(detail map[string]any) []map[string]any {
	items, _ := detail["messages"].([]any)
	result := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if message, ok := item.(map[string]any); ok {
			result = append(result, message)
		}
	}
	if len(result) > 0 {
		return result
	}
	// Fall back to mapping (node tree).
	mapping, _ := detail["mapping"].(map[string]any)
	current, _ := detail["current_node"].(string)
	branch := make([]map[string]any, 0, len(mapping))
	seen := map[string]bool{}
	for nodeID := current; nodeID != "" && !seen[nodeID]; {
		seen[nodeID] = true
		node, _ := mapping[nodeID].(map[string]any)
		if node == nil {
			break
		}
		if message, ok := node["message"].(map[string]any); ok {
			branch = append(branch, message)
		}
		nodeID, _ = node["parent"].(string)
	}
	// Reverse to chronological order.
	for i, total := 0, len(branch); i < total/2; i++ {
		branch[i], branch[total-1-i] = branch[total-1-i], branch[i]
	}
	if len(branch) > 0 {
		return branch
	}
	for _, raw := range mapping {
		node, _ := raw.(map[string]any)
		if message, ok := node["message"].(map[string]any); ok {
			result = append(result, message)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		return chatgptWebMessageCreateTime(result[i]) < chatgptWebMessageCreateTime(result[j])
	})
	return result
}

func chatgptWebMessageCreateTime(message map[string]any) float64 {
	switch value := message["create_time"].(type) {
	case float64:
		return value
	case json.Number:
		parsed, _ := value.Float64()
		return parsed
	default:
		return 0
	}
}

func chatgptWebDefaultString(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// quotaInfo queries conversation/init for the image_gen remaining count.
func (c *chatgptWebClient) quotaInfo(ctx context.Context) (remaining int, resetAfter string, err error) {
	body, _ := json.Marshal(map[string]any{
		"gizmo_id":                nil,
		"requested_default_model": nil,
		"conversation_id":         nil,
		"conversation_origin":     nil,
		"system_hints":            nil,
		"timezone":                "Asia/Shanghai",
		"timezone_offset_min":     -480,
	})
	resp, err := c.doRetry(ctx, http.MethodPost, "/backend-api/conversation/init", body)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	var result struct {
		Limits []struct {
			Feature    string `json:"feature_name"`
			Remaining  int    `json:"remaining"`
			ResetAfter string `json:"reset_after"`
		} `json:"limits_progress"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return 0, "", err
	}
	for _, limit := range result.Limits {
		if limit.Feature == "image_gen" {
			return limit.Remaining, limit.ResetAfter, nil
		}
	}
	return 0, "", nil
}

// imageAsBase64 converts raw image bytes to a data URI suitable
// for the OpenAI images API response format.
func imageAsBase64(_ []byte, data []byte) string {
	return base64.StdEncoding.EncodeToString(data)
}
