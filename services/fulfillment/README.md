# Fulfillment service

Digital **warehouse stub**: listens for `purchase.paid`, waits `ASSEMBLE_DELAY_SEC` (default 10s), publishes `purchase.fulfilled`. No gRPC — NATS JetStream consumer + metrics HTTP only.

## Role

Simulates assembly/shipping for merch purchases before Shop marks `fulfilled_at`. MVP uses in-memory delay, not an external WMS. Durability comes from JetStream (durable consumer), not a local outbox.

## Ports

| | Default |
|---|---|
| Metrics `/health` `/ready` | `9101` (`METRICS_PORT`) |

## Events

| Direction | Subject |
|---|---|
| In | `purchase.paid` |
| Out | `purchase.fulfilled` |

Env: `NATS_URL` (default `nats://localhost:4222`), `KAFKA_BROKERS` (optional, unused in MVP).

## Run locally

```bash
cd services/fulfillment
# Requires NATS with EVENTS stream (start nats-hub once per cluster).
go run ./cmd/main.go
```

## Cluster rebuild

```bash
cd ~/event_horizon/services/fulfillment
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o fulfillment-service ./cmd/main.go
cd ~/event_horizon
docker build -f Dockerfile.fulfillment.bin -t eastwesser/fulfillment:latest .
docker compose --env-file .env -f deployments/docker-compose.cluster.yml up -d fulfillment
```

## Tests

```bash
cd services/fulfillment
go test ./...
```

## Design note (P0-1)

Outbox here is **not** required for digital cards: replay via JetStream is enough. A transactional outbox becomes relevant only when integrating a real external WMS/shipping API.