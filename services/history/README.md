# History service

Append-only platform event trail with retention purge (~30 days).

## Role

Central audit/activity feed for players and admins. Workers ingest NATS subjects into Postgres; reads are paginated gRPC.

## Ports

| | Host | Container |
|---|---|---|
| gRPC | 50062 | 50062 |
| Metrics `/health` `/ready` | 9105 | 9105 |
| Postgres | 5469 | 5432 |

## Ingest (NATS JetStream)

`payment.completed`, `author.upserted`, `shop.purchased`, `score.updated`, `user.registered`

## gRPC

`ListEvents` — filter by `user_id`, `event_type`, pagination (gateway enforces per-user limits).

## HTTP (via gateway)

- `GET /api/v1/history?event_type=&limit=&offset=` — own events (auth)
- `GET /api/v1/admin/history?user_id=` — admin inspect (admin role)

## Env

- `RETENTION_DAYS=30`

## Run locally

```bash
cd services/history
go run ./cmd/main.go
```

## Cluster rebuild

```bash
cd ~/event_horizon/services/history
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o history-service ./cmd/main.go
cd ~/event_horizon
docker build -f Dockerfile.history.bin -t eastwesser/history:latest .
docker compose --env-file .env -f deployments/docker-compose.cluster.yml up -d history
```
