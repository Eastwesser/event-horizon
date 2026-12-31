package middleware

import (
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const auditRingSize = 500

// AuditEvent is a PII-safe admin/author write record.
type AuditEvent struct {
	At     time.Time `json:"at"`
	Actor  string    `json:"actor"`
	Role   string    `json:"role"`
	Method string    `json:"method"`
	Path   string    `json:"path"`
	Status int       `json:"status"`
	PII    []string  `json:"pii_fields,omitempty"`
}

type auditRing struct {
	mu   sync.Mutex
	buf  []AuditEvent
	next int
	full bool
}

var globalAudit = &auditRing{buf: make([]AuditEvent, auditRingSize)}

var (
	emailLike = regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}`)
	piiKeys   = []string{"password", "old_password", "new_password", "token", "refresh_token", "email", "authorization"}
)

func (r *auditRing) add(ev AuditEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf[r.next] = ev
	r.next = (r.next + 1) % len(r.buf)
	if r.next == 0 {
		r.full = true
	}
}

// RecentAudit returns newest-first audit events (copy).
func RecentAudit(limit int) []AuditEvent {
	if limit <= 0 || limit > auditRingSize {
		limit = auditRingSize
	}
	globalAudit.mu.Lock()
	defer globalAudit.mu.Unlock()
	n := globalAudit.next
	if globalAudit.full {
		n = len(globalAudit.buf)
	}
	out := make([]AuditEvent, 0, n)
	for i := 0; i < n; i++ {
		idx := globalAudit.next - 1 - i
		if idx < 0 {
			idx += len(globalAudit.buf)
		}
		ev := globalAudit.buf[idx]
		if ev.At.IsZero() {
			continue
		}
		out = append(out, ev)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func auditPath(path string) bool {
	p := strings.ToLower(path)
	if strings.Contains(p, "/admin/") {
		return true
	}
	switch {
	case strings.Contains(p, "/auth/update-role"),
		strings.Contains(p, "/auth/change-password"),
		strings.Contains(p, "/authors/applications"),
		strings.Contains(p, "/inventory/items"):
		return true
	default:
		return false
	}
}

func detectPIIFields(c *gin.Context) []string {
	found := make([]string, 0, 4)
	q := c.Request.URL.RawQuery
	if emailLike.MatchString(q) {
		found = append(found, "query_email")
	}
	ct := c.ContentType()
	if strings.Contains(ct, "json") {
		// Body is restored by LimitJSONBody / Gin; we only inspect keys if already buffered.
		if raw, ok := c.Get(gin.BodyBytesKey); ok {
			if b, ok := raw.([]byte); ok {
				lower := strings.ToLower(string(b))
				for _, k := range piiKeys {
					if strings.Contains(lower, `"`+k+`"`) {
						found = append(found, k)
					}
				}
			}
		}
	}
	return found
}

// AuditAdminWrites records mutating admin/author calls without storing secrets or emails.
func AuditAdminWrites() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		method := c.Request.Method
		if method == httpMethodGet || method == "HEAD" || method == "OPTIONS" {
			return
		}
		path := c.Request.URL.Path
		if !auditPath(path) {
			return
		}
		ev := AuditEvent{
			At:     time.Now().UTC(),
			Actor:  UserID(c),
			Role:   Role(c),
			Method: method,
			Path:   path,
			Status: c.Writer.Status(),
			PII:    detectPIIFields(c),
		}
		globalAudit.add(ev)
		slog.Info("audit",
			"actor", ev.Actor,
			"role", ev.Role,
			"method", ev.Method,
			"path", ev.Path,
			"status", ev.Status,
			"pii_fields", ev.PII,
		)
	}
}

const httpMethodGet = "GET"

// RedactPII masks emails in free-form log strings.
func RedactPII(s string) string {
	return emailLike.ReplaceAllString(s, "[redacted-email]")
}
