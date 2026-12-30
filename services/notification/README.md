# Notification service

In-app inbox (author application events, record beaten, purchases). Persists rows in Postgres; gateway proxies list/mark-read.

## Role

Stores per-user notifications and exposes them over gRPC. Producers (gateway NATS consumers, other services) call `CreateNotification` internally; browsers use gateway HTTP only.

## Ports

| | Host (compose) | Container |
|---|---|---|
| gRPC | 50063 | 50063 |
| Metrics `/health` `/ready` | 9102 | 9102 |
| Postgres | 5470 | 5432 |

Env highlights: `GRPC_PORT`, `METRICS_PORT`, `DB_HOST`, `DB_NAME=eventhorizon_notification`, `NATS_URL` (optional ingest).

## gRPC (`NotificationService`)

- `ListNotifications` — paginated inbox for `user_id`
- `MarkRead` — idempotent read marker

## HTTP (via gateway)

- `GET /api/v1/notifications?limit=&offset=` — own inbox (Bearer)
- `POST /api/v1/notifications/:id/read`

## Run locally

```bash
cd services/notification
# Postgres + NATS from compose, or point env at localhost ports above.
go run ./cmd/main.go
```

## Cluster rebuild

```bash
cd ~/event_horizon/services/notification
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o notification-service ./cmd/main.go
cd ~/event_horizon
docker build -f Dockerfile.notification.bin -t eastwesser/notification:latest .
docker compose --env-file .env -f deployments/docker-compose.cluster.yml up -d postgres-notification notification
```

## Tests

```bash
cd services/notification
go test ./...
```