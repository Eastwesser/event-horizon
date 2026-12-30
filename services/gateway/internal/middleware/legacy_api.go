package middleware

import (
	"strings"

	"github.com/gin-gonic/gin"
)

// LegacyAPIRewrite maps /api/* → /api/v1/* and re-dispatches on the same engine.
// Gin matches routes before middleware runs, so path mutation alone is insufficient.
func LegacyAPIRewrite(engine *gin.Engine) gin.HandlerFunc {
	return func(c *gin.Context) {
		p := c.Request.URL.Path
		if strings.HasPrefix(p, "/api/") && !strings.HasPrefix(p, "/api/v1/") {
			c.Request.URL.Path = "/api/v1/" + strings.TrimPrefix(p, "/api/")
			engine.HandleContext(c)
			c.Abort()
			return
		}
		c.Next()
	}
}