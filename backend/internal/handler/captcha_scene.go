package handler

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
	"net/http"
)

func (h *Handlers) RequireScene(name string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if h == nil || h.Auth == nil || h.Auth.authService == nil {
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		if err := h.Auth.authService.VerifyScene(c.Request.Context(), name, c.GetHeader("X-Captcha-Proof"), ip.GetClientIP(c), nil); err != nil {
			c.Abort()
			response.ErrorFrom(c, err)
			return
		}
		c.Next()
	}
}
