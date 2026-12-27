package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	_ "github.com/lib/pq"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/reflection"

	"github.com/Eastwesser/event-horizon/pkg/migrator"
	"github.com/Eastwesser/event-horizon/platform/pkg/closer"
	"github.com/Eastwesser/event-horizon/platform/pkg/logger"
	billingPb "github.com/Eastwesser/event-horizon/services/billing/proto"
	leaderboardPb "github.com/Eastwesser/event-horizon/services/leaderboard/proto"
	"github.com/Eastwesser/event-horizon/services/game/internal/config"
	"github.com/Eastwesser/event-horizon/services/game/internal/handler"
	"github.com/Eastwesser/event-horizon/services/game/internal/interceptor"
	"github.com/Eastwesser/event-horizon/services/game/internal/repository"
	"github.com/Eastwesser/event-horizon/services/game/internal/service"
	"github.com/Eastwesser/event-horizon/services/game/internal/worker"
	"github.com/Eastwesser/event-horizon/services/game/migrations"
	pb "github.com/Eastwesser/event-horizon/services/game/proto"
)


type diContainer struct {
	cfg                 config.ConfigProvider

	db                  *sql.DB
	nc                  *nats.Conn
	js            	    nats.JetStreamContext
	billingClient       billingPb.BillingServiceClient
	leaderboardClient 	leaderboardPb.LeaderboardServiceClient
	repo              	repository.GameRepository
	svc           		service.GameService
	api           		pb.GameServiceServer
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
	endpoint := getenv("JAEGER_ENDPOINT", "localhost:4317")
	a.log.Info("initializing tracer", "endpoint", endpoint)

	exporter, err := otlptracegrpc.New(ctx,
		otlptracegrpc.WithEndpoint(endpoint),
		otlptracegrpc.WithInsecure(),
	)
	if err != nil {
		a.log.Warn("tracer exporter failed; continuing without OTLP", "err", err)
		return nil
	}

	tp := trace.NewTracerProvider(
		trace.WithBatcher(exporter),
		trace.WithResource(resource.NewWithAttributes(
			semconv.SchemaURL,
			semconv.ServiceNameKey.String("game"),
			attribute.String("environment", "development"),
		)),
	)
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))
	a.closer.AddNamed("otel tracer", func(ctx context.Context) error {
		return tp.Shutdown(ctx)
	})
	a.log.Info("jaeger tracer ready")
	return nil
}

func (a *App) initPostgres(ctx context.Context) error {
	db, err := sql.Open("postgres", a.cfg.PostgresConfig().DSN())
	if err != nil {
		return fmt.Errorf("postgres open: %w", err)
	}
	// P0 (10.11.2026): 25 connections starved under P=200 — same pattern as
	// inventory/shop. 40 submit VUs + retries → 6.4 per conn → submit p95 12s.
	// 100 matches PG max_connections=100.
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
	// Warmup: preload highscores into PG shared_buffers.
	if _, err := db.ExecContext(ctx, `SELECT pg_prewarm('highscores')`); err != nil {
		a.log.Warn("pg_prewarm failed (non-fatal)", "err", err)
	}

	a.di.db = db
	a.closer.AddNamed("postgres", func(context.Context) error {
		return db.Close()
	})
	a.log.Info("postgres ready, migrations applied")
	return nil
}

func (a *App) initNATS(_ context.Context) error {
	url := a.cfg.NATSConfig().URL()
	var nc *nats.Conn
	var lastErr error
	for i := 0; i < 30; i++ {
		nc, lastErr = nats.Connect(url)
		if lastErr == nil {
			break
		}
		a.log.Warn("nats connection attempt failed", "attempt", i+1, "of", 30, "err", lastErr)
		time.Sleep(1 * time.Second)
	}
	if lastErr != nil {
		return fmt.Errorf("nats connect after 30 attempts: %w", lastErr)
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
	addr := a.cfg.BillingAddr()
	billingConn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		a.log.Warn("billing dial failed; boosts disabled", "addr", addr, "err", err)
	} else {
		a.di.billingClient = billingPb.NewBillingServiceClient(billingConn)
		a.closer.AddNamed("billing grpc", func(context.Context) error {
			return billingConn.Close()
		})
		a.log.Info("billing client ready", "addr", addr)
	}

	lbAddr := a.cfg.LeaderboardAddr()
	lbConn, err := grpc.NewClient(lbAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		a.log.Warn("leaderboard dial failed; submit rank omitted", "addr", lbAddr, "err", err)
	} else {
		a.di.leaderboardClient = leaderboardPb.NewLeaderboardServiceClient(lbConn)
		a.closer.AddNamed("leaderboard grpc", func(context.Context) error {
			return lbConn.Close()
		})
		a.log.Info("leaderboard client ready", "addr", lbAddr)
	}

	a.di.repo = repository.NewPostgresGameRepo(a.di.db)
	a.di.svc = service.NewGameService(a.di.repo, a.di.js, a.di.billingClient, a.di.leaderboardClient)
	a.di.api = handler.NewGameHandler(a.di.svc)
	return nil
}

func (a *App) initOutbox(_ context.Context) error {
	outboxCtx, cancelOutbox := context.WithCancel(context.Background())
	outboxWorker := worker.NewOutboxWorker(a.di.db, a.di.js)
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
		),
	)
	pb.RegisterGameServiceServer(grpcServer, a.di.api)
	reflection.Register(grpcServer)

	a.grpcServer = grpcServer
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
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "service": "game"})
	})
	mux.HandleFunc("/ready", func(w http.ResponseWriter, r *http.Request) {
		if err := db.Ping(); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "degraded", "reason": "postgres unreachable"})
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ready", "service": "game"})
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

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
