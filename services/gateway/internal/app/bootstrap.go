package app

import (
	"context"
	"log"
	"log/slog"
	"net/http"
	_ "net/http/pprof"

	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"

	analyticsPb "github.com/Eastwesser/event-horizon/services/analytics/proto"
	authorsPb "github.com/Eastwesser/event-horizon/services/authors/proto"
	billingPb "github.com/Eastwesser/event-horizon/services/billing/proto"
	gamePb "github.com/Eastwesser/event-horizon/services/game/proto"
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

func bootstrapGateway() *gatewayRuntime {
	cfg := config.Load()
	ctx := context.Background()
	g := &gatewayRuntime{cfg: cfg}

	shutdown, err := initTracer(ctx)
	if err != nil {
		slog.Warn("failed to initialize Jaeger tracer", "err", err)
	} else {
		g.tracerShutdown = shutdown
		slog.Info("Jaeger tracer ready", "service", "gateway")
	}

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

	g.hub = wshub.NewHub()
	go g.hub.Run()

	go func() {
		http.Handle("/metrics", promhttp.Handler())
		slog.Info("metrics listening", "addr", "0.0.0.0:"+cfg.MetricsPort)
		if err := http.ListenAndServe(":"+cfg.MetricsPort, nil); err != nil {
			slog.Error("metrics server failed", "err", err)
		}
	}()

	authClient, err := client.NewAuthClient(cfg.AuthAddr)
	if err != nil {
		log.Fatalf("Failed to connect to auth: %v", err)
	}
	g.authClient = authClient
	g.authCB = newServiceBreaker("auth", 128)

	g.gameConn, err = client.Dial(cfg.GameAddr)
	if err != nil {
		log.Fatalf("Failed to connect to game: %v", err)
	}
	g.gameClient = gamePb.NewGameServiceClient(g.gameConn)
	g.gameCB = newServiceBreaker("game", 128)

	g.profileConn, err = client.Dial(cfg.ProfileAddr)
	if err != nil {
		log.Fatalf("Failed to connect to profile: %v", err)
	}
	g.profileClient = profilePb.NewProfileServiceClient(g.profileConn)
	g.profileCB = newServiceBreaker("profile", 128)

	g.leaderboardConn, err = client.Dial(cfg.LeaderboardAddr)
	if err != nil {
		log.Fatalf("Failed to connect to leaderboard: %v", err)
	}
	g.leaderboardClient = leaderboardPb.NewLeaderboardServiceClient(g.leaderboardConn)
	g.leaderboardCB = newServiceBreaker("leaderboard", 128)

	g.billingConn, err = client.Dial(cfg.BillingAddr)
	if err != nil {
		log.Fatalf("Failed to connect to billing: %v", err)
	}
	g.billingClient = billingPb.NewBillingServiceClient(g.billingConn)
	g.billingCB = newServiceBreaker("billing", 64)

	g.inventoryConn, err = client.Dial(cfg.InventoryAddr)
	if err != nil {
		log.Fatalf("Failed to connect to inventory: %v", err)
	}
	g.inventoryClient = inventoryPb.NewInventoryServiceClient(g.inventoryConn)
	g.inventoryCB = newServiceBreaker("inventory", 256)

	g.shopConn, err = client.Dial(cfg.ShopAddr)
	if err != nil {
		log.Fatalf("Failed to connect to shop: %v", err)
	}
	g.shopClient = shopPb.NewShopServiceClient(g.shopConn)
	g.shopCB = newServiceBreaker("shop", 256)

	g.paymentConn, err = client.Dial(cfg.PaymentAddr)
	if err != nil {
		log.Fatalf("Failed to connect to payment: %v", err)
	}
	g.paymentClient = paymentPb.NewPaymentServiceClient(g.paymentConn)
	g.paymentCB = newServiceBreaker("payment", 64)

	g.authorsConn, err = client.Dial(cfg.AuthorsAddr)
	if err != nil {
		log.Fatalf("Failed to connect to authors: %v", err)
	}
	g.authorsClient = authorsPb.NewAuthorsServiceClient(g.authorsConn)
	g.authorsCB = newServiceBreaker("authors", 64)

	g.notificationConn, err = client.Dial(cfg.NotificationAddr)
	if err != nil {
		log.Fatalf("Failed to connect to notification: %v", err)
	}
	g.notificationClient = notificationPb.NewNotificationServiceClient(g.notificationConn)
	g.notificationCB = newServiceBreaker("notification", 64)

	g.historyConn, err = client.Dial(cfg.HistoryAddr)
	if err != nil {
		log.Fatalf("Failed to connect to history: %v", err)
	}
	g.historyClient = historyPb.NewHistoryServiceClient(g.historyConn)
	g.historyCB = newServiceBreaker("history", 64)

	g.analyticsConn, err = client.Dial(cfg.AnalyticsAddr)
	if err != nil {
		log.Fatalf("Failed to connect to analytics: %v", err)
	}
	g.analyticsClient = analyticsPb.NewAnalyticsServiceClient(g.analyticsConn)
	g.analyticsCB = newServiceBreaker("analytics", 32)

	nc, err := nats.Connect(cfg.NATSUrl)
	if err != nil {
		slog.Warn("NATS connect failed; WebSocket fan-out disabled", "err", err)
	} else {
		g.nc = nc
		js, jsErr := nc.JetStream()
		if jsErr != nil {
			slog.Warn("JetStream context failed", "err", jsErr)
		} else {
			g.js = js
			_, err = js.AddStream(&nats.StreamConfig{
				Name:     "EVENTS",
				Subjects: []string{"event.>", "score.updated"},
				Storage:  nats.FileStorage,
			})
			if err != nil {
				slog.Warn("EVENTS stream add (may already exist)", "err", err)
			}

			_, err = js.Subscribe("score.updated", func(msg *nats.Msg) {
				g.hub.Broadcast(msg.Data)
				slog.Debug("broadcast score update to websocket clients")
			}, nats.Durable("gateway-websocket"))
			if err != nil {
				slog.Warn("subscribe score.updated failed", "err", err)
			}
		}
	}

	g.rdb = redis.NewClient(&redis.Options{Addr: cfg.RedisAddr})
	if err := g.rdb.Ping(context.Background()).Err(); err != nil {
		slog.Warn("redis connect failed", "err", err)
	} else {
		slog.Info("redis connected for rate limiter")
	}

	return g
}
