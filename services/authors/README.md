# Authors service

Public author profiles (linked to auth `user_id`). Inventory stocking stays on Inventory gRPC.

**Terms:** *author* (this service) vs future *vendor* — see confluence `history/2026-12/30.12.2026/VENDORS_AUTHORS_GLOSSARY.md`.

## Role

Author onboarding (applications), verified profiles, and admin approve/reject. Approving an application updates Auth role to `author` (gateway orchestrates).

## Ports

| | Host | Container |
|---|---|---|
| gRPC | 50061 | 50061 |
| Metrics `/health` `/ready` | 9104 | 9104 |
| Postgres | 5468 | 5432 |
| Redis | 6387 | 6379 |

## gRPC (`AuthorsService`)

Profiles: `UpsertProfile`, `GetAuthor`, `ListAuthors`, `GetMyAuthor`  
Applications: `SubmitApplication`, `GetMyApplication`, `ListApplications`, `ApproveApplication`, `RejectApplication`, `RevertApplication`

## HTTP (via gateway)

- `PUT /api/v1/authors/me` — upsert own profile
- `GET /api/v1/authors/:user_id`, `GET /api/v1/authors`
- `POST /api/v1/authors/applications`, `GET /api/v1/authors/applications/me`
- Admin: `GET /api/v1/authors/applications`, `POST .../approve`, `POST .../reject`

## Events

Outbox → NATS `author.upserted`; gateway publishes `author.application.approved` on approve.

## Run locally

```bash
cd services/authors
go run ./cmd/main.go
```

## Cluster rebuild

```bash
cd ~/event_horizon/services/authors
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o authors-service ./cmd/main.go
cd ~/event_horizon
docker build -f Dockerfile.authors.bin -t eastwesser/authors:latest .
docker compose --env-file .env -f deployments/docker-compose.cluster.yml up -d authors
```
