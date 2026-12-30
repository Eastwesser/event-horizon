package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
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

func TestLegacyAPIRewrite_apiV1WithoutSlash(t *testing.T) {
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

func FuzzLegacyAPIRewritePath(f *testing.F) {
	f.Add("/api/healthz-legacy-test")
	f.Add("/api/v1/ping")
	f.Add("/not-api/foo")
	f.Add("/api/v1")
	f.Fuzz(func(t *testing.T, path string) {
		if path == "" || len(path) > 512 || strings.Contains(path, "\x00") {
			return
		}
		out, ok := legacyRewrittenPath(path)
		if ok {
			if !strings.HasPrefix(out, "/api/v1/") {
				t.Fatalf("bad rewrite path=%q out=%q", path, out)
			}
			if strings.Contains(out, "//") {
				t.Fatalf("double slash path=%q out=%q", path, out)
			}
		}
		if strings.HasPrefix(path, "/api/v1/") || path == "/api/v1" {
			if ok {
				t.Fatalf("v1 path must not rewrite: %q -> %q", path, out)
			}
		}
	})
}

func Test_legacyRewrittenPath(t *testing.T) {
	got, ok := legacyRewrittenPath("/api/foo")
	if !ok || got != "/api/v1/foo" {
		t.Fatalf("got %q ok=%v", got, ok)
	}
	_, ok = legacyRewrittenPath("/api/v1/bar")
	if ok {
		t.Fatal("expected no rewrite for /api/v1/bar")
	}
}