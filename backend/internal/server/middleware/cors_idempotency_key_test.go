package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newCORSIdempotencyRouter(cfg config.CORSConfig, reached *int) *gin.Engine {
	router := gin.New()
	router.Use(CORS(cfg))
	router.POST("/api/v1/user/image-creator/tasks", func(c *gin.Context) {
		*reached++
		c.Status(http.StatusOK)
	})
	return router
}

func allowedRequestHeaders(header http.Header) []string {
	var names []string
	for _, name := range strings.Split(header.Get("Access-Control-Allow-Headers"), ",") {
		names = append(names, strings.ToLower(strings.TrimSpace(name)))
	}
	return names
}

func TestCORS_PreflightAllowsIdempotencyKeyForConfiguredOrigin(t *testing.T) {
	reached := 0
	router := newCORSIdempotencyRouter(config.CORSConfig{
		AllowedOrigins:   []string{"https://panel.example.com"},
		AllowCredentials: true,
	}, &reached)

	req := httptest.NewRequest(http.MethodOptions, "/api/v1/user/image-creator/tasks", nil)
	req.Header.Set("Origin", "https://panel.example.com")
	req.Header.Set("Access-Control-Request-Method", http.MethodPost)
	req.Header.Set("Access-Control-Request-Headers", "authorization,content-type,idempotency-key")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusNoContent, rec.Code)
	require.Equal(t, "https://panel.example.com", rec.Header().Get("Access-Control-Allow-Origin"))
	require.Contains(t, allowedRequestHeaders(rec.Header()), "idempotency-key")
	// Unchanged policy: same credentials and methods, no wildcard origin.
	require.Equal(t, "true", rec.Header().Get("Access-Control-Allow-Credentials"))
	require.Equal(t, "POST, OPTIONS, GET, PUT, DELETE, PATCH", rec.Header().Get("Access-Control-Allow-Methods"))
	require.NotContains(t, rec.Header().Get("Access-Control-Expose-Headers"), "X-Idempotency-Replayed")
	require.Zero(t, reached)
}

func TestCORS_PreflightWithIdempotencyKeyStillRejectsOtherOrigins(t *testing.T) {
	reached := 0
	router := newCORSIdempotencyRouter(config.CORSConfig{
		AllowedOrigins:   []string{"https://panel.example.com"},
		AllowCredentials: true,
	}, &reached)

	req := httptest.NewRequest(http.MethodOptions, "/api/v1/user/image-creator/tasks", nil)
	req.Header.Set("Origin", "https://evil.example.com")
	req.Header.Set("Access-Control-Request-Method", http.MethodPost)
	req.Header.Set("Access-Control-Request-Headers", "idempotency-key")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Empty(t, rec.Header().Get("Access-Control-Allow-Origin"))
	require.Empty(t, rec.Header().Get("Access-Control-Allow-Headers"))
	require.Empty(t, rec.Header().Get("Access-Control-Allow-Credentials"))
	require.Zero(t, reached)
}

func TestCORS_SameOriginSubmitWithIdempotencyKeyIsUnchanged(t *testing.T) {
	reached := 0
	router := newCORSIdempotencyRouter(config.CORSConfig{
		AllowedOrigins: []string{"https://panel.example.com"},
	}, &reached)

	// Same-origin requests carry no cross-origin grant and reach the handler.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/user/image-creator/tasks", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "img-0000-same-origin")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 1, reached)
	require.Empty(t, rec.Header().Get("Access-Control-Allow-Origin"))
	require.Empty(t, rec.Header().Get("Access-Control-Allow-Headers"))
}
