package service

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cespare/xxhash/v2"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Header-derived sessions must reach the same managed-connection affinity
// lookup as body-derived sessions. Merely returning the hash is not enough:
// prepareAuthConnection reads it from the Gin context.
func TestOpenAIGatewayService_SessionHashRecordsAuthConnectionAffinity(t *testing.T) {
	for _, header := range []string{
		"session-id", "session_id", "conversation_id", "x-session-affinity",
		"x-session-id", "x-opencode-session", "x-conversation-id",
	} {
		t.Run(header, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			c.Request.Header.Set(header, "saved-session")
			svc := &OpenAIGatewayService{}
			got := svc.GenerateSessionHash(c, []byte(`{"prompt_cache_key":"lower-priority"}`))
			require.Equal(t, fmt.Sprintf("%016x", xxhash.Sum64String("saved-session")), got)
			require.Equal(t, got, c.GetString("openai_auth_connection_session_hash"))
			require.NotEmpty(t, openAILegacySessionHashFromContext(c.Request.Context()))
		})
	}

	t.Run("grok header keeps model scoped hash", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Set("api_key", &APIKey{ID: 901, Group: &Group{Platform: PlatformGrok}})
		c.Request.Header.Set(grokConversationIDHeader, "saved-session")
		svc := &OpenAIGatewayService{}
		got := svc.GenerateSessionHash(c, []byte(`{"model":"grok-4"}`))
		require.Equal(t, fmt.Sprintf("%016x", xxhash.Sum64String("grok-affinity:v1:grok-4:saved-session")), got)
		require.Equal(t, got, c.GetString("openai_auth_connection_session_hash"))
	})

	for name, body := range map[string]string{
		"body explicit": `{"prompt_cache_key":"body-session"}`,
		"body content":  `{"input":[{"role":"user","content":"saved conversation"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			svc := &OpenAIGatewayService{}
			got := svc.GenerateSessionHash(c, []byte(body))
			require.NotEmpty(t, got)
			require.Equal(t, got, c.GetString("openai_auth_connection_session_hash"))
		})
	}

	t.Run("no signal does not create affinity", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		svc := &OpenAIGatewayService{}
		require.Empty(t, svc.GenerateSessionHash(c, []byte(`{}`)))
		_, exists := c.Get("openai_auth_connection_session_hash")
		require.False(t, exists)
		require.Empty(t, svc.GenerateSessionHash(nil, nil))
	})
}
