package app

import (
	"context"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nats-io/nats.go"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"

	analyticsPb "github.com/Eastwesser/event-horizon/services/analytics/proto"
	authorsPb "github.com/Eastwesser/event-horizon/services/authors/proto"
	billingPb "github.com/Eastwesser/event-horizon/services/billing/proto"
	gamePb "github.com/Eastwesser/event-horizon/services/game/proto"
	"github.com/Eastwesser/event-horizon/services/gateway/internal/circuit"
	"github.com/Eastwesser/event-horizon/services/gateway/internal/client"
	"github.com/Eastwesser/event-horizon/services/gateway/internal/config"
	wshub "github.com/Eastwesser/event-horizon/services/gateway/internal/websocket"
	historyPb "github.com/Eastwesser/event-horizon/services/history/proto"
	inventoryPb "github.com/Eastwesser/event-horizon/services/inventory/proto"
	leaderboardPb "github.com/Eastwesser/event-horizon/services/leaderboard/proto"
	notificationPb "github.com/Eastwesser/event-horizon/services/notification/proto"
	paymentPb "github.com/Eastwesser/event-horizon/services/payment/proto"
	profilePb "github.com/Eastwesser/event-horizon/services/profile/proto"
	shopPb "github.com/Eastwesser/event-horizon/services/shop/proto"
)

// gatewayRuntime holds process-wide clients for the HTTP gateway.
type gatewayRuntime struct {
	cfg *config.Config
	hub *wshub.Hub
	nc  *nats.Conn
	js  nats.JetStreamContext
	rdb *redis.Client

	authClient         *client.AuthClient
	authCB             *circuit.Breaker
	gameConn           *grpc.ClientConn
	gameClient         gamePb.GameServiceClient
	gameCB             *circuit.Breaker
	profileConn        *grpc.ClientConn
	profileClient      profilePb.ProfileServiceClient
	profileCB          *circuit.Breaker
	leaderboardConn    *grpc.ClientConn
	leaderboardClient  leaderboardPb.LeaderboardServiceClient
	leaderboardCB      *circuit.Breaker
	billingConn        *grpc.ClientConn
	billingClient      billingPb.BillingServiceClient
	billingCB          *circuit.Breaker
	inventoryConn      *grpc.ClientConn
	inventoryClient    inventoryPb.InventoryServiceClient
	inventoryCB        *circuit.Breaker
	shopConn           *grpc.ClientConn
	shopClient         shopPb.ShopServiceClient
	shopCB             *circuit.Breaker
	paymentConn        *grpc.ClientConn
	paymentClient      paymentPb.PaymentServiceClient
	paymentCB          *circuit.Breaker
	authorsConn        *grpc.ClientConn
	authorsClient      authorsPb.AuthorsServiceClient
	authorsCB          *circuit.Breaker
	notificationConn   *grpc.ClientConn
	notificationClient notificationPb.NotificationServiceClient
	notificationCB     *circuit.Breaker
	historyConn        *grpc.ClientConn
	historyClient      historyPb.HistoryServiceClient
	historyCB          *circuit.Breaker
	analyticsConn      *grpc.ClientConn
	analyticsClient    analyticsPb.AnalyticsServiceClient
	analyticsCB        *circuit.Breaker

	tracerShutdown func(context.Context) error
}

func (g *gatewayRuntime) close() {
	if g.authClient != nil {
		g.authClient.Close()
	}
	for _, c := range []*grpc.ClientConn{
		g.gameConn, g.profileConn, g.leaderboardConn, g.billingConn,
		g.inventoryConn, g.shopConn, g.paymentConn, g.authorsConn,
		g.notificationConn, g.historyConn, g.analyticsConn,
	} {
		if c != nil {
			_ = c.Close()
		}
	}
	if g.nc != nil {
		_ = g.nc.Drain()
	}
	if g.rdb != nil {
		_ = g.rdb.Close()
	}
	if g.tracerShutdown != nil {
		_ = g.tracerShutdown(context.Background())
	}
}

func (g *gatewayRuntime) serve(r *gin.Engine) {
	srv := &http.Server{
		Addr:              "0.0.0.0:" + g.cfg.Port,
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Failed to start server: %v", err)
		}
	}()

	slog.Info("gateway listening", "port", g.cfg.Port, "websocket", "ws://localhost:"+g.cfg.Port+"/ws/leaderboard")

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	slog.Info("shutting down gateway")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctx); err != nil {
		slog.Error("HTTP server shutdown", "err", err)
	}

	slog.Info("gateway stopped gracefully")
}
