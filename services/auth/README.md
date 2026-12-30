# Auth service

Registration, login, JWT access/refresh (Redis sessions), roles (`user` | `author` | `admin`), bcrypt cost 12.

## Quick reference

| | Host (compose) | Container |
|---|---|---|
| gRPC | 50051 | 50051 |
| Metrics `/health` `/ready` | 9091 | 9091 |
| Postgres | 5460 | 5432 |
| Redis | 6379 | 6379 |

**HTTP (via gateway):** `POST /api/v1/auth/register|login|refresh|logout`, `GET /api/v1/auth/whoami`, `POST /api/v1/auth/update-role` (admin).

```bash
cd services/auth && go run ./cmd/main.go
```

---

```text
services/auth/
├── cmd/
│   └── main.go                 # точка входа
├── internal/
│   ├── config/
│   │   └── config.go           # конфигурация (порты, БД, JWT секрет)
│   ├── repository/
│   │   └── user_repo.go        # работа с PostgreSQL
│   ├── service/
│   │   └── auth_service.go     # бизнес-логика
│   └── handler/
│       └── grpc_handler.go     # gRPC хендлер
├── proto/
│   └── auth.proto              # gRPC контракт
├── Dockerfile
├── go.mod
├── go.sum
└── README.md
```

# CREATE GRPC FILES:
```bash
cd services/auth
protoc --go_out=. --go_opt=paths=source_relative \
       --go-grpc_out=. --go-grpc_opt=paths=source_relative \
       proto/auth.proto
```

# COMPILE:
```bash
go build -o auth-service ./cmd/main.go
```

# RECOMPILE ^^
```bash
cd ~/event_horizon/services/auth
go build -o auth-service ./cmd/main.go
./auth-service
```

# AUTH TEST SITE:
```bash
# 1. Регистрация нового пользователя
grpcurl -plaintext -d '{"email":"bob@example.com","password":"secret123"}' \
  localhost:50051 auth.AuthService/Register

# 2. Попробовать зарегистрировать того же (должна быть ошибка)
grpcurl -plaintext -d '{"email":"bob@example.com","password":"secret123"}' \
  localhost:50051 auth.AuthService/Register

# 3. Логин
grpcurl -plaintext -d '{"email":"bob@example.com","password":"secret123"}' \
  localhost:50051 auth.AuthService/Login
```

# FINAL:

ГОТОВО! Auth сервис работает как часы!

```text
✅ Регистрация — работает
✅ Защита от дубликатов — работает (user already exists)
✅ Логин — работает, JWT выдаётся
✅ Валидация паролей — работает

Компонент	              Статус
gRPC сервер	            ✅ слушает :50051
PostgreSQL подключение	✅ через pgxpool
Хэширование паролей	    ✅ bcrypt
JWT генерация	          ✅ HS256
User repository	        ✅ CRUD операции
Reflection API	        ✅ включил
```

## UPD INFO 3rd of July, 2026:
```bash
cd ~/event_horizon/services/auth
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o auth-service ./cmd/main.go
cd ~/event_horizon
docker build -f Dockerfile.auth.bin -t eastwesser/auth:latest .
docker-compose -f deployments/docker-compose.cluster.yml up -d auth
```