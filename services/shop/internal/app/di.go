package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/reflection"

	"github.com/Eastwesser/event-horizon/contracts/events"
	"github.com/Eastwesser/event-horizon/pkg/migrator"
	"github.com/Eastwesser/event-horizon/platform/pkg/closer"
	"github.com/Eastwesser/event-horizon/platform/pkg/kafka"
	"github.com/Eastwesser/event-horizon/platform/pkg/logger"
	"github.com/Eastwesser/event-horizon/platform/pkg/metrics"
	"github.com/Eastwesser/event-horizon/platform/pkg/tracing"
	billingPb "github.com/Eastwesser/event-horizon/services/billing/proto"
	paymentPb "github.com/Eastwesser/event-horizon/services/payment/proto"
	"github.com/Eastwesser/event-horizon/services/shop/internal/config"
	"github.com/Eastwesser/event-horizon/services/shop/internal/handler"
	"github.com/Eastwesser/event-horizon/services/shop/internal/interceptor"
	"github.com/Eastwesser/event-horizon/services/shop/internal/repository"
	"github.com/Eastwesser/event-horizon/services/shop/internal/service"
	"github.com/Eastwesser/event-horizon/services/shop/internal/worker"
	"github.com/Eastwesser/event-horizon/services/shop/migrations"
	pb "github.com/Eastwesser/event-horizon/services/shop/proto"
)

type diContainer struct {
	cfg config.ConfigProvider

	db        *sql.DB
	redisRepo *repository.RedisShopRepo
	nc        *nats.Conn
	js        nats.JetStreamContext
	pgRepo    *repository.PostgresShopRepo
	billing   billingPb.BillingServiceClient
	svc       service.ShopService
	api       pb.ShopServiceServer
}

func newDiContainer(cfg config.ConfigProvider) *diContainer {
	return &diContainer{cfg: cfg}
}

func (a *App) init(ctx context.Context) error {
	steps := []func(context.Context) error{
		a.initLogger,
		a.initCloser,
		a.initTracer,
		a.initPostgres,
		a.initRedis,
		a.initNATS,
		a.initDomain,
		a.initOutbox,
		a.initGRPC,
		a.initMetricsHTTP,
	}
	for _, step := range steps {
		if err := step(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) initLogger(_ context.Context) error {
	lc := a.cfg.LoggerConfig()
	a.log = logger.NewFrom(lc.Level(), lc.Format())
	return nil
}

func (a *App) initCloser(_ context.Context) error {
	a.closer = closer.New(a.log)
	return nil
}

func (a *App) initTracer(ctx context.Context) error {
	cfg := tracing.ConfigForEnv("shop")
	shutdown, err := tracing.Init(ctx, cfg)
	if err != nil {
		a.log.Warn("tracer init failed; continuing without OTLP", "err", err)
		return nil
	}
	a.closer.AddNamed("otel tracer", shutdown)
	return nil
}

func (a *App) initPostgres(ctx context.Context) error {
	db, err := sql.Open("postgres", a.cfg.PostgresConfig().DSN())
	if err != nil {
		return fmt.Errorf("postgres open: %w", err)
	}
	// P0 (10.11.2026): 25 connections starved under P=200 — same pattern as
	// inventory. 140 browse + 20 purchase = 160 concurrent gRPC → 6.4 per
	// conn → shop/items p95 6.9s. 100 matches PG max_connections=100.
	db.SetMaxOpenConns(100)
	db.SetMaxIdleConns(50)
	db.SetConnMaxLifetime(5 * time.Minute)

	if err := db.Ping(); err != nil {
		_ = db.Close()
		return fmt.Errorf("postgres ping: %w", err)
	}
	if err := migrator.Up(db, migrations.FS); err != nil {
		_ = db.Close()
		return fmt.Errorf("migrations: %w", err)
	}

	// Warmup after migrations so items/purchases/inventory exist.
	for _, tbl := range []string{"items", "purchases", "inventory"} {
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`SELECT pg_prewarm('%s')`, tbl)); err != nil {
			a.log.Warn("pg_prewarm failed (non-fatal)", "table", tbl, "err", err)
		}
	}

	a.di.db = db
	a.closer.AddNamed("postgres", func(context.Context) error {
		return db.Close()
	})
	a.log.Info("postgres ready, migrations applied")
	return nil
}

func (a *App) initRedis(_ context.Context) error {
	rc := a.cfg.RedisConfig()
	a.di.redisRepo = repository.NewRedisShopRepo(rc.Addr(), rc.DB())
	a.log.Info("redis repo ready", "addr", rc.Addr(), "db", rc.DB())
	return nil
}

func (a *App) initNATS(_ context.Context) error {
	url := a.cfg.NATSConfig().URL()
	var nc *nats.Conn
	var err error
	for i := 0; i < 30; i++ {
		nc, err = nats.Connect(url)
		if err == nil {
			break
		}
		a.log.Warn("nats connection attempt failed", "attempt", i+1, "of", 30, "err", err)
		time.Sleep(1 * time.Second)
	}
	if err != nil {
		return fmt.Errorf("nats connect after 30 attempts: %w", err)
	}

	js, err := nc.JetStream()
	if err != nil {
		nc.Close()
		return fmt.Errorf("jetstream: %w", err)
	}

	a.di.nc = nc
	a.di.js = js
	a.closer.AddNamed("nats", func(context.Context) error {
		return nc.Drain()
	})
	a.log.Info("nats connected", "url", url)
	return nil
}

func (a *App) initDomain(_ context.Context) error {
	a.di.pgRepo = repository.NewPostgresShopRepo(a.di.db)

	billingConn, err := grpc.Dial(a.cfg.BillingConfig().Addr(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return fmt.Errorf("dial billing: %w", err)
	}
	a.closer.AddNamed("billing grpc", func(context.Context) error { return billingConn.Close() })
	billingClient := billingPb.NewBillingServiceClient(billingConn)
	a.di.billing = billingClient

	var paymentClient paymentPb.PaymentServiceClient
	if addr := a.cfg.PaymentConfig().Addr(); addr != "" {
		pconn, perr := grpc.Dial(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if perr != nil {
			a.log.Warn("payment dial failed (merch gate degraded)", "err", perr)
			metrics.MerchGateDisabled.Set(1)
		} else {
			a.closer.AddNamed("payment grpc", func(context.Context) error { return pconn.Close() })
			paymentClient = paymentPb.NewPaymentServiceClient(pconn)
			metrics.MerchGateDisabled.Set(0)
		}
	} else {
		metrics.MerchGateDisabled.Set(1)
	}

	subscribeInventorySync(a.di.js, a.di.pgRepo, a.log)
	subscribePurchaseFulfilled(a.di.js, a.di.pgRepo, a.log)

	a.di.svc = service.New(a.di.pgRepo, a.di.redisRepo, a.di.js, billingClient, paymentClient)
	a.di.api = handler.NewShopHandler(a.di.svc)
	return nil
}

func subscribeInventorySync(js nats.JetStreamContext, pg *repository.PostgresShopRepo, log *slog.Logger) {
	if js == nil || pg == nil {
		return
	}
	log.Info("subscribing to inventory.item.created")
	_, err := js.Subscribe("inventory.item.created", func(msg *nats.Msg) {
		var event map[string]interface{}
		if err := json.Unmarshal(msg.Data, &event); err != nil {
			log.Warn("inventory event parse failed", "err", err)
			_ = msg.Nak()
			return
		}
		itemID, ok := event["item_id"].(string)
		if !ok || itemID == "" {
			log.Warn("inventory event missing item_id", "event", event)
			_ = msg.Nak()
			return
		}
		name, _ := event["name"].(string)
		description, _ := event["description"].(string)
		price, _ := event["price"].(float64)
		stock := 1
		switch v := event["stock"].(type) {
		case float64:
			stock = int(v)
		case int:
			stock = v
		case int32:
			stock = int(v)
		case int64:
			stock = int(v)
		}
		if err := pg.CreateItemFromInventory(context.Background(), itemID, name, description, price, stock); err != nil {
			log.Warn("create shop item from inventory failed", "item_id", itemID, "err", err)
			_ = msg.Nak()
			return
		}
		_ = msg.Ack()
	}, nats.Durable("shop-inventory-sync"))
	if err != nil {
		log.Warn("inventory.item.created subscribe failed", "err", err)
		return
	}
	log.Info("subscribed to inventory.item.created")
}

func subscribePurchaseFulfilled(js nats.JetStreamContext, pg *repository.PostgresShopRepo, log *slog.Logger) {
	if js == nil || pg == nil {
		return
	}
	log.Info("subscribing to purchase.fulfilled")
	_, err := js.Subscribe(kafka.TopicPurchaseFulfilled, func(msg *nats.Msg) {
		fulfilled, err := events.UnmarshalPurchaseFulfilled(msg.Data)
		if err != nil {
			log.Warn("purchase.fulfilled parse failed", "err", err)
			_ = msg.Nak()
			return
		}
		if fulfilled.PurchaseUUID == "" {
			log.Warn("purchase.fulfilled missing purchase_uuid")
			_ = msg.Nak()
			return
		}
		if err := pg.MarkPurchaseFulfilled(context.Background(), fulfilled.PurchaseUUID); err != nil {
			log.Warn("mark purchase fulfilled failed", "purchase_id", fulfilled.PurchaseUUID, "err", err)
			_ = msg.Nak()
			return
		}
		_ = msg.Ack()
	}, nats.Durable("shop-purchase-fulfilled"))
	if err != nil {
		log.Warn("purchase.fulfilled subscribe failed", "err", err)
		return
	}
	log.Info("subscribed to purchase.fulfilled")
}

func (a *App) initOutbox(_ context.Context) error {
	outboxCtx, cancelOutbox := context.WithCancel(context.Background())
	outboxWorker := worker.NewOutboxWorker(a.di.db, a.di.js, func(ctx context.Context, payload []byte) error {
		if a.di.billing == nil {
			return fmt.Errorf("billing client missing")
		}
		var body struct {
			UserID      string `json:"user_id"`
			Amount      int    `json:"amount"`
			ReferenceID string `json:"reference_id"`
		}
		if err := json.Unmarshal(payload, &body); err != nil {
			return err
		}
		_, err := a.di.billing.AddCurrency(ctx, &billingPb.AddCurrencyRequest{
			UserId:      body.UserID,
			Currency:    billingPb.CurrencyType_TICKETS,
			Amount:      int32(body.Amount),
			Reason:      "shop_purchase_refund",
			ReferenceId: body.ReferenceID,
		})
		return err
	}, func(ctx context.Context, userID, spendRef string, price int) (bool, error) {
		if a.di.billing == nil {
			return false, fmt.Errorf("billing client missing")
		}
		resp, err := a.di.billing.SpendCurrency(ctx, &billingPb.SpendCurrencyRequest{
			UserId:      userID,
			Currency:    billingPb.CurrencyType_TICKETS,
			Amount:      int32(price),
			Reason:      "shop_purchase",
			ReferenceId: spendRef,
			CheckOnly:   false,
		})
		if err != nil {
			msg := strings.ToLower(err.Error())
			if strings.Contains(msg, "duplicate") || strings.Contains(msg, "23505") || strings.Contains(msg, "unique constraint") {
				return true, nil
			}
			if strings.Contains(msg, "insufficient balance") {
				return false, nil
			}
			return false, err
		}
		if resp != nil && resp.GetSuccess() {
			return true, nil
		}
		if resp != nil && isBillingDuplicateMsg(resp.GetMessage()) {
			return true, nil
		}
		return false, nil
	})
	outboxWorker.SetReplay(func(ctx context.Context, userID, itemID, purchaseID string, price int) error {
		item, err := a.di.pgRepo.GetItemByID(ctx, itemID)
		if err != nil {
			return err
		}
		if item == nil {
			return fmt.Errorf("item not found")
		}
		event := map[string]interface{}{
			"user_id":     userID,
			"item_id":     itemID,
			"item_name":   item.Name,
			"price":       price,
			"category":    item.Category,
			"purchase_id": purchaseID,
			"replay":      true,
		}
		eventData, _ := json.Marshal(event)
		paid := events.PurchasePaid{
			EventUUID:    uuid.NewString(),
			PurchaseUUID: purchaseID,
			UserUUID:     userID,
			ItemUUID:     itemID,
			Price:        int32(price),
		}
		paidBody, mErr := paid.Marshal()
		if mErr != nil {
			return mErr
		}
		return a.di.pgRepo.PurchaseItemWithStock(ctx, userID, itemID, purchaseID, price, []repository.OutboxRecord{
			{EventType: "shop.purchased", Payload: eventData},
			{EventType: kafka.TopicPurchasePaid, Payload: paidBody},
		})
	})
	go outboxWorker.Start(outboxCtx)
	a.closer.AddNamed("outbox worker", func(context.Context) error {
		cancelOutbox()
		return nil
	})
	a.log.Info("outbox worker started")
	return nil
}

func (a *App) initGRPC(_ context.Context) error {
	lis, err := net.Listen("tcp", ":"+a.cfg.GRPCConfig().Port())
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	a.listener = lis
	a.closer.AddNamed("tcp listener", func(context.Context) error {
		return lis.Close()
	})

	grpcServer := grpc.NewServer(
		grpc.StatsHandler(otelgrpc.NewServerHandler()),
		grpc.ChainUnaryInterceptor(
			interceptor.Recovery(),
			interceptor.Logger(),
			interceptor.Validate(),
			metrics.UnaryServerInterceptor("shop"),
		),
	)
	pb.RegisterShopServiceServer(grpcServer, a.di.api)
	reflection.Register(grpcServer)

	a.grpcServer = grpcServer
	metrics.SetHealthy("shop")
	a.closer.AddNamed("grpc server", func(context.Context) error {
		grpcServer.GracefulStop()
		return nil
	})
	return nil
}

func (a *App) initMetricsHTTP(_ context.Context) error {
	db := a.di.db
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.Handler())
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "service": "shop"})
	})
	mux.HandleFunc("/ready", func(w http.ResponseWriter, r *http.Request) {
		if err := db.Ping(); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "degraded", "reason": "postgres unreachable"})
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ready", "service": "shop"})
	})

	srv := &http.Server{Addr: ":" + a.cfg.MetricsConfig().Port(), Handler: mux}
	a.metricsServer = srv
	go func() {
		a.log.Info("metrics/health listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			a.log.Error("metrics server error", "err", err)
		}
	}()
	a.closer.AddNamed("metrics http", func(ctx context.Context) error {
		return srv.Shutdown(ctx)
	})
	return nil
}

func isBillingDuplicateMsg(msg string) bool {
	s := strings.ToLower(msg)
	return strings.Contains(s, "duplicate") || strings.Contains(s, "23505") || strings.Contains(s, "unique constraint")
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
