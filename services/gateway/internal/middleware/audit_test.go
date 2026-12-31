package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestAuditAdminWrites_RecordsMutatingAdmin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(AuditAdminWrites())
	r.POST("/api/v1/admin/shop/purchases/cancel", func(c *gin.Context) {
		c.Set(CtxUserID, "admin-1")
		c.Set(CtxRole, "admin")
		c.Status(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/shop/purchases/cancel", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	got := RecentAudit(10)
	if len(got) == 0 {
		t.Fatal("expected audit event")
	}
	if got[0].Path != "/api/v1/admin/shop/purchases/cancel" || got[0].Actor != "admin-1" {
		t.Fatalf("event %+v", got[0])
	}
}

func TestRedactPII(t *testing.T) {
	got := RedactPII("user kid@example.com failed")
	if got != "user [redacted-email] failed" {
		t.Fatalf("got %q", got)
	}
}
