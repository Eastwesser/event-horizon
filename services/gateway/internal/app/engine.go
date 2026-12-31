package app

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"

	"github.com/Eastwesser/event-horizon/services/gateway/internal/middleware"
	"github.com/Eastwesser/event-horizon/services/gateway/internal/ratelimit"
)

func (g *gatewayRuntime) newEngine() *gin.Engine {
	// gin.Default logs the raw URL, which would keep a socket ticket in the access log.
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(func(c *gin.Context) {
		start := time.Now()
		path := c.Request.URL.Path
		c.Next()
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
	r.Use(middleware.LegacyAPIRewrite(r))
	r.Use(otelgin.Middleware("gateway"))
	r.Use(middleware.AuditAdminWrites())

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

	if err := g.rdb.Ping(context.Background()).Err(); err == nil {
		limiter := ratelimit.NewRateLimiter(g.rdb)
		r.Use(middleware.RateLimitMiddleware(limiter))
	}

	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok", "service": "gateway"})
	})

	r.GET("/ready", func(c *gin.Context) {
		readyCtx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		if err := g.rdb.Ping(readyCtx).Err(); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "degraded", "reason": "redis unreachable"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ready", "service": "gateway"})
	})

	return r
}
