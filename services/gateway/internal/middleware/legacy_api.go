package middleware

import (
	"strings"

	"github.com/gin-gonic/gin"
)

// legacyRewrittenPath returns the v1 path when a legacy /api/* URL should be rewritten.
func legacyRewrittenPath(path string) (string, bool) {
	if !strings.HasPrefix(path, "/api/") {
		return "", false
	}
	rest := strings.TrimLeft(strings.TrimPrefix(path, "/api/"), "/")
	for strings.Contains(rest, "//") {
		rest = strings.ReplaceAll(rest, "//", "/")
	}
	if rest == "v1" || strings.HasPrefix(rest, "v1/") {
		return "", false
	}
	return "/api/v1/" + rest, true
}

// LegacyAPIRewrite maps /api/* → /api/v1/* and re-dispatches on the same engine.
// Gin matches routes before middleware runs, so path mutation alone is insufficient.
func LegacyAPIRewrite(engine *gin.Engine) gin.HandlerFunc {
	return func(c *gin.Context) {
		if target, ok := legacyRewrittenPath(c.Request.URL.Path); ok {
			c.Request.URL.Path = target
			engine.HandleContext(c)
			c.Abort()
			return
		}
		c.Next()
	}
}