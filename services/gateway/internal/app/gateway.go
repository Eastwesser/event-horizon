package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"log/slog"
	"net/http"
	_ "net/http/pprof"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	analyticsPb "github.com/Eastwesser/event-horizon/services/analytics/proto"
	authPb "github.com/Eastwesser/event-horizon/services/auth/proto"
	authorsPb "github.com/Eastwesser/event-horizon/services/authors/proto"
	billingPb "github.com/Eastwesser/event-horizon/services/billing/proto"
	gamePb "github.com/Eastwesser/event-horizon/services/game/proto"
	"github.com/Eastwesser/event-horizon/services/gateway/api"
	"github.com/Eastwesser/event-horizon/services/gateway/internal/cache"
	"github.com/Eastwesser/event-horizon/platform/pkg/tracing"
	"github.com/Eastwesser/event-horizon/services/gateway/internal/circuit"
	gwfeedback "github.com/Eastwesser/event-horizon/services/gateway/internal/feedback"
	wshub "github.com/Eastwesser/event-horizon/services/gateway/internal/websocket"
	"github.com/Eastwesser/event-horizon/services/gateway/internal/client"
	"github.com/Eastwesser/event-horizon/services/gateway/internal/config"
	"github.com/Eastwesser/event-horizon/services/gateway/internal/dto"
	"github.com/Eastwesser/event-horizon/services/gateway/internal/middleware"
	"github.com/Eastwesser/event-horizon/services/gateway/internal/ratelimit"
	gwhook "github.com/Eastwesser/event-horizon/services/gateway/internal/webhook"
	historyPb "github.com/Eastwesser/event-horizon/services/history/proto"
	inventoryPb "github.com/Eastwesser/event-horizon/services/inventory/proto"
	leaderboardPb "github.com/Eastwesser/event-horizon/services/leaderboard/proto"
	notificationPb "github.com/Eastwesser/event-horizon/services/notification/proto"
	paymentPb "github.com/Eastwesser/event-horizon/services/payment/proto"
	profilePb "github.com/Eastwesser/event-horizon/services/profile/proto"
	shopPb "github.com/Eastwesser/event-horizon/services/shop/proto"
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
	cfg := config.Load()
	ctx := context.Background()

	// Инициализация Jaeger
	shutdown, err := initTracer(ctx)
	if err != nil {
		// log.Printf("⚠️ Failed to initialize Jaeger tracer: %v", err)
		slog.Warn("failed to initialize Jaeger tracer", "err", err)
	} else {
		defer shutdown(ctx)
		// log.Println("✅ Jaeger tracer initialized for Gateway")
		slog.Info("Jaeger tracer ready", "service", "gateway")
	}

	// log.Printf("🚀 Starting Gateway with config:")
	// log.Printf("   Port: %s", cfg.Port)
	// log.Printf("   Metrics: %s", cfg.MetricsPort)
	// log.Printf("   NATS: %s", cfg.NATSUrl)
	// log.Printf("   Redis: %s", cfg.RedisAddr)
	// log.Printf("   Auth: %s", cfg.AuthAddr)
	// log.Printf("   Game: %s", cfg.GameAddr)
	// log.Printf("   Billing: %s", cfg.BillingAddr)
	// log.Printf("   Leaderboard: %s", cfg.LeaderboardAddr)
	slog.Info("starting gateway",
	"port", cfg.Port,
	"metrics_port", cfg.MetricsPort,
	"nats", cfg.NATSUrl,
	"redis", cfg.RedisAddr,
	"auth", cfg.AuthAddr,
	"game", cfg.GameAddr,
	"billing", cfg.BillingAddr,
	"leaderboard", cfg.LeaderboardAddr,
	)

	hub := wshub.NewHub()
	go hub.Run()

	go func() {
		http.Handle("/metrics", promhttp.Handler())
		// log.Printf("📊 Metrics endpoint: http://0.0.0.0:%s/metrics", cfg.MetricsPort)
		slog.Info("metrics listening", "addr", "0.0.0.0:"+cfg.MetricsPort)
		if err := http.ListenAndServe(":"+cfg.MetricsPort, nil); err != nil {
			//log.Printf("API Gateway metrics server error: %v", err)
			slog.Error("metrics server failed", "err", err)
		}
	}()

	authClient, err := client.NewAuthClient(cfg.AuthAddr)
	if err != nil {
		log.Fatalf("Failed to connect to auth: %v", err)
	}
	defer authClient.Close()
	authCB := newServiceBreaker("auth", 128)

	gameConn, err := client.Dial(cfg.GameAddr)
	if err != nil {
		log.Fatalf("Failed to connect to game: %v", err)
	}
	defer gameConn.Close()
	gameClient := gamePb.NewGameServiceClient(gameConn)
	gameCB := newServiceBreaker("game", 128)

	profileConn, err := client.Dial(cfg.ProfileAddr)
	if err != nil {
		log.Fatalf("Failed to connect to profile: %v", err)
	}
	defer profileConn.Close()
	profileClient := profilePb.NewProfileServiceClient(profileConn)
	profileCB := newServiceBreaker("profile", 128)

	leaderboardConn, err := client.Dial(cfg.LeaderboardAddr)
	if err != nil {
		log.Fatalf("Failed to connect to leaderboard: %v", err)
	}
	defer leaderboardConn.Close()
	leaderboardClient := leaderboardPb.NewLeaderboardServiceClient(leaderboardConn)
	leaderboardCB := newServiceBreaker("leaderboard", 128)

	// NATS SECTION
	var js nats.JetStreamContext
	nc, err := nats.Connect(cfg.NATSUrl)
	if err != nil {
		// log.Printf("⚠️ Failed to connect to NATS: %v (WebSocket будет недоступен)", err)
		slog.Warn("NATS connect failed; WebSocket fan-out disabled", "err", err)
	} else {
		defer nc.Drain()
		js, err = nc.JetStream()
		if err != nil {
			// log.Printf("⚠️ Failed to create JetStream context: %v", err)
			slog.Warn("JetStream context failed", "err", err)
		} else {
			_, err = js.AddStream(&nats.StreamConfig{
				Name:     "EVENTS",
				Subjects: []string{"event.>", "score.updated"},
				Storage:  nats.FileStorage,
			})
			if err != nil {
				// log.Printf("Stream might already exist: %v", err)
				slog.Warn("EVENTS stream add (may already exist)", "err", err)
			}

			_, err = js.Subscribe("score.updated", func(msg *nats.Msg) {
				hub.Broadcast(msg.Data)
				// log.Printf("📡 Broadcasted score update to WebSocket clients")
				slog.Debug("broadcast score update to websocket clients")
			}, nats.Durable("gateway-websocket"))
			if err != nil {
				// log.Printf("Failed to subscribe to score.updated: %v", err)
				slog.Warn("subscribe score.updated failed", "err", err)
			}
		}
	}

	// GIN ROUTER SECTION
	// gin.Default logs the raw URL, which would keep a socket ticket in the access log.
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(func(c *gin.Context) {
		start := time.Now()
		path := c.Request.URL.Path
		c.Next()
		// log.Printf("%s %s %d %s", c.Request.Method, path, c.Writer.Status(), time.Since(start).Round(time.Millisecond))
		slog.Info("http",
			"method", c.Request.Method,
			"path", path,
			"status", c.Writer.Status(),
			"latency", time.Since(start).Round(time.Millisecond).String(),
		)
	})
	r.Use(middleware.SecurityHeaders())
	r.Use(middleware.RejectUnsafeRequest())
	r.Use(middleware.LimitJSONBody())

	// // Canonical HTTP prefix is /api/v1/*. Legacy /api/* is rewritten and re-dispatched
	// // (Gin matches routes before middleware, so mutating Path alone is not enough).
	// r.Use(func(c *gin.Context) {
	// 	p := c.Request.URL.Path
	// 	if strings.HasPrefix(p, "/api/") && !strings.HasPrefix(p, "/api/v1/") {
	// 		c.Request.URL.Path = "/api/v1/" + strings.TrimPrefix(p, "/api/")
	// 		r.HandleContext(c)
	// 		c.Abort()
	// 		return
	// 	}
	// 	c.Next()
	// })
	r.Use(middleware.LegacyAPIRewrite(r))

	r.Use(otelgin.Middleware("gateway"))

	gatewayRequestsTotal := promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "gateway_requests_total",
			Help: "Total number of HTTP requests to Gateway",
		},
		[]string{"method", "path", "status"},
	)

	gatewayRequestDuration := promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "gateway_request_duration_seconds",
			Help:    "Duration of HTTP requests in seconds",
			Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
		},
		[]string{"method", "path"},
	)

	r.Use(func(c *gin.Context) {
		start := time.Now()
		c.Next()
		duration := time.Since(start).Seconds()

		status := strconv.Itoa(c.Writer.Status())
		path := c.Request.URL.Path
		method := c.Request.Method

		gatewayRequestsTotal.WithLabelValues(method, path, status).Inc()
		gatewayRequestDuration.WithLabelValues(method, path).Observe(duration)
	})

	rdb := redis.NewClient(&redis.Options{
		Addr: cfg.RedisAddr,
	})

	if err := rdb.Ping(context.Background()).Err(); err != nil {
		// log.Printf("⚠️ Redis connection failed: %v", err)
		slog.Warn("redis connect failed", "err", err)
	} else {
		// log.Println("✅ Redis connected for rate limiter")
		slog.Info("redis connected for rate limiter")
		limiter := ratelimit.NewRateLimiter(rdb)
		r.Use(middleware.RateLimitMiddleware(limiter))
	}

	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok", "service": "gateway"})
	})

	r.GET("/ready", func(c *gin.Context) {
		readyCtx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		if err := rdb.Ping(readyCtx).Err(); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "degraded", "reason": "redis unreachable"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ready", "service": "gateway"})
	})

	registerUploadRoutes(r, cfg, authClient)

	// OpenAPI stays off the public internet unless DOCS_PASSWORD is set.
	docsGate := middleware.DocsGate(cfg.DocsUser, cfg.DocsPassword)
	r.GET("/openapi.yaml", docsGate, func(c *gin.Context) {
		c.Data(http.StatusOK, "application/yaml; charset=utf-8", api.OpenAPIYAML)
	})
	r.GET("/docs/swagger-ui.css", docsGate, func(c *gin.Context) {
		c.Data(http.StatusOK, "text/css; charset=utf-8", api.SwaggerCSS)
	})
	r.GET("/docs/swagger-ui-bundle.js", docsGate, func(c *gin.Context) {
		c.Data(http.StatusOK, "text/javascript; charset=utf-8", api.SwaggerJS)
	})
	r.GET("/docs/swagger-init.js", docsGate, func(c *gin.Context) {
		c.Data(http.StatusOK, "text/javascript; charset=utf-8", api.SwaggerInit)
	})
	r.GET("/docs", docsGate, func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(api.DocsHTML))
	})

	r.POST("/api/v1/ws-ticket", middleware.RequireAuth(authClient), func(c *gin.Context) {
		userID := middleware.UserID(c)
		if userID == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "missing user"})
			return
		}
		ticket, err := issueWSTicket(c.Request.Context(), rdb, userID)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "ticket store unavailable"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"ticket": ticket, "expires_in": 30})
	})

	r.GET("/ws/leaderboard", func(c *gin.Context) {
		if !originAllowed(c.Request) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "origin not allowed"})
			return
		}
		if strings.TrimSpace(c.Query("token")) != "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "use a one-time ticket from POST /api/v1/ws-ticket"})
			return
		}
		if ticket := strings.TrimSpace(c.Query("ticket")); ticket != "" {
			if _, err := consumeWSTicket(c.Request.Context(), rdb, ticket); err != nil {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired ticket"})
				return
			}
		} else {
			token, _ := middleware.ExtractBearerToken(c.GetHeader("Authorization"))
			if token == "" {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "missing ticket"})
				return
			}
			resp, err := authClient.GetClient().ValidateToken(c.Request.Context(), &authPb.ValidateTokenRequest{Token: token})
			if err != nil {
				if st, ok := status.FromError(err); ok && st.Code() == codes.Unavailable {
					c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "session store unavailable"})
					return
				}
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid token"})
				return
			}
			if resp == nil || !resp.Valid {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired token"})
				return
			}
		}
		conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			// log.Printf("WebSocket upgrade failed: %v", err)
			slog.Warn("websocket upgrade failed", "err", err)
			return
		}
		hub.Serve(conn)
	})

	r.POST("/api/v1/auth/register", func(c *gin.Context) {
		var req authPb.RegisterRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		// Public registration is always role=user. Reject self-serve author/admin.
		if role := strings.TrimSpace(req.Role); role != "" && role != "user" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "public registration only allows role=user"})
			return
		}
		req.Role = ""
		out, err := throughBreaker(authCB, c, func() (any, error) {
			return authClient.GetClient().Register(c.Request.Context(), &req)
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*authPb.RegisterResponse)
		eventData := map[string]interface{}{
			"event":   "user.registered",
			"user_id": resp.UserId,
			"email":   resp.Email,
		}
		eventJSON, _ := json.Marshal(eventData)
		if js != nil {
			// Profile listens on event.user.registered; history also on user.registered.
			js.Publish("event.user.registered", eventJSON)
			js.Publish("user.registered", eventJSON)
			// log.Printf("📡 Published event: user.registered for %s", resp.Email)
			slog.Info("published user.registered", "email", resp.Email)
		} else {
			//log.Printf("⚠️ NATS not available, event not published")
			slog.Warn("NATS unavailable; user.registered not published")
		}
		c.JSON(http.StatusOK, resp)
	})

	r.POST("/api/v1/auth/login", func(c *gin.Context) {
		var req authPb.LoginRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		out, err := throughBreaker(authCB, c, func() (any, error) {
			return authClient.GetClient().Login(c.Request.Context(), &req)
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*authPb.LoginResponse)

		c.JSON(http.StatusOK, gin.H{
			"access_token":  resp.AccessToken,
			"refresh_token": resp.RefreshToken,
			"token_type":    resp.TokenType,
			"expires_in":    resp.ExpiresIn,
			"user_id":       resp.UserId,
			"email":         resp.Email,
			"role":          resp.Role,
		})
	})

	r.POST("/api/v1/auth/refresh", func(c *gin.Context) {
		var req struct {
			RefreshToken string `json:"refresh_token"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.RefreshToken == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "refresh_token required"})
			return
		}
		out, err := throughBreaker(authCB, c, func() (any, error) {
			return authClient.GetClient().RefreshToken(c.Request.Context(), &authPb.RefreshTokenRequest{
				RefreshToken: req.RefreshToken,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*authPb.RefreshTokenResponse)
		c.JSON(http.StatusOK, gin.H{
			"access_token":  resp.AccessToken,
			"refresh_token": resp.RefreshToken,
			"token_type":    resp.TokenType,
			"expires_in":    resp.ExpiresIn,
			"user_id":       resp.UserId,
			"role":          resp.Role,
		})
	})

	scoreCache := cache.NewScoreCache(2 * time.Second)
	authReadCache := cache.NewResponseCache(5 * time.Second)

	cacheWhoami := func(token string, payload gin.H) {
		if b, err := json.Marshal(payload); err == nil {
			authReadCache.Set("whoami:"+token, b)
		}
	}

	r.GET("/api/v1/auth/whoami", middleware.RequireAuth(authClient), func(c *gin.Context) {
		token, _ := middleware.ExtractBearerToken(c.GetHeader("Authorization"))
		if cached, ok := authReadCache.Get("whoami:" + token); ok {
			c.Data(http.StatusOK, "application/json", cached)
			return
		}
		out, err := throughBreaker(authCB, c, func() (any, error) {
			return authClient.GetClient().Whoami(c.Request.Context(), &authPb.WhoamiRequest{AccessToken: token})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*authPb.WhoamiResponse)
		payload := gin.H{
			"user_id":  resp.UserId,
			"email":    resp.Email,
			"role":     resp.Role,
			"nickname": resp.Nickname,
		}
		cacheWhoami(token, payload)
		c.JSON(http.StatusOK, payload)
	})

	r.POST("/api/v1/auth/logout", middleware.RequireAuth(authClient), func(c *gin.Context) {
		token, _ := middleware.ExtractBearerToken(c.GetHeader("Authorization"))
		_, err := throughBreaker(authCB, c, func() (any, error) {
			return authClient.GetClient().Logout(c.Request.Context(), &authPb.LogoutRequest{Token: token})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "logged out"})
	})

	r.POST("/api/v1/feedback", middleware.RequireAuth(authClient), func(c *gin.Context) {
		var req struct {
			Message      string `json:"message"`
			Category     string `json:"category"`
			ContactEmail string `json:"contact_email"`
			Rating       int    `json:"rating"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		msg := strings.TrimSpace(req.Message)
		if msg == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "message is required"})
			return
		}
		if len(msg) > 2000 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "message too long (max 2000)"})
			return
		}
		cat := strings.TrimSpace(req.Category)
		if len(cat) > 64 {
			cat = cat[:64]
		}
		rating := req.Rating
		if rating < 0 {
			rating = 0
		}
		if rating > 5 {
			rating = 5
		}
		userID, _ := c.Get(middleware.CtxUserID)
		email, _ := c.Get(middleware.CtxEmail)
		uid, _ := userID.(string)
		mail, _ := email.(string)
		contact := strings.TrimSpace(req.ContactEmail)
		if len(contact) > 254 {
			contact = contact[:254]
		}
		slog.Info("user feedback",
			"user_id", userID,
			"email", email,
			"contact_email", contact,
			"category", cat,
			"rating", rating,
			"message", msg,
		)
		gwfeedback.NotifyWebhook(cfg.FeedbackWebhookURL, gwfeedback.FormatWebhookText(uid, mail, cat, rating, msg))
		c.JSON(http.StatusAccepted, gin.H{"status": "received"})
	})

	// Admin-only: change a user's role (user/author/admin).
	r.POST("/api/v1/auth/update-role", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAdmin), func(c *gin.Context) {
		var req struct {
			UserID string `json:"user_id"`
			Role   string `json:"role"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		out, err := throughBreaker(authCB, c, func() (any, error) {
			return authClient.GetClient().UpdateRole(c.Request.Context(), &authPb.UpdateRoleRequest{
				UserId: req.UserID,
				Role:   req.Role,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*authPb.UpdateRoleResponse)

		c.JSON(http.StatusOK, gin.H{"success": resp.Success, "message": resp.Message})
	})

	r.GET("/api/v1/auth/user", middleware.RequireAuth(authClient), func(c *gin.Context) {
		userID := middleware.UserID(c)
		if cached, ok := authReadCache.Get("user:" + userID); ok {
			c.Data(http.StatusOK, "application/json", cached)
			return
		}
		out, err := throughBreaker(authCB, c, func() (any, error) {
			return authClient.GetClient().GetUser(c.Request.Context(), &authPb.GetUserRequest{
				UserId: userID,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*authPb.GetUserResponse)
		payload := gin.H{
			"user_id":     resp.UserId,
			"email":       resp.Email,
			"nickname":    resp.Nickname,
			"best_scores": resp.BestScores,
			"total_score": resp.TotalScore,
			"role":        resp.Role,
		}
		if b, err := json.Marshal(payload); err == nil {
			authReadCache.Set("user:"+userID, b)
		}
		c.JSON(http.StatusOK, payload)
	})

	r.GET("/api/v1/profile", middleware.RequireAuth(authClient), func(c *gin.Context) {
		userID := middleware.UserID(c)
		token, _ := middleware.ExtractBearerToken(c.GetHeader("Authorization"))

		if cached, ok := authReadCache.Get("profile:" + userID); ok {
			c.Data(http.StatusOK, "application/json", cached)
			return
		}

		out, err := throughBreaker(profileCB, c, func() (any, error) {
			return profileClient.GetProfile(c.Request.Context(), &profilePb.GetProfileRequest{
				UserId: userID,
			})
		})
		if err == circuit.ErrOpen {
			if cached, ok := authReadCache.Get("whoami:" + token); ok {
				c.Data(http.StatusOK, "application/json", appendPartialJSON(cached))
				return
			}
			return
		}
		if handleRPCError(c, err) {
			if st, ok := status.FromError(err); ok && st.Code() == codes.Unavailable {
				if cached, ok := authReadCache.Get("whoami:" + token); ok {
					c.Data(http.StatusOK, "application/json", appendPartialJSON(cached))
					return
				}
			}
			return
		}
		resp := out.(*profilePb.GetProfileResponse)

		b, err := json.Marshal(resp)
		if err == nil {
			authReadCache.Set("profile:"+userID, b)
		}
		c.JSON(http.StatusOK, resp)
	})

	billingConn, err := client.Dial(cfg.BillingAddr)
	if err != nil {
		log.Fatalf("Failed to connect to billing: %v", err)
	}
	defer billingConn.Close()
	billingClient := billingPb.NewBillingServiceClient(billingConn)
	billingCB := newServiceBreaker("billing", 64)

	r.GET("/api/v1/billing/balance/all", middleware.RequireAuth(authClient), func(c *gin.Context) {
		out, err := throughBreaker(billingCB, c, func() (any, error) {
			return billingClient.GetAllBalances(c.Request.Context(), &billingPb.GetAllBalancesRequest{
				UserId: middleware.UserID(c),
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*billingPb.GetAllBalancesResponse)

		var lamps, tickets int32
		for _, b := range resp.Balances {
			if b.Currency == billingPb.CurrencyType_LAMPS {
				lamps = b.Balance
			} else if b.Currency == billingPb.CurrencyType_TICKETS {
				tickets = b.Balance
			}
		}

		c.JSON(http.StatusOK, gin.H{
			"lamps":   lamps,
			"tickets": tickets,
		})
	})

	r.GET("/api/v1/billing/balance", middleware.RequireAuth(authClient), func(c *gin.Context) {
		currency, ok := parseBillingCurrency(c.Query("currency"))
		if !ok {
			c.JSON(http.StatusBadRequest, gin.H{"error": "currency must be lamps or tickets"})
			return
		}
		out, err := throughBreaker(billingCB, c, func() (any, error) {
			return billingClient.GetBalance(c.Request.Context(), &billingPb.GetBalanceRequest{
				UserId:   middleware.UserID(c),
				Currency: currency,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*billingPb.GetBalanceResponse)
		c.JSON(http.StatusOK, gin.H{
			"currency":   billingCurrencyName(resp.GetCurrency()),
			"balance":    resp.GetBalance(),
			"updated_at": resp.GetUpdatedAt(),
		})
	})

	r.GET("/api/v1/billing/transactions", middleware.RequireAuth(authClient), func(c *gin.Context) {
		currency, ok := parseBillingCurrency(c.Query("currency"))
		if !ok {
			c.JSON(http.StatusBadRequest, gin.H{"error": "currency must be lamps or tickets"})
			return
		}
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
		if limit <= 0 {
			limit = 20
		}
		if limit > 100 {
			limit = 100
		}
		offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
		if offset < 0 {
			offset = 0
		}
		out, err := throughBreaker(billingCB, c, func() (any, error) {
			return billingClient.GetTransactionHistory(c.Request.Context(), &billingPb.GetTransactionHistoryRequest{
				UserId:   middleware.UserID(c),
				Currency: currency,
				Limit:    int32(limit),
				Offset:   int32(offset),
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*billingPb.GetTransactionHistoryResponse)
		items := make([]gin.H, 0, len(resp.GetTransactions()))
		for _, tx := range resp.GetTransactions() {
			items = append(items, gin.H{
				"id":            tx.GetId(),
				"currency":      billingCurrencyName(tx.GetCurrency()),
				"amount":        tx.GetAmount(),
				"balance_after": tx.GetBalanceAfter(),
				"reason":        tx.GetReason(),
				"created_at":    tx.GetCreatedAt(),
			})
		}
		c.JSON(http.StatusOK, gin.H{"transactions": items, "total": resp.GetTotal()})
	})

	// Inventory client is needed by shop purchase (decrement catalog stock) and
	// by /api/inventory/* routes below — create once, reuse.
	inventoryConn, err := client.Dial(cfg.InventoryAddr)
	if err != nil {
		log.Fatalf("Failed to connect to inventory: %v", err)
	}
	defer inventoryConn.Close()
	inventoryClient := inventoryPb.NewInventoryServiceClient(inventoryConn)
	inventoryCB := newServiceBreaker("inventory", 256)

	shopConn, err := client.Dial(cfg.ShopAddr)
	if err != nil {
		log.Fatalf("Failed to connect to shop: %v", err)
	}
	defer shopConn.Close()
	shopClient := shopPb.NewShopServiceClient(shopConn)
	shopCB := newServiceBreaker("shop", 256)

	// Добавь эндпоинты:
	r.GET("/api/v1/shop/items", middleware.RequireAuth(authClient), func(c *gin.Context) {
		category := c.Query("category")
		gameID := c.Query("game_id")

		out, err := throughBreaker(shopCB, c, func() (any, error) {
			return shopClient.GetItems(c.Request.Context(), &shopPb.GetItemsRequest{
				UserId:   middleware.UserID(c),
				Category: category,
				GameId:   gameID,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*shopPb.GetItemsResponse)
		c.JSON(http.StatusOK, dto.ShopItemsCatalog(resp.GetItems()))
	})

	r.POST("/api/v1/shop/purchase", middleware.RequireAuth(authClient), func(c *gin.Context) {
		var req struct {
			ItemID string `json:"item_id"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		out, err := throughBreaker(shopCB, c, func() (any, error) {
			return shopClient.PurchaseItem(c.Request.Context(), &shopPb.PurchaseItemRequest{
				UserId: middleware.UserID(c),
				ItemId: req.ItemID,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*shopPb.PurchaseItemResponse)

		// Catalog cards live in inventory; shop.items.stock is a synced mirror
		// (often default 999). Decrement the inventory source of truth so the
		// shop UI "В наличии: N" stays correct. Ignore NotFound (pure shop skins).
		// Shop purchase already committed — never write 503 from inventory CB here.
		var remainingStock *int32
		if req.ItemID != "" {
			resOut, resErr := inventoryCB.Execute(func() (any, error) {
				return inventoryClient.ReserveItem(withUserRole(c.Request.Context(), c), &inventoryPb.ReserveItemRequest{
					Id:       req.ItemID,
					Quantity: 1,
				})
			})
			if resErr == nil {
				if rresp, ok := resOut.(*inventoryPb.ReserveItemResponse); ok {
					v := rresp.GetRemainingStock()
					remainingStock = &v
				}
			} else if st, ok := status.FromError(resErr); ok && st.Code() == codes.NotFound {
				// Shop-only item (skin/theme) — no inventory row.
			} else {
				//log.Printf("shop purchase: inventory reserve failed item=%s: %v", req.ItemID, resErr)
				slog.Warn("shop purchase inventory reserve failed", "item_id", req.ItemID, "err", resErr)
			}
		}

		body := gin.H{
			"success":     resp.GetSuccess(),
			"message":     resp.GetMessage(),
			"new_balance": resp.GetNewBalance(),
		}
		if remainingStock != nil {
			body["remaining_stock"] = *remainingStock
		}
		c.JSON(http.StatusOK, body)
	})

	r.POST("/api/v1/shop/purchase/:id/cancel", middleware.RequireAuth(authClient), func(c *gin.Context) {
		itemID := c.Param("id")
		if itemID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "item id is required"})
			return
		}

		out, err := throughBreaker(shopCB, c, func() (any, error) {
			return shopClient.CancelPurchase(c.Request.Context(), &shopPb.CancelPurchaseRequest{
				UserId: middleware.UserID(c),
				ItemId: itemID,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*shopPb.CancelPurchaseResponse)

		var remainingStock *int32
		if !resp.GetAlreadyRefunded() && itemID != "" {
			// Shop cancel already committed — never write 503 from inventory CB here.
			relOut, relErr := inventoryCB.Execute(func() (any, error) {
				return inventoryClient.ReleaseItem(withUserRole(c.Request.Context(), c), &inventoryPb.ReleaseItemRequest{
					Id:       itemID,
					Quantity: 1,
				})
			})
			if relErr == nil {
				if rresp, ok := relOut.(*inventoryPb.ReleaseItemResponse); ok {
					v := rresp.GetRemainingStock()
					remainingStock = &v
				}
			} else if st, ok := status.FromError(relErr); ok && st.Code() == codes.NotFound {
				// Shop-only item — no inventory catalog row.
			} else {
				// log.Printf("shop cancel: inventory release failed item=%s: %v", itemID, relErr)
				slog.Warn("shop cancel inventory release failed", "item_id", itemID, "err", relErr)
			}
		}

		body := gin.H{
			"success":          resp.GetSuccess(),
			"message":          resp.GetMessage(),
			"new_balance":      resp.GetNewBalance(),
			"refunded_amount":  resp.GetRefundedAmount(),
			"already_refunded": resp.GetAlreadyRefunded(),
		}
		if remainingStock != nil {
			body["remaining_stock"] = *remainingStock
		}
		c.JSON(http.StatusOK, body)
	})

	r.GET("/api/v1/shop/inventory", middleware.RequireAuth(authClient), func(c *gin.Context) {
		out, err := throughBreaker(shopCB, c, func() (any, error) {
			return shopClient.GetInventory(c.Request.Context(), &shopPb.GetInventoryRequest{
				UserId: middleware.UserID(c),
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*shopPb.GetInventoryResponse)
		c.JSON(http.StatusOK, dto.ShopItems(resp.GetItems()))
	})

	// --- Payment (Boosty subscription) ---
	paymentConn, err := client.Dial(cfg.PaymentAddr)
	if err != nil {
		log.Fatalf("Failed to connect to payment: %v", err)
	}
	defer paymentConn.Close()
	paymentClient := paymentPb.NewPaymentServiceClient(paymentConn)
	paymentCB := newServiceBreaker("payment", 64)

	r.POST("/api/v1/payment/checkout", middleware.RequireAuth(authClient), func(c *gin.Context) {
		var req struct {
			Plan string `json:"plan"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.Plan == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "plan is required (present|future)"})
			return
		}
		out, err := throughBreaker(paymentCB, c, func() (any, error) {
			return paymentClient.CreateCheckout(c.Request.Context(), &paymentPb.CreateCheckoutRequest{
				UserId: middleware.UserID(c),
				Plan:   req.Plan,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*paymentPb.CreateCheckoutResponse)
		c.JSON(http.StatusOK, gin.H{
			"payment_id":   resp.PaymentId,
			"checkout_url": resp.CheckoutUrl,
			"amount_rub":   resp.AmountRub,
			"plan":         resp.Plan,
			"status":       resp.Status,
		})
	})

	r.GET("/api/v1/payment/subscription", middleware.RequireAuth(authClient), func(c *gin.Context) {
		out, err := throughBreaker(paymentCB, c, func() (any, error) {
			return paymentClient.GetSubscription(c.Request.Context(), &paymentPb.GetSubscriptionRequest{
				UserId: middleware.UserID(c),
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*paymentPb.GetSubscriptionResponse)
		c.JSON(http.StatusOK, gin.H{
			"active":          resp.Active,
			"plan":            resp.Plan,
			"status":          resp.Status,
			"expires_at_unix": resp.ExpiresAtUnix,
			"amount_rub":      resp.AmountRub,
		})
	})

	// Admin-only user directory with billing + subscription enrichment.
	r.GET("/api/v1/admin/users", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAdmin), func(c *gin.Context) {
		q := c.Query("q")
		limit := int32(50)
		if l := c.Query("limit"); l != "" {
			if parsed, err := strconv.Atoi(l); err == nil && parsed > 0 && parsed <= 100 {
				limit = int32(parsed)
			}
		}
		offset := int32(0)
		if o := c.Query("offset"); o != "" {
			if parsed, err := strconv.Atoi(o); err == nil && parsed >= 0 {
				offset = int32(parsed)
			}
		}

		out, err := throughBreaker(authCB, c, func() (any, error) {
			return authClient.GetClient().ListUsers(c.Request.Context(), &authPb.ListUsersRequest{
				Query:  q,
				Limit:  limit,
				Offset: offset,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		list := out.(*authPb.ListUsersResponse)

		type adminUser struct {
			UserID       string `json:"user_id"`
			Email        string `json:"email"`
			Role         string `json:"role"`
			Nickname     string `json:"nickname"`
			CreatedAt    string `json:"created_at"`
			Lamps        int32  `json:"lamps"`
			Tickets      int32  `json:"tickets"`
			Subscription gin.H  `json:"subscription"`
		}

		rows := make([]adminUser, len(list.Users))
		var mu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, 8)
		ctx := c.Request.Context()

		for i, u := range list.Users {
			i, u := i, u
			rows[i] = adminUser{
				UserID:    u.GetUserId(),
				Email:     u.GetEmail(),
				Role:      u.GetRole(),
				Nickname:  u.GetNickname(),
				CreatedAt: u.GetCreatedAt(),
				Subscription: gin.H{
					"active": false,
					"plan":   "",
					"status": "none",
				},
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()

				var lamps, tickets int32
				if balAny, err := billingCB.Execute(func() (any, error) {
					return billingClient.GetAllBalances(ctx, &billingPb.GetAllBalancesRequest{UserId: u.GetUserId()})
				}); err == nil {
					if bal, ok := balAny.(*billingPb.GetAllBalancesResponse); ok {
						for _, b := range bal.GetBalances() {
							switch b.GetCurrency() {
							case billingPb.CurrencyType_LAMPS:
								lamps = b.GetBalance()
							case billingPb.CurrencyType_TICKETS:
								tickets = b.GetBalance()
							}
						}
					}
				}
				subH := gin.H{"active": false, "plan": "", "status": "none"}
				if subAny, err := paymentCB.Execute(func() (any, error) {
					return paymentClient.GetSubscription(ctx, &paymentPb.GetSubscriptionRequest{UserId: u.GetUserId()})
				}); err == nil {
					if sub, ok := subAny.(*paymentPb.GetSubscriptionResponse); ok && sub != nil {
						subH = gin.H{
							"active": sub.GetActive(),
							"plan":   sub.GetPlan(),
							"status": sub.GetStatus(),
						}
					}
				}

				mu.Lock()
				rows[i].Lamps = lamps
				rows[i].Tickets = tickets
				rows[i].Subscription = subH
				mu.Unlock()
			}()
		}
		wg.Wait()

		c.JSON(http.StatusOK, gin.H{
			"users":  rows,
			"total":  list.GetTotal(),
			"limit":  limit,
			"offset": offset,
		})
	})

	r.GET("/api/v1/payment/can-purchase-merch", middleware.RequireAuth(authClient), func(c *gin.Context) {
		out, err := throughBreaker(paymentCB, c, func() (any, error) {
			return paymentClient.CanPurchaseMerch(c.Request.Context(), &paymentPb.CanPurchaseMerchRequest{
				UserId: middleware.UserID(c),
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*paymentPb.CanPurchaseMerchResponse)
		c.JSON(http.StatusOK, gin.H{"allowed": resp.Allowed, "reason": resp.Reason})
	})

	r.POST("/api/v1/admin/payments/grant-subscription", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAdmin), func(c *gin.Context) {
		var req struct {
			UserID string `json:"user_id"`
			Plan   string `json:"plan"`
			Days   int32  `json:"days"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if req.UserID == "" || req.Plan == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "user_id and plan are required"})
			return
		}

		out, err := throughBreaker(paymentCB, c, func() (any, error) {
			return paymentClient.GrantSubscription(c.Request.Context(), &paymentPb.GrantSubscriptionRequest{
				UserId: req.UserID,
				Plan:   req.Plan,
				Days:   req.Days,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*paymentPb.GrantSubscriptionResponse)
		c.JSON(http.StatusOK, gin.H{
			"success":         resp.Success,
			"subscription_id": resp.SubscriptionId,
			"expires_at_unix": resp.ExpiresAtUnix,
		})
	})

	r.POST("/api/v1/admin/payments/revoke-subscription", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAdmin), func(c *gin.Context) {
		var req struct {
			UserID string `json:"user_id"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.UserID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "user_id is required"})
			return
		}

		out, err := throughBreaker(paymentCB, c, func() (any, error) {
			return paymentClient.RevokeSubscription(c.Request.Context(), &paymentPb.RevokeSubscriptionRequest{
				UserId: req.UserID,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*paymentPb.RevokeSubscriptionResponse)
		c.JSON(http.StatusOK, gin.H{
			"success": resp.Success,
			"message": resp.Message,
		})
	})

	r.POST("/api/v1/admin/shop/purchases/cancel", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAdmin), func(c *gin.Context) {
		var req struct {
			UserID string `json:"user_id"`
			ItemID string `json:"item_id"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.UserID == "" || req.ItemID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "user_id and item_id are required"})
			return
		}

		out, err := throughBreaker(shopCB, c, func() (any, error) {
			return shopClient.AdminCancelPurchase(c.Request.Context(), &shopPb.AdminCancelPurchaseRequest{
				UserId: req.UserID,
				ItemId: req.ItemID,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*shopPb.CancelPurchaseResponse)
		c.JSON(http.StatusOK, gin.H{
			"success":          resp.GetSuccess(),
			"message":          resp.GetMessage(),
			"new_balance":      resp.GetNewBalance(),
			"refunded_amount":  resp.GetRefundedAmount(),
			"already_refunded": resp.GetAlreadyRefunded(),
		})
	})

	r.POST("/api/v1/payment/webhook", func(c *gin.Context) {
		raw, err := c.GetRawData()
		if err != nil || len(raw) == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "empty body"})
			return
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(raw))

		sig := c.GetHeader("X-Boosty-Signature")
		if sig == "" {
			sig = c.GetHeader("X-Hub-Signature-256")
		}

		var req struct {
			PaymentID       string `json:"payment_id"`
			ProviderRef     string `json:"provider_ref"`
			WebhookSecret   string `json:"webhook_secret"`
			WebhookSecretCW string `json:"webhookSecret"`
			AmountRub       int32  `json:"amount_rub"`
			AmountRubCW     int32  `json:"amountRub"`
		}
		if err := json.Unmarshal(raw, &req); err != nil || req.PaymentID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "payment_id is required"})
			return
		}
		webhookSecret := req.WebhookSecret
		if webhookSecret == "" {
			webhookSecret = req.WebhookSecretCW
		}
		if webhookSecret == "" {
			webhookSecret = c.GetHeader("X-Webhook-Secret")
		}
		if webhookSecret == "" {
			webhookSecret = c.GetHeader("X-Boosty-Webhook-Secret")
		}
		if webhookSecret == "" {
			webhookSecret = c.Query("webhook_secret")
		}
		if err := gwhook.Authorize(cfg.PaymentWebhookSecret, webhookSecret, raw, sig); err != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
			return
		}
		amountRub := req.AmountRub
		if amountRub == 0 {
			amountRub = req.AmountRubCW
		}
		out, err := throughBreaker(paymentCB, c, func() (any, error) {
			return paymentClient.ConfirmPayment(c.Request.Context(), &paymentPb.ConfirmPaymentRequest{
				PaymentId:     req.PaymentID,
				ProviderRef:   req.ProviderRef,
				WebhookSecret: webhookSecret,
				AmountRub:     amountRub,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if err != nil {
			writePaymentConfirmError(c, err)
			return
		}
		resp := out.(*paymentPb.ConfirmPaymentResponse)
		c.JSON(http.StatusOK, gin.H{
			"success":         resp.Success,
			"message":         resp.Message,
			"subscription_id": resp.SubscriptionId,
			"expires_at_unix": resp.ExpiresAtUnix,
		})
	})

	// YooKassa webhook stub (local dev): maps a simplified YooKassa notification
	// to our existing payment activation flow.
	//
	// Expected minimal payload (for smoke tests):
	// {
	//   "event": "payment.succeeded",
	//   "object": { "id": "<payment_id>", "status": "succeeded" }
	// }
	r.POST("/api/v1/payment/yookassa/webhook", func(c *gin.Context) {
		var req struct {
			Event         string `json:"event"`
			WebhookSecret string `json:"webhook_secret"`
			Object        struct {
				ID     string `json:"id"`
				Status string `json:"status"`
			} `json:"object"`
		}

		if err := c.ShouldBindJSON(&req); err != nil || req.Object.ID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "object.id (payment_id) is required"})
			return
		}

		// Extract webhook secret from body/header/query.
		webhookSecret := req.WebhookSecret
		if webhookSecret == "" {
			webhookSecret = c.GetHeader("X-Webhook-Secret")
		}
		if webhookSecret == "" {
			webhookSecret = c.Query("webhook_secret")
		}

		// Ignore non-success events for the stub.
		if req.Object.Status != "" && req.Object.Status != "succeeded" {
			c.JSON(http.StatusOK, gin.H{"success": true, "message": "ignored (status != succeeded)", "event": req.Event})
			return
		}

		out, err := throughBreaker(paymentCB, c, func() (any, error) {
			return paymentClient.ConfirmPayment(c.Request.Context(), &paymentPb.ConfirmPaymentRequest{
				PaymentId:     req.Object.ID,
				ProviderRef:   req.Object.ID,
				WebhookSecret: webhookSecret,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if err != nil {
			writePaymentConfirmError(c, err)
			return
		}

		resp := out.(*paymentPb.ConfirmPaymentResponse)
		c.JSON(http.StatusOK, gin.H{
			"success":         resp.Success,
			"message":         resp.Message,
			"subscription_id": resp.SubscriptionId,
			"expires_at_unix": resp.ExpiresAtUnix,
		})
	})

	// --- Authors ---
	authorsConn, err := client.Dial(cfg.AuthorsAddr)
	if err != nil {
		log.Fatalf("Failed to connect to authors: %v", err)
	}
	defer authorsConn.Close()
	authorsClient := authorsPb.NewAuthorsServiceClient(authorsConn)
	authorsCB := newServiceBreaker("authors", 64)

	r.PUT("/api/v1/authors/me", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAuthor, RoleAdmin), func(c *gin.Context) {
		var req struct {
			DisplayName string `json:"display_name"`
			Bio         string `json:"bio"`
			AvatarURL   string `json:"avatar_url"`
			Portfolio   string `json:"portfolio"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.DisplayName == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "display_name is required"})
			return
		}
		out, err := throughBreaker(authorsCB, c, func() (any, error) {
			return authorsClient.UpsertProfile(c.Request.Context(), &authorsPb.UpsertProfileRequest{
				UserId:      middleware.UserID(c),
				DisplayName: req.DisplayName,
				Bio:         req.Bio,
				AvatarUrl:   req.AvatarURL,
				Portfolio:   req.Portfolio,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*authorsPb.UpsertProfileResponse)
		c.JSON(http.StatusOK, dto.Author(resp.Author))
	})

	// r.GET("/api/v1/authors/me", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAuthor, RoleAdmin), func(c *gin.Context) {
	// 	out, err := throughBreaker(authorsCB, c, func() (any, error) {
	// 		return authorsClient.GetAuthor(c.Request.Context(), &authorsPb.GetAuthorRequest{
	// 			UserId: middleware.UserID(c),
	// 		})
	// 	})
	// 	if err == circuit.ErrOpen {
	// 		return
	// 	}
	// 	if handleRPCError(c, err) {
	// 		return
	// 	}
	// 	resp := out.(*authorsPb.GetAuthorResponse)
	// 	c.JSON(http.StatusOK, dto.Author(resp.Author))
	// })

	r.GET("/api/v1/authors/me", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAuthor, RoleAdmin), func(c *gin.Context) {
		out, err := throughBreaker(authorsCB, c, func() (any, error) {
			// /me must return soft-deleted (active=false) authors too,
			// so a reverted author can see their profile and reason (MOD-3).
			return authorsClient.GetMyAuthor(c.Request.Context(), &authorsPb.GetMyAuthorRequest{
				UserId: middleware.UserID(c),
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*authorsPb.GetMyAuthorResponse)
		c.JSON(http.StatusOK, dto.Author(resp.Author))
	})

	// Wave 3 C3 — author sales (read-only aggregates + purchase rows).
	r.GET("/api/v1/authors/me/sales", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAuthor, RoleAdmin), func(c *gin.Context) {
		authorID := middleware.UserID(c)
		if middleware.Role(c) == RoleAdmin {
			if q := strings.TrimSpace(c.Query("author_id")); q != "" {
				authorID = q
			}
		}
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
		offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
		if limit <= 0 {
			limit = 50
		}

		invOut, err := throughBreaker(inventoryCB, c, func() (any, error) {
			return inventoryClient.SearchItems(c.Request.Context(), &inventoryPb.SearchItemsRequest{
				Filters: map[string]string{"author_id": authorID, "include_deleted": "1"},
				Limit:   100,
				Offset:  0,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		invResp := invOut.(*inventoryPb.SearchItemsResponse)
		itemIDs := make([]string, 0, len(invResp.GetItems()))
		names := make(map[string]string, len(invResp.GetItems()))
		for _, it := range invResp.GetItems() {
			itemIDs = append(itemIDs, it.GetId())
			names[it.GetId()] = it.GetName()
		}
		// Page remaining item ids if author has >100 items.
		totalItems := invResp.GetTotal()
		for off := int32(100); int64(off) < totalItems; off += 100 {
			moreOut, err := throughBreaker(inventoryCB, c, func() (any, error) {
				return inventoryClient.SearchItems(c.Request.Context(), &inventoryPb.SearchItemsRequest{
					Filters: map[string]string{"author_id": authorID, "include_deleted": "1"},
					Limit:   100,
					Offset:  off,
				})
			})
			if err == circuit.ErrOpen {
				return
			}
			if handleRPCError(c, err) {
				return
			}
			more := moreOut.(*inventoryPb.SearchItemsResponse)
			for _, it := range more.GetItems() {
				itemIDs = append(itemIDs, it.GetId())
				names[it.GetId()] = it.GetName()
			}
		}

		if len(itemIDs) == 0 {
			c.JSON(http.StatusOK, gin.H{
				"sales_count":    0,
				"tickets_earned": 0,
				"purchases":      []any{},
				"total":          0,
				"author_id":      authorID,
			})
			return
		}

		shopOut, err := throughBreaker(shopCB, c, func() (any, error) {
			return shopClient.ListPurchasesByItemIDs(c.Request.Context(), &shopPb.ListPurchasesByItemIDsRequest{
				ItemIds: itemIDs,
				Limit:   int32(limit),
				Offset:  int32(offset),
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		sales := shopOut.(*shopPb.ListPurchasesByItemIDsResponse)

		emailCache := map[string]string{}
		purchases := make([]gin.H, 0, len(sales.GetPurchases()))
		for _, p := range sales.GetPurchases() {
			email := emailCache[p.GetUserId()]
			if email == "" {
				if uOut, uErr := throughBreaker(authCB, c, func() (any, error) {
					return authClient.GetClient().GetUser(c.Request.Context(), &authPb.GetUserRequest{UserId: p.GetUserId()})
				}); uErr == nil {
					if ur, ok := uOut.(*authPb.GetUserResponse); ok {
						email = maskEmail(ur.GetEmail())
						emailCache[p.GetUserId()] = email
					}
				}
				if email == "" {
					email = "hidden"
				}
			}
			purchases = append(purchases, gin.H{
				"id":           p.GetId(),
				"item_id":      p.GetItemId(),
				"item_name":    names[p.GetItemId()],
				"buyer_email":  email,
				"price":        p.GetPrice(),
				"status":       p.GetStatus(),
				"purchased_at": p.GetPurchasedAt(),
				"refunded_at":  p.GetRefundedAt(),
			})
		}

		c.JSON(http.StatusOK, gin.H{
			"sales_count":    sales.GetSalesCount(),
			"tickets_earned": sales.GetTicketsEarned(),
			"purchases":      purchases,
			"total":          sales.GetTotal(),
			"author_id":      authorID,
			"limit":          limit,
			"offset":         offset,
		})
	})

	// Wave 3 C1 — author application (approval is C2).
	r.POST("/api/v1/authors/apply", middleware.RequireAuth(authClient), func(c *gin.Context) {
		var req struct {
			DisplayName  string `json:"display_name"`
			Portfolio    string `json:"portfolio"`
			Motivation   string `json:"motivation"`
			ContactEmail string `json:"contact_email"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if strings.TrimSpace(req.DisplayName) == "" || strings.TrimSpace(req.Motivation) == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "display_name and motivation are required"})
			return
		}
		contact := strings.TrimSpace(req.ContactEmail)
		if contact == "" {
			contact = middleware.Email(c)
		}
		if contact == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "contact_email is required"})
			return
		}
		out, err := throughBreaker(authorsCB, c, func() (any, error) {
			return authorsClient.SubmitApplication(c.Request.Context(), &authorsPb.SubmitApplicationRequest{
				UserId:       middleware.UserID(c),
				CallerRole:   middleware.Role(c),
				DisplayName:  strings.TrimSpace(req.DisplayName),
				Portfolio:    strings.TrimSpace(req.Portfolio),
				Motivation:   strings.TrimSpace(req.Motivation),
				ContactEmail: contact,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*authorsPb.SubmitApplicationResponse)
		app := resp.GetApplication()
		if js != nil && app != nil {
			adminIDs := listAdminUserIDs(c.Request.Context(), authClient, authCB)
			payload, _ := json.Marshal(map[string]any{
				"event":          "author.application.submitted",
				"application_id": app.GetId(),
				"user_id":        app.GetUserId(),
				"display_name":   app.GetDisplayName(),
				"admin_ids":      adminIDs,
			})
			if _, err := js.Publish("author.application.submitted", payload); err != nil {
				// log.Printf("publish author.application.submitted: %v", err)
				slog.Warn("publish author.application.submitted failed", "err", err)
			}
		}
		c.JSON(http.StatusOK, resp.Application)
	})

	r.GET("/api/v1/authors/me/application", middleware.RequireAuth(authClient), func(c *gin.Context) {
		out, err := throughBreaker(authorsCB, c, func() (any, error) {
			return authorsClient.GetMyApplication(c.Request.Context(), &authorsPb.GetMyApplicationRequest{
				UserId: middleware.UserID(c),
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*authorsPb.GetMyApplicationResponse)
		c.JSON(http.StatusOK, resp.Application)
	})

	// Wave 3 C2 — admin application review (orchestrates Auth.UpdateRole on approve).
	r.GET("/api/v1/authors/applications", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAdmin), func(c *gin.Context) {
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
		offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
		statusFilter := strings.TrimSpace(c.DefaultQuery("status", "pending"))
		out, err := throughBreaker(authorsCB, c, func() (any, error) {
			return authorsClient.ListApplications(c.Request.Context(), &authorsPb.ListApplicationsRequest{
				Status: statusFilter,
				Limit:  int32(limit),
				Offset: int32(offset),
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*authorsPb.ListApplicationsResponse)
		c.JSON(http.StatusOK, gin.H{
			"applications": dto.AuthorApplications(resp.GetApplications()),
			"total":        resp.GetTotal(),
			"limit":        limit,
			"offset":       offset,
			"status":       statusFilter,
		})
	})

	r.POST("/api/v1/authors/applications/:id/approve", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAdmin), func(c *gin.Context) {
		appID := c.Param("id")
		out, err := throughBreaker(authorsCB, c, func() (any, error) {
			return authorsClient.ApproveApplication(c.Request.Context(), &authorsPb.ApproveApplicationRequest{
				ApplicationId: appID,
				ReviewerId:    middleware.UserID(c),
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*authorsPb.ApproveApplicationResponse)
		userID := ""
		if resp.GetApplication() != nil {
			userID = resp.GetApplication().GetUserId()
		}
		if userID == "" {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "approved application missing user_id"})
			return
		}

		_, roleErr := throughBreaker(authCB, c, func() (any, error) {
			return authClient.GetClient().UpdateRole(c.Request.Context(), &authPb.UpdateRoleRequest{
				UserId: userID,
				Role:   RoleAuthor,
			})
		})
		if roleErr == circuit.ErrOpen {
			_, _ = authorsClient.RevertApplication(c.Request.Context(), &authorsPb.RevertApplicationRequest{
				ApplicationId: appID,
			})
			return
		}
		if roleErr != nil {
			_, _ = authorsClient.RevertApplication(c.Request.Context(), &authorsPb.RevertApplicationRequest{
				ApplicationId: appID,
			})
			if handleRPCError(c, roleErr) {
				return
			}
			c.JSON(http.StatusBadGateway, gin.H{"error": "failed to update role after approve"})
			return
		}

		if js != nil {
			payload, _ := json.Marshal(map[string]any{
				"event":          "author.application.approved",
				"application_id": appID,
				"user_id":        userID,
			})
			if _, err := js.Publish("author.application.approved", payload); err != nil {
				//log.Printf("publish author.application.approved: %v", err)
				slog.Warn("publish author.application.approved failed", "err", err)
			}
		}

		c.JSON(http.StatusOK, gin.H{
			"application":           dto.AuthorApplication(resp.GetApplication()),
			"author":                dto.Author(resp.GetAuthor()),
			"role_updated_user_id":  userID,
			"role_refresh_required": true,
		})
	})

	r.POST("/api/v1/authors/applications/:id/reject", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAdmin), func(c *gin.Context) {
		var req struct {
			ReviewerNote string `json:"reviewer_note"`
		}
		_ = c.ShouldBindJSON(&req)
		out, err := throughBreaker(authorsCB, c, func() (any, error) {
			return authorsClient.RejectApplication(c.Request.Context(), &authorsPb.RejectApplicationRequest{
				ApplicationId: c.Param("id"),
				ReviewerId:    middleware.UserID(c),
				ReviewerNote:  strings.TrimSpace(req.ReviewerNote),
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*authorsPb.RejectApplicationResponse)
		c.JSON(http.StatusOK, dto.AuthorApplication(resp.GetApplication()))
	})

	r.GET("/api/v1/authors/:user_id", func(c *gin.Context) {
		out, err := throughBreaker(authorsCB, c, func() (any, error) {
			return authorsClient.GetAuthor(c.Request.Context(), &authorsPb.GetAuthorRequest{
				UserId: c.Param("user_id"),
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*authorsPb.GetAuthorResponse)
		c.JSON(http.StatusOK, resp.Author)
	})

	r.GET("/api/v1/authors", func(c *gin.Context) {
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
		offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
		out, err := throughBreaker(authorsCB, c, func() (any, error) {
			return authorsClient.ListAuthors(c.Request.Context(), &authorsPb.ListAuthorsRequest{
				Limit:  int32(limit),
				Offset: int32(offset),
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*authorsPb.ListAuthorsResponse)
		c.JSON(http.StatusOK, gin.H{"authors": dto.Authors(resp.GetAuthors()), "total": resp.GetTotal()})
	})

	// --- Notification (in-app inbox) ---
	notificationConn, err := client.Dial(cfg.NotificationAddr)
	if err != nil {
		log.Fatalf("Failed to connect to notification: %v", err)
	}
	defer notificationConn.Close()
	notificationClient := notificationPb.NewNotificationServiceClient(notificationConn)
	notificationCB := newServiceBreaker("notification", 64)

	r.GET("/api/v1/notifications", middleware.RequireAuth(authClient), func(c *gin.Context) {
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
		offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
		unreadOnly := c.Query("unread_only") == "1" || strings.EqualFold(c.Query("unread_only"), "true")
		out, err := throughBreaker(notificationCB, c, func() (any, error) {
			return notificationClient.ListNotifications(c.Request.Context(), &notificationPb.ListNotificationsRequest{
				UserId:     middleware.UserID(c),
				Limit:      int32(limit),
				Offset:     int32(offset),
				UnreadOnly: unreadOnly,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*notificationPb.ListNotificationsResponse)
		c.JSON(http.StatusOK, gin.H{
			"notifications": dto.Notifications(resp.GetNotifications()),
			"total":         resp.GetTotal(),
			"unread_count":  resp.GetUnreadCount(),
		})
	})

	r.POST("/api/v1/notifications/:id/read", middleware.RequireAuth(authClient), func(c *gin.Context) {
		id := c.Param("id")
		if id == "all" {
			id = ""
		}
		out, err := throughBreaker(notificationCB, c, func() (any, error) {
			return notificationClient.MarkRead(c.Request.Context(), &notificationPb.MarkReadRequest{
				UserId:         middleware.UserID(c),
				NotificationId: id,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*notificationPb.MarkReadResponse)
		c.JSON(http.StatusOK, gin.H{"marked": resp.GetMarked()})
	})

	// --- History ---
	historyConn, err := client.Dial(cfg.HistoryAddr)
	if err != nil {
		log.Fatalf("Failed to connect to history: %v", err)
	}
	defer historyConn.Close()
	historyClient := historyPb.NewHistoryServiceClient(historyConn)
	historyCB := newServiceBreaker("history", 64)

	r.GET("/api/v1/history", middleware.RequireAuth(authClient), func(c *gin.Context) {
		limit := historyListLimit(c.DefaultQuery("limit", "10"))
		offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
		if offset < 0 {
			offset = 0
		}
		out, err := throughBreaker(historyCB, c, func() (any, error) {
			return historyClient.ListEvents(c.Request.Context(), &historyPb.ListEventsRequest{
				UserId:    middleware.UserID(c),
				EventType: c.Query("event_type"),
				Limit:     int32(limit),
				Offset:    int32(offset),
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*historyPb.ListEventsResponse)
		c.JSON(http.StatusOK, gin.H{"events": dto.HistoryEvents(resp.GetEvents()), "total": resp.GetTotal()})
	})

	r.GET("/api/v1/admin/history", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAdmin), func(c *gin.Context) {
		userID := strings.TrimSpace(c.Query("user_id"))
		if userID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "user_id required"})
			return
		}
		limit := historyListLimit(c.DefaultQuery("limit", "10"))
		offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
		if offset < 0 {
			offset = 0
		}
		out, err := throughBreaker(historyCB, c, func() (any, error) {
			return historyClient.ListEvents(c.Request.Context(), &historyPb.ListEventsRequest{
				UserId:    userID,
				EventType: c.Query("event_type"),
				Limit:     int32(limit),
				Offset:    int32(offset),
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*historyPb.ListEventsResponse)
		c.JSON(http.StatusOK, gin.H{
			"user_id": userID,
			"events":  dto.HistoryEvents(resp.GetEvents()),
			"total":   resp.GetTotal(),
		})
	})

	// --- Analytics ---
	analyticsConn, err := client.Dial(cfg.AnalyticsAddr)
	if err != nil {
		log.Fatalf("Failed to connect to analytics: %v", err)
	}
	defer analyticsConn.Close()
	analyticsClient := analyticsPb.NewAnalyticsServiceClient(analyticsConn)
	analyticsCB := newServiceBreaker("analytics", 32)

	r.GET("/api/v1/analytics/dau", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAdmin), func(c *gin.Context) {
		days, _ := strconv.Atoi(c.DefaultQuery("days", "30"))
		out, err := throughBreaker(analyticsCB, c, func() (any, error) {
			return analyticsClient.GetDAU(c.Request.Context(), &analyticsPb.GetDAURequest{Days: int32(days)})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*analyticsPb.GetDAUResponse)
		c.JSON(http.StatusOK, gin.H{"days": dto.DayCounts(resp.GetDays())})
	})

	r.GET("/api/v1/analytics/mau", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAdmin), func(c *gin.Context) {
		days, _ := strconv.Atoi(c.DefaultQuery("days", "30"))
		out, err := throughBreaker(analyticsCB, c, func() (any, error) {
			return analyticsClient.GetMAU(c.Request.Context(), &analyticsPb.GetMAURequest{Days: int32(days)})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*analyticsPb.GetMAUResponse)
		c.JSON(http.StatusOK, gin.H{"mau": resp.Mau, "window_days": resp.WindowDays})
	})

	r.GET("/api/v1/analytics/retention", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAdmin), func(c *gin.Context) {
		cohort, _ := strconv.Atoi(c.DefaultQuery("cohort_days_ago", "7"))
		window, _ := strconv.Atoi(c.DefaultQuery("window_days", "7"))
		out, err := throughBreaker(analyticsCB, c, func() (any, error) {
			return analyticsClient.GetRetention(c.Request.Context(), &analyticsPb.GetRetentionRequest{
				CohortDaysAgo: int32(cohort),
				WindowDays:    int32(window),
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*analyticsPb.GetRetentionResponse)
		c.JSON(http.StatusOK, gin.H{
			"cohort_day":  resp.GetCohortDay(),
			"cohort_size": resp.GetCohortSize(),
			"points":      dto.RetentionPoints(resp.GetPoints()),
		})
	})

	r.GET("/api/v1/admin/metrics/commerce", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAdmin), func(c *gin.Context) {
		mauDays, _ := strconv.Atoi(c.DefaultQuery("mau_days", "30"))
		out, err := throughBreaker(paymentCB, c, func() (any, error) {
			return paymentClient.GetCommerceMetrics(c.Request.Context(), &paymentPb.GetCommerceMetricsRequest{})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		metrics := out.(*paymentPb.GetCommerceMetricsResponse)
		var arpuPerMau int32
		mauOut, mauErr := throughBreaker(analyticsCB, c, func() (any, error) {
			return analyticsClient.GetMAU(c.Request.Context(), &analyticsPb.GetMAURequest{Days: int32(mauDays)})
		})
		if mauErr == nil && mauOut != nil {
			if mauResp, ok := mauOut.(*analyticsPb.GetMAUResponse); ok && mauResp.GetMau() > 0 {
				arpuPerMau = int32(metrics.GetTotalRevenueRub() / int64(mauResp.GetMau()))
			}
		}
		c.JSON(http.StatusOK, gin.H{
			"total_revenue_rub":           metrics.GetTotalRevenueRub(),
			"paying_users":                metrics.GetPayingUsers(),
			"completed_payments":          metrics.GetCompletedPayments(),
			"avg_revenue_per_payer_rub":   metrics.GetAvgRevenuePerPayerRub(),
			"ltv_proxy_per_payer_rub":     metrics.GetAvgRevenuePerPayerRub(),
			"arpu_per_mau_rub":            arpuPerMau,
			"mau_window_days":             mauDays,
		})
	})

	// Inventory gRPC client created earlier (shared with shop purchase).

	// GET /api/inventory/items — список товаров с фильтрами
	r.GET("/api/v1/inventory/items", middleware.RequireAuth(authClient), func(c *gin.Context) {
		filters := make(map[string]string)
		if authorID := c.Query("author_id"); authorID != "" {
			filters["author_id"] = authorID
		}
		if itemType := c.Query("type"); itemType != "" {
			filters["type"] = itemType
		}
		if priceMin := c.Query("price_min"); priceMin != "" {
			filters["price_min"] = priceMin
		}
		if priceMax := c.Query("price_max"); priceMax != "" {
			filters["price_max"] = priceMax
		}
		if query := c.Query("query"); query != "" {
			filters["query"] = query
		}
		includeDeleted := c.Query("include_deleted") == "1" || strings.EqualFold(c.Query("include_deleted"), "true")
		if includeDeleted {
			role := middleware.Role(c)
			if role != RoleAuthor && role != RoleAdmin {
				c.JSON(http.StatusForbidden, gin.H{"error": "include_deleted requires author or admin"})
				return
			}
			filters["include_deleted"] = "1"
			// Non-admin authors may only see their own deleted rows.
			if role != RoleAdmin {
				filters["author_id"] = middleware.UserID(c)
			}
		}

		limit := int32(20)
		if l := c.Query("limit"); l != "" {
			if parsed, err := strconv.Atoi(l); err == nil && parsed > 0 {
				limit = int32(parsed)
			}
		}
		if limit > 100 {
			limit = 100
		}
		offset := int32(0)
		if o := c.Query("offset"); o != "" {
			if parsed, err := strconv.Atoi(o); err == nil && parsed >= 0 {
				offset = int32(parsed)
			}
		}

		out, err := throughBreaker(inventoryCB, c, func() (any, error) {
			return inventoryClient.SearchItems(c.Request.Context(), &inventoryPb.SearchItemsRequest{
				Filters: filters,
				Limit:   limit,
				Offset:  offset,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*inventoryPb.SearchItemsResponse)
		
		// Author/admin видит полные attributes (для формы редактирования).
		// User видит урезанный DTO (для витрины).
		role := middleware.Role(c)
		if role == RoleAuthor || role == RoleAdmin {
			// // Полный DTO: все attributes, images, и т.д.
			// fullItems := make([]gin.H, 0, len(resp.GetItems()))
			// for _, item := range resp.GetItems() {
			// 	fullItems = append(fullItems, gin.H{
			// 		"id":          item.GetId(),
			// 		"author_id":   item.GetAuthorId(),
			// 		"type":        item.GetType(),
			// 		"name":        item.GetName(),
			// 		"description": item.GetDescription(),
			// 		"price":       item.GetPrice(),
			// 		"stock":       item.GetStock(),
			// 		"attributes":  item.GetAttributes().AsMap(), // <-- ПОЛНЫЕ
			// 		"images":      item.GetImages(),
			// 		"created_at":  item.GetCreatedAt(),
			// 		"updated_at":  item.GetUpdatedAt(),
			// 		"version":     item.GetVersion(),
			// 	})
			// }
			// c.JSON(http.StatusOK, gin.H{"items": fullItems, "total": resp.GetTotal()})
			c.JSON(http.StatusOK, gin.H{
				"items": dto.InventoryItems(resp.GetItems()),
				"total": resp.GetTotal(),
			})
			return
		}

		// Catalog list DTO: omit card_text / flavor_text (detail GET stays full).
		// User (витрина) — урезанный DTO (без card_text, flavor_text).
		c.JSON(http.StatusOK, gin.H{
			"items": dto.InventoryItemsCatalog(resp.GetItems()),
			"total": resp.GetTotal(),
		})	
	})



	// POST /api/inventory/items — создать товар (только author/admin)
	r.POST("/api/v1/inventory/items", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAuthor, RoleAdmin), func(c *gin.Context) {
		userID := middleware.UserID(c)

		var req struct {
			Type        string                 `json:"type"`
			Name        string                 `json:"name"`
			Description string                 `json:"description"`
			Price       float64                `json:"price"`
			Stock       int32                  `json:"stock"`
			Attributes  map[string]interface{} `json:"attributes"`
			Images      []string               `json:"images"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		attrs, err := structpb.NewStruct(req.Attributes)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid attributes: " + err.Error()})
			return
		}

		out, err := throughBreaker(inventoryCB, c, func() (any, error) {
			return inventoryClient.CreateItem(withUserRole(c.Request.Context(), c), &inventoryPb.CreateItemRequest{
				AuthorId:    userID,
				Type:        req.Type,
				Name:        req.Name,
				Description: req.Description,
				Price:       req.Price,
				Stock:       req.Stock,
				Attributes:  attrs,
				Images:      req.Images,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*inventoryPb.ItemResponse)
		c.JSON(http.StatusOK, dto.InventoryItemResponse(resp))
	})

	// POST /api/inventory/items/bulk — массовое создание (author/admin)
	// Must be registered before /items/:id so "bulk" is not captured as an id.
	r.POST("/api/v1/inventory/items/bulk", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAuthor, RoleAdmin), func(c *gin.Context) {
		userID := middleware.UserID(c)

		var req struct {
			Items []struct {
				Type        string                 `json:"type"`
				Name        string                 `json:"name"`
				Description string                 `json:"description"`
				Price       float64                `json:"price"`
				Stock       int32                  `json:"stock"`
				Attributes  map[string]interface{} `json:"attributes"`
				Images      []string               `json:"images"`
			} `json:"items"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if len(req.Items) == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "items array is required"})
			return
		}

		pbItems := make([]*inventoryPb.CreateItemRequest, 0, len(req.Items))
		for _, item := range req.Items {
			attrs, err := structpb.NewStruct(item.Attributes)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "invalid attributes: " + err.Error()})
				return
			}
			pbItems = append(pbItems, &inventoryPb.CreateItemRequest{
				AuthorId:    userID,
				Type:        item.Type,
				Name:        item.Name,
				Description: item.Description,
				Price:       item.Price,
				Stock:       item.Stock,
				Attributes:  attrs,
				Images:      item.Images,
			})
		}

		out, err := throughBreaker(inventoryCB, c, func() (any, error) {
			return inventoryClient.BulkCreateItems(c.Request.Context(), &inventoryPb.BulkCreateItemsRequest{
				Items: pbItems,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*inventoryPb.BulkCreateItemsResponse)

		c.JSON(http.StatusOK, gin.H{"success": resp.Success, "count": resp.Count})
	})

	// GET /api/inventory/items/:id — получить товар по ID
	r.GET("/api/v1/inventory/items/:id", middleware.RequireAuth(authClient), func(c *gin.Context) {
		itemID := c.Param("id")
		if itemID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "item id is required"})
			return
		}

		out, err := throughBreaker(inventoryCB, c, func() (any, error) {
			return inventoryClient.GetItem(c.Request.Context(), &inventoryPb.GetItemRequest{
				Id: itemID,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*inventoryPb.ItemResponse)
		c.JSON(http.StatusOK, dto.InventoryItemResponse(resp))
	})

	// PUT /api/inventory/items/:id — обновить товар (author владелец или admin)
	r.PUT("/api/v1/inventory/items/:id", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAuthor, RoleAdmin), func(c *gin.Context) {
		userID := middleware.UserID(c)

		itemID := c.Param("id")
		if itemID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "item id is required"})
			return
		}

		if middleware.Role(c) != RoleAdmin {
			out, err := throughBreaker(inventoryCB, c, func() (any, error) {
				return inventoryClient.GetItem(c.Request.Context(), &inventoryPb.GetItemRequest{Id: itemID})
			})
			if err == circuit.ErrOpen {
				return
			}
			if handleRPCError(c, err) {
				return
			}
			existing := out.(*inventoryPb.ItemResponse)
			if existing.Item == nil {
				c.JSON(http.StatusNotFound, gin.H{"error": "item not found"})
				return
			}
			if existing.Item.AuthorId != userID {
				c.JSON(http.StatusForbidden, gin.H{"error": "you can only edit your own items"})
				return
			}
		}

		var req struct {
			Type        string                 `json:"type"`
			Name        string                 `json:"name"`
			Description string                 `json:"description"`
			Price       *float64               `json:"price"`
			Stock       *int32                 `json:"stock"`
			Version     int32                  `json:"version"`
			Attributes  map[string]interface{} `json:"attributes"`
			Images      []string               `json:"images"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		attrs, err := structpb.NewStruct(req.Attributes)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid attributes"})
			return
		}

		out, err := throughBreaker(inventoryCB, c, func() (any, error) {
			return inventoryClient.UpdateItem(withUserRole(c.Request.Context(), c), &inventoryPb.UpdateItemRequest{
				Id:          itemID,
				AuthorId:    userID,
				Type:        req.Type,
				Name:        req.Name,
				Description: req.Description,
				Price:       req.Price,
				Stock:       req.Stock,
				Version:     req.Version,
				Attributes:  attrs,
				Images:      req.Images,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*inventoryPb.ItemResponse)
		c.JSON(http.StatusOK, dto.InventoryItemResponse(resp))
	})

	// DELETE /api/inventory/items/:id — удалить товар (author владелец или admin)
	r.DELETE("/api/v1/inventory/items/:id", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAuthor, RoleAdmin), func(c *gin.Context) {
		userID := middleware.UserID(c)

		itemID := c.Param("id")
		if itemID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "item id is required"})
			return
		}

		if middleware.Role(c) != RoleAdmin {
			out, err := throughBreaker(inventoryCB, c, func() (any, error) {
				return inventoryClient.GetItem(c.Request.Context(), &inventoryPb.GetItemRequest{Id: itemID})
			})
			if err == circuit.ErrOpen {
				return
			}
			if handleRPCError(c, err) {
				return
			}
			existing := out.(*inventoryPb.ItemResponse)
			if existing.Item == nil {
				c.JSON(http.StatusNotFound, gin.H{"error": "item not found"})
				return
			}
			if existing.Item.AuthorId != userID {
				c.JSON(http.StatusForbidden, gin.H{"error": "you can only delete your own items"})
				return
			}
		}

		_, err := throughBreaker(inventoryCB, c, func() (any, error) {
			return inventoryClient.DeleteItem(withUserRole(c.Request.Context(), c), &inventoryPb.DeleteItemRequest{
				Id: itemID,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}

		c.JSON(http.StatusOK, gin.H{"success": true, "message": "item deleted"})
	})

	// POST /api/inventory/items/:id/reserve — уменьшить stock
	r.POST("/api/v1/inventory/items/:id/reserve", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAuthor, RoleAdmin), func(c *gin.Context) {
		itemID := c.Param("id")
		if itemID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "item id is required"})
			return
		}

		var req struct {
			Quantity int32 `json:"quantity"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if req.Quantity < 1 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "quantity must be >= 1"})
			return
		}

		out, err := throughBreaker(inventoryCB, c, func() (any, error) {
			return inventoryClient.ReserveItem(withUserRole(c.Request.Context(), c), &inventoryPb.ReserveItemRequest{
				Id:       itemID,
				Quantity: req.Quantity,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*inventoryPb.ReserveItemResponse)

		c.JSON(http.StatusOK, gin.H{
			"success":         resp.Success,
			"remaining_stock": resp.RemainingStock,
		})
	})

	// DELETE /api/inventory/items/:id/soft — мягкое удаление (author владелец или admin)
	r.DELETE("/api/v1/inventory/items/:id/soft", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAuthor, RoleAdmin), func(c *gin.Context) {
		userID := middleware.UserID(c)
		itemID := c.Param("id")
		if itemID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "item id is required"})
			return
		}

		if middleware.Role(c) != RoleAdmin {
			out, err := throughBreaker(inventoryCB, c, func() (any, error) {
				return inventoryClient.GetItem(c.Request.Context(), &inventoryPb.GetItemRequest{Id: itemID})
			})
			if err == circuit.ErrOpen {
				return
			}
			if handleRPCError(c, err) {
				return
			}
			existing := out.(*inventoryPb.ItemResponse)
			if existing.Item == nil {
				c.JSON(http.StatusNotFound, gin.H{"error": "item not found"})
				return
			}
			if existing.Item.AuthorId != userID {
				c.JSON(http.StatusForbidden, gin.H{"error": "you can only soft-delete your own items"})
				return
			}
		}

		if _, err := throughBreaker(inventoryCB, c, func() (any, error) {
			return inventoryClient.SoftDeleteItem(withUserRole(c.Request.Context(), c), &inventoryPb.SoftDeleteItemRequest{Id: itemID})
		}); err == circuit.ErrOpen {
			return
		} else if handleRPCError(c, err) {
			return
		}

		c.JSON(http.StatusOK, gin.H{"success": true, "message": "item soft deleted"})
	})

	// POST /api/inventory/items/:id/restore — восстановить после soft delete (author владелец или admin)
	r.POST("/api/v1/inventory/items/:id/restore", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAuthor, RoleAdmin), func(c *gin.Context) {
		userID := middleware.UserID(c)
		itemID := c.Param("id")
		if itemID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "item id is required"})
			return
		}

		if middleware.Role(c) != RoleAdmin {
			out, err := throughBreaker(inventoryCB, c, func() (any, error) {
				return inventoryClient.SearchItems(c.Request.Context(), &inventoryPb.SearchItemsRequest{
					Filters: map[string]string{
						"id":              itemID,
						"author_id":       userID,
						"include_deleted": "1",
					},
					Limit:  1,
					Offset: 0,
				})
			})
			if err == circuit.ErrOpen {
				return
			}
			if handleRPCError(c, err) {
				return
			}
			found := out.(*inventoryPb.SearchItemsResponse)
			if found.GetTotal() == 0 || len(found.GetItems()) == 0 {
				c.JSON(http.StatusForbidden, gin.H{"error": "you can only restore your own items"})
				return
			}
		}

		if _, err := throughBreaker(inventoryCB, c, func() (any, error) {
			return inventoryClient.RestoreItem(withUserRole(c.Request.Context(), c), &inventoryPb.RestoreItemRequest{Id: itemID})
		}); err == circuit.ErrOpen {
			return
		} else if handleRPCError(c, err) {
			return
		}

		c.JSON(http.StatusOK, gin.H{"success": true, "message": "item restored"})
	})

	// GET /api/inventory/stats — статистика по товарам (только admin)
	r.GET("/api/v1/inventory/stats", middleware.RequireAuth(authClient), middleware.RequireRole(RoleAdmin), func(c *gin.Context) {
		out, err := throughBreaker(inventoryCB, c, func() (any, error) {
			return inventoryClient.GetStats(withUserRole(c.Request.Context(), c), &inventoryPb.EmptyRequest{})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*inventoryPb.StatsResponse)

		byType := resp.GetByType()
		if byType == nil {
			byType = map[string]int64{}
		}
		byAuthor := resp.GetByAuthor()
		if byAuthor == nil {
			byAuthor = map[string]int64{}
		}
		top := resp.GetTopExpensive()
		if top == nil {
			top = []*inventoryPb.TopItem{}
		}

		// Enrich author UUIDs → email (best-effort; keep UUID on miss).
		// Call auth directly — do not use throughBreaker (it writes HTTP on open).
		authorEmails := make(map[string]string, len(byAuthor))
		for authorID := range byAuthor {
			u, uErr := authClient.GetClient().GetUser(c.Request.Context(), &authPb.GetUserRequest{UserId: authorID})
			if uErr != nil || u == nil || u.GetEmail() == "" {
				continue
			}
			authorEmails[authorID] = u.GetEmail()
		}

		topJSON := make([]gin.H, 0, len(top))
		for _, item := range top {
			if item == nil {
				continue
			}
			topJSON = append(topJSON, gin.H{
				"id":        item.GetId(),
				"name":      item.GetName(),
				"price":     item.GetPrice(),
				"author_id": item.GetAuthorId(),
			})
		}

		c.JSON(http.StatusOK, gin.H{
			"total_items":          resp.GetTotalItems(),
			"total_stock":          resp.GetTotalStock(),
			"by_type":              byType,
			"by_author":            byAuthor,
			"distinct_author_ids":  int64(len(byAuthor)),
			"author_emails":        authorEmails,
			"top_expensive":        topJSON,
		})
	})

	r.GET("/api/v1/leaderboard", func(c *gin.Context) {
		gameID := c.Query("game_id")
		limit := c.Query("limit")
		levelQ := c.Query("level")

		var limitInt int32 = 10
		if limit != "" {
			if l, err := strconv.Atoi(limit); err == nil {
				limitInt = int32(l)
			}
		}
		var levelInt int32 = 1
		if levelQ != "" {
			if l, err := strconv.Atoi(levelQ); err == nil && l >= 1 {
				levelInt = int32(l)
			}
		}

		out, err := throughBreaker(leaderboardCB, c, func() (any, error) {
			return leaderboardClient.GetTopScores(c.Request.Context(), &leaderboardPb.GetTopScoresRequest{
				GameId: gameID,
				Limit:  limitInt,
				Level:  levelInt,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*leaderboardPb.GetTopScoresResponse)
		c.JSON(http.StatusOK, gin.H{"entries": dto.ScoreEntries(resp.GetEntries())})
	})

	r.POST("/api/v1/auth/update-nickname", middleware.RequireAuth(authClient), func(c *gin.Context) {
		var req struct {
			Nickname string `json:"nickname"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		userID := middleware.UserID(c)
		_, err := throughBreaker(authCB, c, func() (any, error) {
			return authClient.GetClient().UpdateNickname(c.Request.Context(), &authPb.UpdateNicknameRequest{
				UserId:   userID,
				Nickname: req.Nickname,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}

		if _, profErr := throughBreaker(profileCB, c, func() (any, error) {
			return profileClient.UpdatePublicProfile(c.Request.Context(), &profilePb.UpdatePublicProfileRequest{
				UserId:   userID,
				Nickname: req.Nickname,
			})
		}); profErr != nil && profErr != circuit.ErrOpen {
			//log.Printf("⚠️ profile UpdatePublicProfile after nickname: %v", profErr)
			slog.Warn("profile UpdatePublicProfile after nickname", "err", profErr)
		}

		// Refresh LB nicknames by user_id (all games) via NATS.
		if js != nil {
			payload, _ := json.Marshal(map[string]string{
				"user_id":  userID,
				"nickname": req.Nickname,
			})
			if _, pubErr := js.Publish("event.user.nickname.updated", payload); pubErr != nil {
				//log.Printf("⚠️ publish event.user.nickname.updated: %v", pubErr)
				slog.Warn("publish event.user.nickname.updated failed", "err", pubErr)
			}
		}

		c.JSON(http.StatusOK, gin.H{"success": true, "message": "nickname updated"})
	})

	// /api/game/submit previously trusted the "user_id" field from the request body
	// with no auth check at all, letting anyone submit scores for any account.
	// It now requires a valid token and always uses the authenticated user's id.
	r.POST("/api/v1/game/submit", middleware.RequireAuth(authClient), func(c *gin.Context) {
		body, _ := c.GetRawData()
		c.Request.Body = io.NopCloser(bytes.NewBuffer(body))

		cacheKey := string(body)
		if cached, ok := scoreCache.Get(cacheKey); ok {
			c.Data(http.StatusOK, "application/json", cached)
			return
		}

		var req struct {
			UserID    string `json:"user_id"`
			GameID    string `json:"game_id"`
			Level     int32  `json:"level"`
			Score     int32  `json:"score"`
			UserEmail string `json:"user_email"`
			Nickname  string `json:"nickname"`
			Seed      string `json:"seed"`
			BoostID   string `json:"boost_id"`
			Moves     []struct {
				FromX     int32 `json:"fromX"`
				FromY     int32 `json:"fromY"`
				ToX       int32 `json:"toX"`
				ToY       int32 `json:"toY"`
				Timestamp int32 `json:"timestamp"`
			} `json:"moves"`
		}

		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		// Достаем ник из Auth (чтобы не зависеть от фронта)
		var nickname string
		userInfo, authErr := authClient.GetClient().GetUser(c.Request.Context(), &authPb.GetUserRequest{
			UserId: middleware.UserID(c),
		})
		if authErr == nil && userInfo != nil {
			nickname = userInfo.GetNickname()
			// Если ника нет — fallback на email
			if nickname == "" {
				email := userInfo.GetEmail()
				if idx := strings.Index(email, "@"); idx > 0 {
					nickname = email[:idx]
				}
			}
		} else {
			//log.Printf("⚠️ Failed to get user info for nickname: %v", authErr)
			slog.Warn("auth user lookup for nickname failed", "err", authErr)
			// Fallback на то, что прислал фронт (если есть)
			nickname = req.Nickname
		}

		moves := make([]*gamePb.Move, len(req.Moves))
		for i, m := range req.Moves {
			moves[i] = &gamePb.Move{
				FromX:     m.FromX,
				FromY:     m.FromY,
				ToX:       m.ToX,
				ToY:       m.ToY,
				Timestamp: m.Timestamp,
			}
		}

		out, err := throughBreaker(gameCB, c, func() (any, error) {
			return gameClient.SubmitScore(c.Request.Context(), &gamePb.SubmitScoreRequest{
				UserId:    middleware.UserID(c),
				GameId:    req.GameID,
				Level:     req.Level,
				Score:     req.Score,
				UserEmail: req.UserEmail,
				// Nickname:  req.Nickname,
				Nickname:  nickname, // новое (из Auth, с fallback)
				Seed:      req.Seed,
				Moves:     moves,
				BoostId:   req.BoostID,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*gamePb.SubmitScoreResponse)

		// Explicit map keeps ranked=false (proto3 omitempty would drop it).
		respBody := gin.H{
			"success":        resp.GetSuccess(),
			"new_highscore":  resp.GetNewHighscore(),
			"rank":           resp.GetRank(),
			"message":        resp.GetMessage(),
			"lamps_earned":   resp.GetLampsEarned(),
			"tickets_earned": resp.GetTicketsEarned(),
			"ranked":         resp.GetRanked(),
		}
		respJSON, _ := json.Marshal(respBody)
		scoreCache.Set(cacheKey, respJSON)
		c.JSON(http.StatusOK, respBody)
	})

	// Tamagotchi daily gift: +1000 tickets (idempotent per UTC day) + FE still adds care points.
	r.POST("/api/v1/game/companion/daily-gift", middleware.RequireAuth(authClient), func(c *gin.Context) {
		userID := middleware.UserID(c)
		day := time.Now().UTC().Format("2006-01-02")
		ref := "companion-daily-" + userID + "-" + day
		out, err := throughBreaker(billingCB, c, func() (any, error) {
			return billingClient.AddCurrency(c.Request.Context(), &billingPb.AddCurrencyRequest{
				UserId:      userID,
				Currency:    billingPb.CurrencyType_TICKETS,
				Amount:      1000,
				Reason:      "companion_daily_gift",
				ReferenceId: ref,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if err != nil {
			// Unique reference_id → already claimed today.
			msg := err.Error()
			if strings.Contains(strings.ToLower(msg), "duplicate") || strings.Contains(msg, "unique") {
				c.JSON(http.StatusOK, gin.H{
					"tickets_granted": 0,
					"already_claimed": true,
					"message":         "already claimed today",
				})
				return
			}
			if handleRPCError(c, err) {
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": msg})
			return
		}
		resp := out.(*billingPb.AddCurrencyResponse)
		c.JSON(http.StatusOK, gin.H{
			"tickets_granted": 1000,
			"already_claimed": false,
			"new_balance":     resp.GetNewBalance(),
			"message":         resp.GetMessage(),
		})
	})

	r.POST("/api/v1/game/boost/start", middleware.RequireAuth(authClient), func(c *gin.Context) {
		var req struct {
			GameID string `json:"game_id"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if req.GameID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "game_id is required"})
			return
		}
		out, err := throughBreaker(gameCB, c, func() (any, error) {
			return gameClient.StartBoost(c.Request.Context(), &gamePb.StartBoostRequest{
				UserId: middleware.UserID(c),
				GameId: req.GameID,
			})
		})
		if err == circuit.ErrOpen {
			return
		}
		if handleRPCError(c, err) {
			return
		}
		resp := out.(*gamePb.StartBoostResponse)
		c.JSON(http.StatusOK, gin.H{
			"boost_id":    resp.GetBoostId(),
			"boosted":     resp.GetBoosted(),
			"cost":        resp.GetCost(),
			"new_balance": resp.GetNewBalance(),
			"message":     resp.GetMessage(),
		})
	})

	srv := &http.Server{
		Addr:              "0.0.0.0:" + cfg.Port,
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Failed to start server: %v", err)
		}
	}()

	// log.Printf("🚀 Gateway listening on :%s", cfg.Port)
	// log.Printf("   WebSocket endpoint: ws://localhost:%s/ws/leaderboard", cfg.Port)
	slog.Info("gateway listening", "port", cfg.Port, "websocket", "ws://localhost:"+cfg.Port+"/ws/leaderboard")

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	// log.Println("Shutting down gateway gracefully...")
	slog.Info("shutting down gateway")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctx); err != nil {
		//log.Printf("HTTP server shutdown error: %v", err)
		slog.Error("HTTP server shutdown", "err", err)
	}

	authClient.Close()
	gameConn.Close()
	profileConn.Close()
	leaderboardConn.Close()
	billingConn.Close()
	if nc != nil {
		nc.Drain()
	}

	//log.Println("Gateway stopped gracefully")
	slog.Info("gateway stopped gracefully")
}
