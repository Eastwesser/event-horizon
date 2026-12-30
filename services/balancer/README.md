# Balancer

Least-connections HTTP load balancer in front of the three Gateway instances.

## Ports

| Who connects | Target | Notes |
|--------------|--------|--------|
| Browser / curl (public API) | `http://localhost:8079` | `balancer` service (`BALANCER_ADDR`, default `:8079`) |
| Balancer → Gateway (Docker network) | `http://gateway:8080`, `gateway-2:8080`, `gateway-3:8080` | Container listen port is **8080** (`PORT=8080` on each gateway) |
| Host → single gateway (debug) | `8081`, `8082`, `8083` | Compose maps `8081:8080`, `8082:8080`, `8083:8080` |

Defaults in `internal/app/app.go`:

- `BALANCER_BACKEND_1=http://gateway:8080`
- `BALANCER_BACKEND_2=http://gateway-2:8080`
- `BALANCER_BACKEND_3=http://gateway-3:8080`

**8080 vs 8081–8083:** `8081–8083` are **host** ports for direct gateway access. Inside the compose network the balancer must use **8080** on each gateway hostname. README diagrams that show `Gateway ×3 :8081–8083` refer to the host side, not to `BALANCER_BACKEND_*`.

Metrics: `METRICS_ADDR` default `:9098` (`/metrics`, `/health`, `/ready`).

**Retry:** on **5xx** from a gateway backend, tries up to **3** other backends (least-conn, `getLeastConnBackendExcluding`). Request bodies are buffered for safe POST retries.

## Local rebuild

```bash
cd ~/event_horizon/services/balancer
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o balancer-service ./cmd/main.go
cd ~/event_horizon
docker build -f Dockerfile.balancer.bin -t eastwesser/balancer:latest .
docker compose --env-file .env -f deployments/docker-compose.cluster.yml up -d balancer
```

## Tests

```bash
cd services/balancer
go test -mod=vendor ./internal/balancer/...
```