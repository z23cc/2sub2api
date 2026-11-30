package admin

import (
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Until this landed the policy had no HTTP surface at all: the repository
// could store it, but nothing could set it, so operators edited the table
// directly — which does not invalidate the auth cache and therefore never
// took effect. Keep both verbs wired.
func TestGroupHandlerPassesImageBackendPolicyToService(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := newStubAdminService()
	h := NewGroupHandlerWithConfig(svc, nil, nil, &config.Config{})
	r := gin.New()
	r.POST("/groups", h.Create)
	r.PUT("/groups/:id", h.Update)

	res := serveGroupRequest(r, http.MethodPost, "/groups",
		`{"name":"img","platform":"openai","rate_multiplier":1,`+
			`"image_backend_policy":{"order":["chatgpt_web"],"disabled":["openai_codex_direct"]}}`)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	require.Len(t, svc.createdGroups, 1)
	require.Equal(t,
		map[string][]string{"order": {"chatgpt_web"}, "disabled": {"openai_codex_direct"}},
		svc.createdGroups[0].ImageBackendPolicy)

	res = serveGroupRequest(r, http.MethodPut, "/groups/3",
		`{"image_backend_policy":{"order":["openai_codex_direct","chatgpt_web"]}}`)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	require.Equal(t,
		map[string][]string{"order": {"openai_codex_direct", "chatgpt_web"}},
		svc.updatedGroups[0].ImageBackendPolicy)

	// An omitted field must leave the stored policy alone, so unrelated
	// group edits cannot silently reset image routing.
	res = serveGroupRequest(r, http.MethodPut, "/groups/3", `{"name":"renamed"}`)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	require.Nil(t, svc.updatedGroups[1].ImageBackendPolicy)
}
