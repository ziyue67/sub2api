//go:build unit

package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCodexAmbientHTTPForwarding(t *testing.T) {
	for _, stream := range []bool{false, true} {
		upstream := &codexPageContextUpstream{}
		h := newOpenAIResponsesFailoverTestHandler(t, upstream, service.Account{
			ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
			Status: service.StatusActive, Schedulable: true,
			Credentials: map[string]any{"api_key": "synthetic"},
		})
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		body, err := json.Marshal(map[string]any{
			"model": "gpt-5.5", "stream": stream,
			"input": []any{
				pageContextItem("browser_tabs", testAmbientTabs),
				map[string]any{"role": "user", "content": "continue"},
			},
		})
		require.NoError(t, err)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(string(body)))
		c.Request.Header.Set("Content-Type", "application/json")
		groupID := int64(3132)
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
			ID: 99, GroupID: &groupID, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI},
			User: &service.User{ID: 100},
		})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 100})
		h.Responses(c)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, 1, upstream.sends)
		require.Equal(t, "message", gjson.GetBytes(upstream.body, "input.0.type").String())
		require.Equal(t, "user", gjson.GetBytes(upstream.body, "input.0.role").String())
		require.Equal(t, "<external_browser_tabs>"+testAmbientTabs+"</external_browser_tabs>", gjson.GetBytes(upstream.body, "input.0.content.0.text").String())
		require.Equal(t, "continue", gjson.GetBytes(upstream.body, "input.1.content").String())
		require.Contains(t, w.Body.String(), "resp_page_context")
	}
}
