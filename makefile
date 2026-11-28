WEB_DIR = ./web
DOCS_DIR = ./docs-site
API_DIR = .
# The PostgreSQL integration suite exceeds Go's default 10-minute package limit.
GO_TEST_TIMEOUT ?= 30m
DEV_WEB_PORT ?= 5173
DEV_COMPOSE_FILE = docker-compose.dev.yml
DEV_POSTGRES_SERVICE = postgres
DEV_API_SERVICE = new-api
DEV_POSTGRES_DB = new-api
DEV_POSTGRES_USER = root
ROOT_GO_TEST_PACKAGES = ./common/... ./setting/... ./pkg/... ./logger/... ./i18n/... ./dto/... ./types/... ./constant/... ./relay/... ./middleware/... ./router/... ./service/... ./controller/... ./model/... ./plugins/...

.PHONY: all build-web build-docs build-all-web check check-docs check-plugins start-api dev dev-api dev-api-rebuild dev-web reset-setup test test-go test-web

all: build-all-web start-api

build-web:
	@echo "Building web frontend..."
	@cd $(WEB_DIR) && bun install --frozen-lockfile
	@$(MAKE) check-plugins
	@cd $(WEB_DIR) && DISABLE_ESLINT_PLUGIN='true' VITE_REACT_APP_VERSION=$$(cat ../VERSION) bun run build

build-docs:
	@echo "Building VitePress docs site..."
	@cd $(DOCS_DIR) && bun install --frozen-lockfile
	@cd $(DOCS_DIR) && VITEPRESS_BASE=/docs/ VITEPRESS_OUT=../dist bun run build

build-all-web: build-web build-docs

check-plugins:
	@cd $(WEB_DIR) && bun run lint:plugins
	@cd $(WEB_DIR) && bun run format:plugins:check

# 文档路径引用严格检查（scripts/adty/doc-refs.mjs）
check-docs:
	@node scripts/adty/doc-refs.mjs --strict

# 聚合检查：插件 lint 与文档引用检查
check: check-plugins check-docs

start-api:
	@echo "Starting api dev server..."
	@cd $(API_DIR) && go run main.go &

dev-api:
	@echo "Starting api services (docker)..."
	@docker compose -f $(DEV_COMPOSE_FILE) up -d

dev-api-rebuild:
	@echo "Rebuilding and starting api service (docker)..."
	@docker compose -f $(DEV_COMPOSE_FILE) up -d --build $(DEV_API_SERVICE)

dev-web:
	@echo "Starting web frontend dev server..."
	@echo "Web frontend: http://localhost:$(DEV_WEB_PORT)"
	@cd $(WEB_DIR) && bun install
	@cd $(WEB_DIR) && bun run dev -- --host 0.0.0.0 --port $(DEV_WEB_PORT)

dev: dev-api dev-web

test-go:
	@echo "Testing root Go module (including pkg/tokenkit)..."
	@GOWORK=off go test -timeout=$(GO_TEST_TIMEOUT) -count=1 $(ROOT_GO_TEST_PACKAGES)
	@echo "Testing relaykit Go module..."
	@cd relaykit && GOWORK=off go test -timeout=$(GO_TEST_TIMEOUT) -count=1 ./...

test-web:
	@echo "Testing web frontend (Vitest)..."
	@cd $(WEB_DIR) && bun --bun vitest run

test: test-go test-web

reset-setup:
	@echo "Resetting local setup wizard state (PostgreSQL dev stack)..."
	@if docker compose -f $(DEV_COMPOSE_FILE) ps --services --status running | grep -qx "$(DEV_POSTGRES_SERVICE)"; then \
		echo "Detected running docker dev PostgreSQL. Removing setup record and root users..."; \
		docker compose -f $(DEV_COMPOSE_FILE) exec -T $(DEV_POSTGRES_SERVICE) \
			psql -U $(DEV_POSTGRES_USER) -d $(DEV_POSTGRES_DB) \
			-c 'DELETE FROM setups;' \
			-c 'DELETE FROM users WHERE role = 100;' \
			-c "DELETE FROM options WHERE key IN ('SelfUseModeEnabled', 'DemoSiteEnabled');"; \
		echo "Restarting docker dev api so setup status is recalculated..."; \
		docker compose -f $(DEV_COMPOSE_FILE) restart $(DEV_API_SERVICE); \
	else \
		echo "No running docker dev PostgreSQL found."; \
		echo "Start the PostgreSQL 18 dev stack first with 'make dev-api'."; \
		exit 1; \
	fi
