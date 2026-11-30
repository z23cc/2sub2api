package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// 图片后端策略必须随 auth 快照往返：热路径只看 apiKey.Group，快照漏字段时
// policy 恒为 nil，opt-in 的后端（chatgpt_web）永远进不了候选，表现为请求
// 始终落到 codex_direct 并以 403 plan_forbidden 结束。
func TestAPIKeyAuthSnapshotGroupImageBackendPolicyRoundtrip(t *testing.T) {
	groupID := int64(73)
	policy := map[string][]string{
		"order":    {ImageBackendChatGPTWeb, ImageBackendOpenAICodexDirect},
		"disabled": {ImageBackendExcelBPS},
	}
	apiKey := &APIKey{
		ID: 91, UserID: 44, GroupID: &groupID, Key: "sk-image-backend-policy-roundtrip", Status: StatusActive,
		User: &User{ID: 44, Status: StatusActive},
		Group: &Group{
			ID: groupID, Name: "image", Platform: PlatformOpenAI, Status: StatusActive,
			Hydrated: true, ImageBackendPolicy: policy,
		},
	}
	svc := &APIKeyService{}

	payload, err := json.Marshal(&APIKeyAuthCacheEntry{Snapshot: svc.snapshotFromAPIKey(context.Background(), apiKey)})
	require.NoError(t, err)
	var cached APIKeyAuthCacheEntry
	require.NoError(t, json.Unmarshal(payload, &cached))

	materialized, used, err := svc.applyAuthCacheEntry(apiKey.Key, &cached)
	require.NoError(t, err)
	require.True(t, used)
	require.Equal(t, policy, materialized.Group.ImageBackendPolicy)

	// 还原出来的策略必须真的能驱动路由：chatgpt_web 排在首位。
	gateway := &OpenAIGatewayService{}
	candidates := gateway.imageBackendCandidates(
		&Account{ID: 604, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
		&OpenAIImagesRequest{Model: "gpt-image-2"},
		parseImageBackendPolicy(materialized.Group.ImageBackendPolicy),
	)
	require.NotEmpty(t, candidates)
	require.Equal(t, ImageBackendChatGPTWeb, candidates[0].ID())

	// 升级前缓存的快照没有 image_backend_policy：版本号不同必须作废，
	// 否则存量 Redis 条目会继续把 policy 还原成 nil。
	cached.Snapshot.Version = 36
	_, used, err = svc.applyAuthCacheEntry(apiKey.Key, &cached)
	require.NoError(t, err)
	require.False(t, used)
}
