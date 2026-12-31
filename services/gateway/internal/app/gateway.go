package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/Eastwesser/event-horizon/platform/pkg/tracing"
	authPb "github.com/Eastwesser/event-horizon/services/auth/proto"
	billingPb "github.com/Eastwesser/event-horizon/services/billing/proto"
	"github.com/Eastwesser/event-horizon/services/gateway/internal/circuit"
	"github.com/Eastwesser/event-horizon/services/gateway/internal/client"
	"github.com/Eastwesser/event-horizon/services/gateway/internal/middleware"
)

const (
	RoleUser   = "user"
	RoleAuthor = "author"
	RoleAdmin  = "admin"
)

func parseBillingCurrency(raw string) (billingPb.CurrencyType, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "lamps":
		return billingPb.CurrencyType_LAMPS, true
	case "tickets":
		return billingPb.CurrencyType_TICKETS, true
	default:
		return billingPb.CurrencyType_CURRENCY_UNSPECIFIED, false
	}
}

func billingCurrencyName(c billingPb.CurrencyType) string {
	switch c {
	case billingPb.CurrencyType_LAMPS:
		return "lamps"
	case billingPb.CurrencyType_TICKETS:
		return "tickets"
	default:
		return ""
	}
}

func withUserRole(ctx context.Context, c *gin.Context) context.Context {
	return metadata.AppendToOutgoingContext(ctx,
		"x-user-role", middleware.Role(c),
		"x-user-id", middleware.UserID(c),
	)
}

// newServiceBreaker builds a circuit breaker + bulkhead.
// maxConcurrent caps in-flight calls to this downstream. Read-heavy services
// (shop/inventory/leaderboard/profile) get a higher cap; write-heavy
// (billing/payment/authors) stay lower so a slow write path cannot starve
// the read path.
func newServiceBreaker(name string, maxConcurrent int) *circuit.Breaker {
	if maxConcurrent <= 0 {
		maxConcurrent = 32
	}
	return circuit.New(circuit.Settings{
		Name:          name,
		MaxRequests:   3,
		Timeout:       10 * time.Second,
		MaxConcurrent: uint32(maxConcurrent),
		ReadyToTrip: func(counts circuit.Counts) bool {
			return counts.ConsecutiveFailures >= 5
		},
	})
}

// OLD REALIZATION:
// func newServiceBreaker(name string) *circuit.Breaker {
// 	return circuit.New(circuit.Settings{
// 		Name:          name,
// 		MaxRequests:   3,
// 		Timeout:       10 * time.Second,
// 		MaxConcurrent: 32, // bulkhead: cap in-flight calls per downstream
// 		ReadyToTrip: func(counts circuit.Counts) bool {
// 			return counts.ConsecutiveFailures >= 5
// 		},
// 	})
// }

// appendPartialJSON adds "_partial": true to a cached whoami JSON object.
func appendPartialJSON(cached []byte) []byte {
	var m map[string]any
	if err := json.Unmarshal(cached, &m); err != nil {
		return cached
	}
	m["_partial"] = true
	b, err := json.Marshal(m)
	if err != nil {
		return cached
	}
	return b
}

// throughBreaker runs fn under the circuit breaker + bulkhead.
// On open circuit or full bulkhead writes 503 and returns the sentinel error.
func throughBreaker(b *circuit.Breaker, c *gin.Context, fn func() (any, error)) (any, error) {
	out, err := b.Execute(fn)
	if err == circuit.ErrOpen {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "service temporarily unavailable", "circuit": b.Name()})
		return nil, err
	}
	if err == circuit.ErrBulkheadFull {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "service overloaded", "bulkhead": b.Name()})
		return nil, err
	}
	return out, err
}

// maskEmail hides local-part for author sales lists (a***@domain).
func maskEmail(email string) string {
	email = strings.TrimSpace(email)
	at := strings.IndexByte(email, '@')
	if at <= 0 {
		return "hidden"
	}
	local, domain := email[:at], email[at:]
	if len(local) == 1 {
		return local + "***" + domain
	}
	return string(local[0]) + "***" + domain
}

// listAdminUserIDs pages Auth.ListUsers and keeps role=admin. Best-effort for event enrichment.
func listAdminUserIDs(ctx context.Context, authClient *client.AuthClient, authCB *circuit.Breaker) []string {
	const page = int32(100)
	var out []string
	var offset int32
	for {
		respAny, err := authCB.Execute(func() (any, error) {
			return authClient.GetClient().ListUsers(ctx, &authPb.ListUsersRequest{
				Limit:  page,
				Offset: offset,
			})
		})
		if err != nil {
			// log.Printf("listAdminUserIDs: %v", err)
			slog.Warn("listAdminUserIDs", "err", err)
			break
		}
		resp := respAny.(*authPb.ListUsersResponse)
		users := resp.GetUsers()
		if len(users) == 0 {
			break
		}
		for _, u := range users {
			if strings.EqualFold(u.GetRole(), RoleAdmin) && u.GetUserId() != "" {
				out = append(out, u.GetUserId())
			}
		}
		offset += int32(len(users))
		if int64(offset) >= resp.GetTotal() || len(users) < int(page) {
			break
		}
		if offset > 5000 { // safety cap
			break
		}
	}
	return out
}

// writeGRPCError maps common gRPC codes to HTTP (see architecture/STATUS_CODES.md).
func writeGRPCError(c *gin.Context, err error) {
	st, ok := status.FromError(err)
	if !ok {
		// otel / transport wrappers may lose the typed status; Convert still recovers Code when possible.
		st = status.Convert(err)
	}
	if st.Code() == codes.Unknown {
		msg := err.Error()
		switch {
		case strings.Contains(msg, "InvalidArgument"):
			c.JSON(http.StatusBadRequest, gin.H{"error": msg, "grpc_code": "InvalidArgument"})
			return
		case strings.Contains(msg, "AlreadyExists"):
			c.JSON(http.StatusConflict, gin.H{"error": msg, "grpc_code": "AlreadyExists"})
			return
		case strings.Contains(msg, "NotFound"):
			c.JSON(http.StatusNotFound, gin.H{"error": msg, "grpc_code": "NotFound"})
			return
		case strings.Contains(msg, "Unauthenticated"):
			c.JSON(http.StatusUnauthorized, gin.H{"error": msg, "grpc_code": "Unauthenticated"})
			return
		case strings.Contains(msg, "PermissionDenied"):
			c.JSON(http.StatusForbidden, gin.H{"error": msg, "grpc_code": "PermissionDenied"})
			return
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": msg})
			return
		}
	}
	code := http.StatusInternalServerError
	switch st.Code() {
	case codes.InvalidArgument:
		code = http.StatusBadRequest
	case codes.Unauthenticated:
		code = http.StatusUnauthorized
	case codes.PermissionDenied:
		code = http.StatusForbidden
	case codes.NotFound:
		code = http.StatusNotFound
	case codes.AlreadyExists, codes.Aborted:
		code = http.StatusConflict
	case codes.FailedPrecondition:
		code = http.StatusConflict
	case codes.ResourceExhausted:
		code = http.StatusTooManyRequests
	case codes.Unavailable:
		code = http.StatusServiceUnavailable
	}
	body := gin.H{"error": st.Message(), "grpc_code": st.Code().String()}
	if st.Message() == "subscription_required" {
		body["code"] = "subscription_required"
	}
	c.JSON(code, body)
}

// handleRPCError maps gRPC errors to HTTP via writeGRPCError. Returns true if caller should return.
func handleRPCError(c *gin.Context, err error) bool {
	if err == nil {
		return false
	}
	writeGRPCError(c, err)
	return true
}

// writePaymentConfirmError maps ConfirmPayment RPC errors; duplicate webhook delivery → HTTP 200.
func writePaymentConfirmError(c *gin.Context, err error) {
	if st, ok := status.FromError(err); ok && st.Code() == codes.AlreadyExists {
		c.JSON(http.StatusOK, gin.H{"success": true, "message": st.Message()})
		return
	}
	writeGRPCError(c, err)
}

var upgrader = websocket.Upgrader{
	CheckOrigin: originAllowed,
}

// originAllowed accepts the page that loaded the app (same host), localhost, and WS_ALLOWED_ORIGINS.
// An empty Origin is a non-browser client; the handler still requires a bearer token or a one-time ticket.
func originAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) || strings.HasPrefix(u.Host, "localhost:") || u.Host == "localhost" || strings.HasPrefix(u.Host, "127.0.0.1:") || u.Host == "127.0.0.1" {
		return true
	}
	for _, allowed := range strings.Split(os.Getenv("WS_ALLOWED_ORIGINS"), ",") {
		if strings.TrimSpace(allowed) == origin {
			return true
		}
	}
	return false
}

// issueWSTicket stores a random 30-second Redis key.
// The browser puts that ticket in the socket URL and keeps the JWT in the Authorization header.
func issueWSTicket(ctx context.Context, rdb *redis.Client, userID string) (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	ticket := hex.EncodeToString(buf)
	if err := rdb.Set(ctx, "ws:ticket:"+ticket, userID, 30*time.Second).Err(); err != nil {
		return "", err
	}
	return ticket, nil
}

// consumeWSTicket deletes the key on the first read, so the same ticket cannot open a second socket.
func consumeWSTicket(ctx context.Context, rdb *redis.Client, ticket string) (string, error) {
	if len(ticket) < 16 || len(ticket) > 64 {
		return "", redis.Nil
	}
	return rdb.GetDel(ctx, "ws:ticket:"+ticket).Result()
}

const historyMaxListLimit = 10

func historyListLimit(raw string) int {
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 {
		return historyMaxListLimit
	}
	if limit > historyMaxListLimit {
		return historyMaxListLimit
	}
	return limit
}

func initTracer(ctx context.Context) (func(context.Context) error, error) {
	cfg := tracing.ConfigForEnv("gateway")
	slog.Info("initializing Jaeger tracer", "endpoint", cfg.Endpoint, "sample_ratio", cfg.SampleRatio)
	return tracing.Init(ctx, cfg)
}

func runGateway() {
	g := bootstrapGateway()
	defer g.close()
	r := g.newEngine()
	g.registerRoutes(r)
	g.serve(r)
}
