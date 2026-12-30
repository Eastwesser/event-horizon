package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestLegacyAPIRewrite_dispatchesV1Route(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(LegacyAPIRewrite(r))
	r.GET("/api/v1/healthz-legacy-test", func(c *gin.Context) {
		c.String(http.StatusOK, "v1")
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/healthz-legacy-test", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%q", w.Code, w.Body.String())
	}
	if got := w.Body.String(); got != "v1" {
		t.Fatalf("body=%q", got)
	}
}

func TestLegacyAPIRewrite_leavesV1Untouched(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(LegacyAPIRewrite(r))
	r.GET("/api/v1/ping", func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK || w.Body.String() != "ok" {
		t.Fatalf("status=%d body=%q", w.Code, w.Body.String())
	}
}