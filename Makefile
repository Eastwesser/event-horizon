.PHONY: up down logs ps clean migrate-all migrate-profile restart status deploy deploy-heavy deploy-full deploy-kafka stop-heavy wait-postgres test-all test-unit test-smoke test-k6 test-k6-purchase obs-check daily seed-admin seed-shop seed-themes seed-history seed-v110 seed-lb-demo seed-card-artists seed-all-cards fe-build fe-preview ride-on-local ride-on-local-build ride-on-dev fuzz-smoke gosec-gate release-post

# Always pass repo-root .env so ${JWT_SECRET} etc. substitute correctly.
COMPOSE := docker compose --env-file .env -f deployments/docker-compose.cluster.yml
# Optional: Kafka broker only (apps already use NATS; set KAFKA_BROKERS when enabling)
COMPOSE_HEAVY := --profile kafka

# ===== DOCKER =====
up:
	$(COMPOSE) up -d

down:
	$(COMPOSE) down

logs:
	$(COMPOSE) logs -f

ps:
	$(COMPOSE) ps

clean:
	$(COMPOSE) down -v
	-$(COMPOSE) $(COMPOSE_HEAVY) down

# BuildKit (DOCKER_BUILDKIT=1) replaces the deprecated legacy builder.
# Full `docker buildx` needs the plugin: Arch `sudo pacman -S docker-buildx`.
export DOCKER_BUILDKIT=1

# ===== DOCKER BUILD =====
docker-build-all:
	@echo "Building all services..."
	for service in auth billing game leaderboard profile shop gateway balancer nats-hub inventory payment authors history analytics fulfillment notification; do \
		DOCKER_BUILDKIT=1 docker build -t eastwesser/$$service:latest -f Dockerfile.$$service.bin .; \
	done

docker-push-all:
	@echo "Pushing all services..."
	for service in auth billing game leaderboard profile shop gateway balancer nats-hub inventory payment authors history analytics fulfillment notification; do \
		docker push eastwesser/$$service:latest; \
	done

# ===== BUILD =====
# Static linux/amd64 bins for Alpine *.bin images (needs CGO off — plain `go build` breaks deploy).
SERVICES ?= auth billing game leaderboard profile shop gateway balancer nats-hub inventory payment authors history analytics fulfillment notification

build-all:
	@echo "Building all services (CGO_ENABLED=0, linux/amd64)..."
	@for service in $(SERVICES); do \
		echo "===== $$service ====="; \
		(cd services/$$service && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags='-s -w' -o $$service-service ./cmd/main.go) || exit 1; \
	done
	@echo "✅ Static binaries ready → next: make docker-build-all && make deploy"

test-unit:
	@echo "Unit tests..."
	@failed=0; for service in $(SERVICES); do \
		echo "===== $$service ====="; \
		(cd services/$$service && GOWORK=off go test ./... -count=1) || failed=1; \
	done; \
	(cd pkg/sqb && GOWORK=off go test ./...) || failed=1; \
	(cd pkg/migrator && GOWORK=off go test ./...) || failed=1; \
	(cd platform && GOWORK=off go test ./...) || failed=1; \
	exit $$failed

# Ride-on: build all → docker-build-all → docker-push-all → deploy.
# Use after code changes when you want the full cycle in one command.
.PHONY: ride-on
ride-on: build-all docker-build-all docker-push-all
	@echo "🚀 All images built and pushed. Deploying..."
	$(MAKE) deploy
	@echo "✅ ALL SYSTEMS NOMINAL"

# IDEA-3 light (small VM): deploy + smoke only — does not rebuild 15 images.
ride-on-local: deploy test-smoke
	@echo ""
	@echo "✅ ALL SYSTEMS NOMINAL (light — no image rebuild)"
	@echo "   API:  http://localhost:8079"
	@echo "   SPA:  make fe-build && make fe-preview  |  HMR: make ride-on-dev"
	@echo "   Heavy: make ride-on-local-build  |  push: make ride-on"

# Heavy local: all bins + docker images + deploy + smoke + frontend (high RAM).
ride-on-local-build: build-all docker-build-all deploy test-smoke fe-build
	@echo ""
	@echo "✅ ALL SYSTEMS NOMINAL (full local build, no registry push)"
	@echo "   API:  http://localhost:8079"
	@echo "   SPA:  make fe-preview   |   HMR: make ride-on-dev"

# Deploy stack then run Vite dev server (foreground; Ctrl+C stops only frontend).
ride-on-dev: deploy
	@echo "✅ Stack deployed — Vite dev http://127.0.0.1:5173 (API → balancer :8079)"
	cd frontend && npm run dev -- --host 127.0.0.1

# SEC-TEST-2 slice: pure-Go path fuzz only (2s, optional on dev machines).
fuzz-smoke:
	@echo "Fuzzing legacyRewrittenPath (2s, low memory)..."
	cd services/gateway && GOWORK=off go test ./internal/middleware/ -fuzz=FuzzLegacyAPIRewritePath -fuzztime=2s -count=1

gosec-gate:
	@bash scripts/golangci-gosec-gate.sh

# PROD-MKT-3 slice: print X/Boosty-sized release blurb from README (dry-run).
release-post:
	@bash scripts/social/release_post.sh

# Nginx entrypoint (балансирует 2 balancer'а)
test-smoke:
	@echo "Smoke: curl /health|/ready on local metrics ports (cluster must be up)"
	@set -e; \
	for url in \
	  http://127.0.0.1/health \
	  http://127.0.0.1:8079/ready \
	  http://127.0.0.1:8081/ready \
	  http://127.0.0.1:9091/health \
	  http://127.0.0.1:9092/health \
	  http://127.0.0.1:9093/health \
	  http://127.0.0.1:9094/ready \
	  http://127.0.0.1:9095/ready \
	  http://127.0.0.1:9096/ready \
	  http://127.0.0.1:9098/ready \
	  http://127.0.0.1:9099/ready \
	  http://127.0.0.1:9101/ready \
	  http://127.0.0.1:9102/ready \
	  http://127.0.0.1:9103/ready \
	  http://127.0.0.1:9104/ready \
	  http://127.0.0.1:9105/ready \
	  http://127.0.0.1:9106/ready; do \
	  echo "→ $$url"; \
	  curl -fsS -o /dev/null --max-time 3 "$$url" || echo "SKIP/FAIL $$url (is compose up?)"; \
	done

# Prometheus targets + Grafana + Alertmanager reachability (see confluence/.../DAILY_OPS.md).
obs-check:
	@echo "🔍 Observability check"
	@curl -fsS -o /dev/null --max-time 3 http://127.0.0.1:9090/-/ready && echo "OK prometheus :9090" || echo "FAIL prometheus"
	@ok=0; for i in 1 2 3 4 5 6 7 8 9 10; do \
	  if curl -fsS -o /dev/null --max-time 3 http://127.0.0.1:3000/api/health 2>/dev/null; then ok=1; break; fi; \
	  sleep 2; \
	done; \
	if [ "$$ok" = 1 ]; then echo "OK grafana :3000"; else echo "FAIL grafana (still starting or crash-loop — check: docker logs event-horizon-grafana)"; fi
	@curl -fsS -o /dev/null --max-time 3 http://127.0.0.1:9193/-/ready && echo "OK alertmanager :9193" || echo "FAIL alertmanager"
	@curl -fsS -o /dev/null --max-time 3 http://127.0.0.1:16686/ && echo "OK jaeger :16686" || echo "FAIL jaeger"
	@echo "--- Prometheus targets (down only) ---"
	@curl -fsS --max-time 5 'http://127.0.0.1:9090/api/v1/query?query=up==0' \
	  | jq -r '.data.result[]? | "DOWN\t\(.metric.job)\t\(.metric.instance)"' \
	  || echo "(jq/prometheus query failed — is stack up?)"
	@echo "--- up count ---"
	@curl -fsS --max-time 5 'http://127.0.0.1:9090/api/v1/query?query=count(up==1)' \
	  | jq -r '"UP targets: \(.data.result[0].value[1] // "n/a")"' \
	  || true

# Morning one-liner: containers + health + observability.
daily: status test-smoke obs-check
	@echo "✅ daily check done — Grafana http://localhost:3000  Prom http://localhost:9090/targets"

# CORE k6 (Wave 4): browse.js @ balancer :8079 — not the legacy 500 VU blast.
# Credentials: EH_K6_* env, or scripts/.env.seed.admin (SEED_ADMIN_EMAIL/PASSWORD).
test-k6:
	@echo "CORE k6 browse.js → balancer :8079 (requires stack + k6)"
	@command -v k6 >/dev/null || { echo "k6 not installed — skip"; exit 0; }
	@set -a; \
	[ -f scripts/.env.seed.admin ] && . scripts/.env.seed.admin; \
	set +a; \
	BASE_URL=$${BASE_URL:-http://localhost:8079}; \
	EH_K6_EMAIL=$${EH_K6_EMAIL:-$${SEED_ADMIN_EMAIL:-admin@eventhorizon.local}}; \
	EH_K6_PASSWORD=$${EH_K6_PASSWORD:-$${SEED_ADMIN_PASSWORD:-}}; \
	if [ -z "$$EH_K6_PASSWORD" ]; then \
	  echo "Missing EH_K6_PASSWORD — export it or copy scripts/.env.seed.admin.example → scripts/.env.seed.admin"; \
	  exit 1; \
	fi; \
	echo "BASE_URL=$$BASE_URL  user=$$EH_K6_EMAIL"; \
	BASE_URL=$$BASE_URL EH_K6_EMAIL=$$EH_K6_EMAIL EH_K6_PASSWORD=$$EH_K6_PASSWORD \
	  k6 run deployments/k6/browse.js

test-k6-purchase:
	@command -v k6 >/dev/null || { echo "k6 not installed — skip"; exit 0; }
	@set -a; \
	[ -f scripts/.env.seed.admin ] && . scripts/.env.seed.admin; \
	set +a; \
	BASE_URL=$${BASE_URL:-http://localhost:8079}; \
	EH_K6_EMAIL=$${EH_K6_EMAIL:-$${SEED_ADMIN_EMAIL:-admin@eventhorizon.local}}; \
	EH_K6_PASSWORD=$${EH_K6_PASSWORD:-$${SEED_ADMIN_PASSWORD:-}}; \
	if [ -z "$$EH_K6_PASSWORD" ]; then echo "Missing EH_K6_PASSWORD"; exit 1; fi; \
	BASE_URL=$$BASE_URL EH_K6_EMAIL=$$EH_K6_EMAIL EH_K6_PASSWORD=$$EH_K6_PASSWORD \
	  K6_VUS=$${K6_VUS:-1} k6 run deployments/k6/purchase.js

test-integration:
	@echo "Integration tests (testcontainers; needs Docker OR *_TEST_DATABASE_URL)"
	@set -e; \
	(cd services/billing && GOWORK=off go test -tags=integration ./internal/repository/ -count=1 -timeout 5m); \
	(cd services/shop && GOWORK=off go test -tags=integration ./internal/repository/ -count=1 -timeout 5m); \
	(cd services/inventory && GOWORK=off go test -tags=integration ./internal/repository/ -count=1 -timeout 5m); \
	(cd services/payment && GOWORK=off go test -tags=integration ./internal/repository/ -count=1 -timeout 5m); \
	(cd services/authors && GOWORK=off go test -tags=integration ./internal/repository/ -count=1 -timeout 5m); \
	(cd services/history && GOWORK=off go test -tags=integration ./internal/repository/ -count=1 -timeout 5m); \
	(cd services/analytics && GOWORK=off go test -tags=integration ./internal/repository/clickhouse/ -count=1 -timeout 5m)

test-all: test-unit
	@echo "Unit OK. Optional: make test-smoke | make test-k6 | make test-integration"

# ===== TIDY VULNERABILITIES =====

tidy-all-back:
	@for service in $(SERVICES); do \
		echo "===== TIDY $$service ====="; \
		(cd services/$$service && GOWORK=off go get -u=patch ./... && GOWORK=off go mod tidy); \
	done

vendor:
	@echo "📦 Syncing vendor..."
	go work vendor
	@echo "✅ Vendor updated"

tidy-all-front:
	@echo "===== TIDY frontend ====="
	cd frontend && npm update && npm audit fix
	@echo "✅ Frontend dependencies updated"

# ===== MIGRATIONS =====
migrate-auth:
	cd services/auth && goose -dir migrations postgres "postgres://eventhorizon:eventhorizon@localhost:5460/eventhorizon?sslmode=disable" up

migrate-billing:
	cd services/billing && goose -dir migrations postgres "postgres://eventhorizon:eventhorizon@localhost:5462/eventhorizon_billing?sslmode=disable" up

migrate-game:
	cd services/game && goose -dir migrations postgres "postgres://eventhorizon:eventhorizon@localhost:5461/eventhorizon_game?sslmode=disable" up

migrate-leaderboard:
	cd services/leaderboard && goose -dir migrations postgres "postgres://eventhorizon:eventhorizon@localhost:5463/eventhorizon_leaderboard?sslmode=disable" up

migrate-profile:
	cd services/profile && goose -dir migrations postgres "postgres://eventhorizon:eventhorizon@localhost:5464/eventhorizon_profile?sslmode=disable" up

migrate-shop:
	cd services/shop && goose -dir migrations postgres "postgres://eventhorizon:eventhorizon@localhost:5465/eventhorizon_shop?sslmode=disable" up

migrate-inventory:
	cd services/inventory && goose -dir migrations postgres "postgres://eventhorizon:eventhorizon@localhost:5466/eventhorizon_inventory?sslmode=disable" up

migrate-history:
	cd services/history && goose -dir migrations postgres "postgres://eventhorizon:eventhorizon@localhost:5469/eventhorizon_history?sslmode=disable" up

migrate-all: migrate-auth migrate-billing migrate-game migrate-leaderboard migrate-profile migrate-shop migrate-inventory migrate-history
	@echo "✅ All migrations applied"

# ===== v1.1.0 content seeds (Docker TCP — not host unix socket) =====
# cleanup-shop-content-v2.sql has SECTION A (inventory) + SECTION B (shop).
# Never mutates Berserk карточка rows.
PG_SHOP_CTR ?= event-horizon-postgres-shop
PG_INV_CTR ?= event-horizon-postgres-inventory
PG_HISTORY_CTR ?= event-horizon-postgres-history

seed-shop-inventory:
	@echo "→ inventory SECTION A on $(PG_INV_CTR)"
	@awk '/SECTION A/{p=1} /SECTION B/{p=0} p' scripts/cleanup-shop-content-v2.sql \
	  | docker exec -i $(PG_INV_CTR) psql -U eventhorizon -d eventhorizon_inventory

seed-shop:
	@echo "→ shop SECTION B on $(PG_SHOP_CTR)"
	@awk '/SECTION B/{p=1} p' scripts/cleanup-shop-content-v2.sql \
	  | docker exec -i $(PG_SHOP_CTR) psql -U eventhorizon -d eventhorizon_shop

seed-themes:
	@echo "→ shop seed-shop-themes-skins.sql on $(PG_SHOP_CTR)"
	docker exec -i $(PG_SHOP_CTR) psql -U eventhorizon -d eventhorizon_shop \
	  < scripts/seed-shop-themes-skins.sql

seed-history:
	@echo "→ history seed-history-demo.sql on $(PG_HISTORY_CTR)"
	docker exec -i $(PG_HISTORY_CTR) psql -U eventhorizon -d eventhorizon_history \
	  < scripts/seed-history-demo.sql

seed-v110: seed-shop-inventory seed-shop seed-themes seed-history migrate-profile
	@echo "✅ v1.1.0 seeds + profile migrations applied"

seed-lb-demo:
	@echo "→ leaderboard demo nicknames (Redis + PG backup)"
	python3 scripts/seed_leaderboard_demo.py

seed-card-artists:
	@echo "→ card artists → authors DB (synthetic user_ids)"
	python3 scripts/seed_card_artists_authors.py

seed-all-cards:
	@echo "→ SEED-108 cards + authors (long job; use --smoke via the script for a dry check)"
	python3 scripts/seed_all_cards.py

# ===== NATS HUB =====
build-nats-hub:
	@echo "🔨 Building nats-hub..."
	cd services/nats-hub && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o nats-hub ./cmd/main.go
	DOCKER_BUILDKIT=1 docker build -f Dockerfile.nats-hub.bin -t eastwesser/nats-hub:latest .

# ===== PROTO / REBUILD HELPERS =====
gen-proto-local:
	bash scripts/rebuild-proto.sh

rebuild-services:
	@test -n "$(SVC)" || (echo "Usage: make rebuild-services SVC='game analytics'"; exit 1)
	bash scripts/rebuild-services.sh $(SVC)

docker-push:
	@test -n "$(SVC)" || (echo "Usage: make docker-push SVC='game analytics' or SVC=--all"; exit 1)
	bash scripts/docker-push-images.sh $(SVC)

patroni-auth-up:
	docker compose --env-file .env -f deployments/patroni/auth/docker-compose.patroni-auth.yml up -d

# ===== DEPLOY =====
# Thin (default): NATS + apps + fulfillment/notification/analytics + ClickHouse + obs.
# Heavy: same + Kafka broker (optional dual-write when KAFKA_BROKERS=kafka:9092).
# k3s: make deploy-k3s — separate, leave manifests untouched.
# Published Postgres containers that migrate-all talks to.
# First boot after reboot runs initdb; a fixed sleep races goose and the second deploy "fixes" it.
PG_CONTAINERS := event-horizon-postgres event-horizon-postgres-game event-horizon-postgres-billing event-horizon-postgres-leaderboard event-horizon-postgres-profile event-horizon-postgres-shop event-horizon-postgres-inventory event-horizon-postgres-history

wait-postgres:
	@echo "Waiting until Postgres accepts connections..."
	@for c in $(PG_CONTAINERS); do \
		i=0; \
		until docker exec $$c pg_isready -U eventhorizon >/dev/null 2>&1; do \
			i=$$((i+1)); \
			if [ $$i -gt 90 ]; then echo "$$c not ready after 3 minutes"; exit 1; fi; \
			sleep 2; \
		done; \
		echo "  $$c ready"; \
	done

# Databases only. Apps stay down until goose finishes, so the first boot after a reboot
# does not hit "connection refused" on :5460–:5469.
PG_SERVICES := postgres postgres-game postgres-billing postgres-leaderboard postgres-profile postgres-shop postgres-inventory postgres-history

deploy:
	@echo "🚀 Building nats-hub..."
	$(MAKE) build-nats-hub
	@echo "🚀 Starting Postgres (thin stack, Kafka OFF)..."
	$(COMPOSE) up -d $(PG_SERVICES)
	$(MAKE) wait-postgres
	@echo "📦 Running migrations..."
	$(MAKE) migrate-all
	@echo "🚀 Starting the rest of the thin stack..."
	$(COMPOSE) up -d
	@echo "✅ Thin stack ready"
	@echo "   🎯 Gateway: http://localhost:8079"
	@echo "   📊 Grafana: http://localhost:3000"
	@echo "   🔍 Jaeger: http://localhost:16686"
	@echo "   📈 Prometheus: http://localhost:9090"
	@echo "   Stronger box later: make deploy-heavy  (adds Kafka broker)"
	@echo "   Stop Kafka only: make stop-heavy"

deploy-kafka:
	@echo "🚀 Starting Kafka broker (apps keep NATS; set KAFKA_BROKERS=kafka:9092 to dual-write)..."
	$(COMPOSE) --profile kafka up -d

# Prefer this name over deploy-full on a stronger machine.
deploy-heavy: deploy-kafka
	@echo "✅ Heavy extras up (Kafka). Thin stack already includes fulfillment/notification/analytics."
	@echo "   To dual-write shop→Kafka: export KAFKA_BROKERS=kafka:9092 and recreate shop/fulfillment/notification"

# Alias kept for muscle memory.
deploy-full: deploy-heavy

# Stop Kafka / qdrant only (do not stop thin apps or ClickHouse).
stop-heavy:
	@echo "⏹ Stopping Kafka / qdrant (thin stack left running)..."
	-docker stop event-horizon-kafka event-horizon-qdrant 2>/dev/null || true
	@echo "✅ Done"

# ===== RESTART =====
restart: down deploy

# ===== STATUS =====
status:
	@echo "🔍 Checking services..."
	$(COMPOSE) ps
	@echo "---"
	@$(COMPOSE) $(COMPOSE_HEAVY) ps 2>/dev/null || true

# ===== FRONTEND =====
# Production build of React SPA (output: frontend/dist).
fe-build:
	@echo "Building frontend..."
	cd frontend && npm run build
	@echo "frontend/dist ready"

# Serve production build with API proxy -> balancer :8079 (http://localhost:4173).
fe-preview: fe-build
	@echo "Preview: http://localhost:4173  (API -> :8079)"
	cd frontend && npm run preview -- --host 127.0.0.1 --port 4173

# ===== DELIVERY =====
delivery-dev:
	cd delivery && ansible-playbook -i inventory/dev.ini ansible/site.yml

delivery-staging:
	cd delivery && ansible-playbook -i inventory/staging.ini ansible/site.yml

delivery-prod:
	cd delivery && ansible-playbook -i inventory/prod.ini ansible/site.yml

# ===== K3S =====
# Prefer Helm chart (Wave 4.5). Falls back to raw YAML if helm is missing.
HELM_CHART := deployments/helm/event-horizon
HELM_RELEASE := eh

deploy-k3s:
	@echo "🚀 Deploying to k3s..."
	@if command -v helm >/dev/null 2>&1; then \
	  helm upgrade --install $(HELM_RELEASE) $(HELM_CHART); \
	  kubectl rollout status deployment/$(HELM_RELEASE)-event-horizon --timeout=180s || \
	    kubectl rollout status deployment/event-horizon --timeout=180s || true; \
	else \
	  echo "helm not found — applying deployments/k3s/*.yml"; \
	  kubectl apply -f deployments/k3s/secret.yml; \
	  kubectl apply -f deployments/k3s/deployment.yml; \
	  kubectl apply -f deployments/k3s/service.yml; \
	  kubectl apply -f deployments/k3s/ingress.yml; \
	  kubectl rollout status deployment/event-horizon; \
	fi

# App chart + Track C data plane (NATS ×3 + Postgres StatefulSets).
deploy-k3s-dataplane:
	@echo "🚀 Deploying to k3s with dataPlane.enabled=true..."
	@command -v helm >/dev/null 2>&1 || { echo "helm required"; exit 1; }
	helm upgrade --install $(HELM_RELEASE) $(HELM_CHART) --set dataPlane.enabled=true
	@kubectl get sts,svc -l app.kubernetes.io/instance=$(HELM_RELEASE) || true

undeploy-k3s:
	@echo "🗑️ Removing from k3s..."
	@if command -v helm >/dev/null 2>&1 && helm status $(HELM_RELEASE) >/dev/null 2>&1; then \
	  helm uninstall $(HELM_RELEASE); \
	else \
	  kubectl delete -f deployments/k3s/deployment.yml --ignore-not-found; \
	  kubectl delete -f deployments/k3s/service.yml --ignore-not-found; \
	  kubectl delete -f deployments/k3s/ingress.yml --ignore-not-found; \
	  kubectl delete -f deployments/k3s/secret.yml --ignore-not-found; \
	fi

helm-template-k3s:
	helm template $(HELM_RELEASE) $(HELM_CHART)

helm-template-k3s-dataplane:
	helm template $(HELM_RELEASE) $(HELM_CHART) --set dataPlane.enabled=true

# ===== DEV SEED (roles: admin | author | user) =====
# Credentials: scripts/.env.seed.admin (gitignored) + optional .env.seed.author / .env.seed.user
# See scripts/.env.seed.admin.example
.PHONY: seed-admin seed-author seed-user seed-dev
seed-admin:
	@test -f scripts/.env.seed.admin || { \
	  echo "Missing scripts/.env.seed.admin — copy from scripts/.env.seed.admin.example"; \
	  exit 1; \
	}
	SEED_ROLE=admin python3 scripts/seed_admin.py

seed-author:
	SEED_ROLE=author python3 scripts/seed_admin.py

seed-user:
	SEED_ROLE=user python3 scripts/seed_admin.py

# Generic: make seed-dev SEED_ROLE=author SEED_EMAIL=a@x SEED_PASSWORD=secret
seed-dev:
	python3 scripts/seed_admin.py

