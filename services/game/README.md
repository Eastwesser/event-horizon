# Game service

Move validation and persistence for mini-games (`SubmitScore`, per-game rules).

## Role

Anti-cheat-lite validation per game id, writes player bests to Postgres, emits `score.updated` for Profile/Leaderboard pipelines. Submit rate/dup guards use `redis-game` (`REDIS_ADDR`, default `localhost:6380`) and fail open if Redis is down.

## Ports

| | Host (compose) | Container |
|---|---|---|
| gRPC | 50052 | 50052 |
| Metrics `/health` `/ready` | 9092 | 9092 |
| Postgres | 5461 | 5432 |
| Redis (`redis-game`) | 6380 | 6379 |

## HTTP (via gateway)

- `POST /api/v1/game/submit`
- `GET /api/v1/leaderboard` (delegates to Leaderboard gRPC)

## Run locally

```bash
cd services/game
go run ./cmd/main.go
```

---

```text
services/game/
├── cmd/main.go
├── games/
│   └── hexagons/
│       ├── board.go          # логика доски
│       ├── validator.go      # валидация ходов
│       └── generator.go      # генерация начального состояния
├── internal/
│   ├── config/config.go
│   ├── repository/
│   │   └── game_repo.go      # PostgreSQL для рекордов игроков
│   ├── validator/
│   │   └── move_validator.go
│   ├── service/
│   │   └── game_service.go
│   └── handler/
│       └── grpc_handler.go
├── proto/
│   ├── game.proto
│   ├── game.pb.go
│   └── game_grpc.pb.go
└── go.mod
```

# 1. Проверить, что сервис доступен
grpcurl -plaintext localhost:50052 list
# Должно быть: game.GameService

# 2. Проверить методы
grpcurl -plaintext localhost:50052 list game.GameService
# Должно быть: GetGameInfo, SubmitScore

# 3. Получить информацию об игре
grpcurl -plaintext -d '{"game_id":"hexagon"}' \
  localhost:50052 game.GameService/GetGameInfo

# 4. Отправить рекорд (валидация пока заглушка)
grpcurl -plaintext -d '{
  "user_id": "user-001",
  "game_id": "hexagon",
  "level": 3,
  "score": 250,
  "seed": "test_seed_123",
  "moves": []
}' localhost:50052 game.GameService/SubmitScore

# 5. Success
grpcurl -plaintext -d '{
  "user_id": "user-001",
  "game_id": "hexagon",
  "level": 3,
  "score": 250,
  "seed": "test_seed_123",
  "moves": [
    {
      "fromX": 0, "fromY": 0,
      "toX": 1, "toY": 1,
      "timestamp": 1000
    }
  ]
}' localhost:50052 game.GameService/SubmitScore
{
  "success": true,
  "newHighscore": 250,
  "message": "score submitted successfully",
  "lampsEarned": 10,
  "ticketsEarned": 2
}


## UPD INFO 3rd of July, 2026:

```bash
cd ~/event_horizon/services/game
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o game-service ./cmd/main.go
cd ~/event_horizon
docker build -f Dockerfile.game.bin -t eastwesser/game:latest .
docker-compose -f deployments/docker-compose.cluster.yml up -d game
```
