.PHONY: build build-checkout build-web run-api run-worker run-checkout migrate db-bootstrap openapi-check test test-unit test-web test-checkout test-integration test-integration-clean test-e2e test-hosted-checkout-dormant test-hosted-checkout-synthetic test-hosted-checkout-daybook-subscriptions test-hosted-checkout-daybook-all-paid test-hosted-checkout-emission-pause test-hosted-checkout-web-rollback hosted-checkout-dormant-deployment-contracts hosted-checkout-rollout-profile-contracts hosted-checkout-final-acceptance-contracts test-performance test-clean quality fmt sqlc razorpay-quality razorpay-quality-contracts razorpay-production-contracts razorpay-completion-contracts razorpay-test-policy razorpay-security-scan

INTEGRATION_DB_PORT ?= 5434
export INTEGRATION_DB_PORT
INTEGRATION_COMPOSE := docker compose -f deploy/compose.test.yml -f deploy/compose.integration.yml -p billmesh-integration
INTEGRATION_DATABASE_URL ?= postgres://billmesh:testpassword@127.0.0.1:$(INTEGRATION_DB_PORT)/billmesh_integration?sslmode=disable&search_path=billmesh
INTEGRATION_RESTORE_DATABASE_URL ?= postgres://billmesh:testpassword@127.0.0.1:$(INTEGRATION_DB_PORT)/billmesh_restore?sslmode=disable&search_path=billmesh
E2E_COMPOSE := docker compose -f deploy/compose.test.yml -p billmesh-test
DORMANT_COMPOSE := docker compose --env-file deploy/hosted-checkout/rollout/00-dormant.env -f deploy/compose.test.yml -f deploy/compose.hosted-checkout-dormant.yml -p billmesh-dormant
SYNTHETIC_COMPOSE := docker compose --env-file deploy/hosted-checkout/rollout/10-internal-synthetic.env -f deploy/compose.test.yml -f deploy/compose.hosted-checkout-synthetic.yml -p billmesh-synthetic
DAYBOOK_SUBSCRIPTIONS_COMPOSE := docker compose --env-file deploy/hosted-checkout/rollout/20-daybook-development-subscriptions.env -f deploy/compose.test.yml -f deploy/compose.hosted-checkout-daybook-subscriptions.yml -p billmesh-daybook-subscriptions
DAYBOOK_ALL_PAID_COMPOSE := docker compose --env-file deploy/hosted-checkout/rollout/30-daybook-development-all-paid.env -f deploy/compose.test.yml -f deploy/compose.hosted-checkout-daybook-all-paid.yml -p billmesh-daybook-all-paid
EMISSION_ACTIVE_COMPOSE := docker compose --env-file deploy/hosted-checkout/rollout/30-daybook-development-all-paid.env -f deploy/compose.test.yml -f deploy/compose.hosted-checkout-emission-pause.yml -p billmesh-emission-pause
EMISSION_DRAIN_COMPOSE := docker compose --env-file deploy/hosted-checkout/rollout/rollback-pause.env -f deploy/compose.test.yml -f deploy/compose.hosted-checkout-emission-pause.yml -f deploy/compose.hosted-checkout-emission-pause-drain.yml -p billmesh-emission-pause
WEB_ROLLBACK_ACTIVE_COMPOSE := docker compose --env-file deploy/hosted-checkout/rollout/30-daybook-development-all-paid.env -f deploy/compose.test.yml -f deploy/compose.hosted-checkout-web-rollback.yml -p billmesh-web-rollback
WEB_ROLLBACK_DRAIN_COMPOSE := docker compose --env-file deploy/hosted-checkout/rollout/30-daybook-development-all-paid.env -f deploy/compose.test.yml -f deploy/compose.hosted-checkout-web-rollback.yml -f deploy/compose.hosted-checkout-web-rollback-drain.yml -p billmesh-web-rollback
PERFORMANCE_COMPOSE := docker compose -f deploy/compose.test.yml -p billmesh-performance

build:
	go build -o billmesh ./cmd/billmesh

build-checkout:
	pnpm --dir web exec nx build checkout --configuration production

build-web:
	pnpm --dir web run build

run-api:
	go run ./cmd/billmesh api

run-checkout:
	pnpm --dir web run start:checkout

run-worker:
	go run ./cmd/billmesh worker

migrate:
	go run ./cmd/billmesh migrate up

db-bootstrap:
	./scripts/bootstrap-database.sh

openapi-check:
	go test ./api

test: test-unit

test-web:
	pnpm --dir web run test

test-checkout:
	pnpm --dir web run test:checkout

quality:
	go vet ./...
	test -z "$$(gofmt -l .)"
	pnpm --dir web run check

test-unit:
	@TEST_SUITE_NAME='Unit tests' ./scripts/test-output.sh go test -v -race -coverprofile=coverage.out ./api ./internal/... ./tests/unit/...

test-integration:
	@set -eu; \
	cleanup() { $(INTEGRATION_COMPOSE) down -v --remove-orphans; }; \
	trap cleanup EXIT INT TERM; \
	$(INTEGRATION_COMPOSE) down -v --remove-orphans; \
	$(INTEGRATION_COMPOSE) up -d --wait postgres; \
	DATABASE_URL='$(INTEGRATION_DATABASE_URL)' go run ./cmd/billmesh migrate up; \
	$(INTEGRATION_COMPOSE) exec -T postgres psql -U billmesh -d postgres -v ON_ERROR_STOP=1 -c 'DROP DATABASE IF EXISTS billmesh_restore'; \
	$(INTEGRATION_COMPOSE) exec -T postgres psql -U billmesh -d postgres -v ON_ERROR_STOP=1 -c 'CREATE DATABASE billmesh_restore TEMPLATE billmesh_integration'; \
	DATABASE_URL='$(INTEGRATION_DATABASE_URL)' BILLMESH_RESTORE_DATABASE_URL='$(INTEGRATION_RESTORE_DATABASE_URL)' TEST_SUITE_NAME='Foundation integration tests' ./scripts/test-output.sh go test -p=1 -v -race -count=1 -tags=integration ./tests/integration/foundation; \
	DATABASE_URL='$(INTEGRATION_DATABASE_URL)' BILLMESH_RESTORE_DATABASE_URL='$(INTEGRATION_RESTORE_DATABASE_URL)' TEST_SUITE_NAME='Remaining integration tests' ./scripts/test-output.sh go test -p=1 -v -race -count=1 -tags=integration -skip '^TestFND011' ./tests/integration/...

test-integration-clean:
	$(INTEGRATION_COMPOSE) down -v --remove-orphans

test-e2e:
	@set -eu; \
	cleanup() { $(E2E_COMPOSE) down -v --remove-orphans; }; \
	trap cleanup EXIT INT TERM; \
	$(E2E_COMPOSE) down -v --remove-orphans; \
	if ! $(E2E_COMPOSE) up --build --abort-on-container-exit --exit-code-from e2e e2e; then \
		$(E2E_COMPOSE) logs --no-color api worker; \
		exit 1; \
	fi

test-hosted-checkout-dormant:
	@set -eu; \
	./tools/api/ci/test-razorpay-environment-contracts.sh; \
	cleanup() { $(DORMANT_COMPOSE) down -v --remove-orphans; }; \
	trap cleanup EXIT INT TERM; \
	$(DORMANT_COMPOSE) down -v --remove-orphans; \
	if ! $(DORMANT_COMPOSE) up --build --abort-on-container-exit --exit-code-from e2e e2e; then \
		$(DORMANT_COMPOSE) logs --no-color api worker; \
		exit 1; \
	fi

test-hosted-checkout-synthetic:
	@set -eu; \
	cleanup() { $(SYNTHETIC_COMPOSE) down -v --remove-orphans; }; \
	trap cleanup EXIT INT TERM; \
	$(SYNTHETIC_COMPOSE) down -v --remove-orphans; \
	if ! $(SYNTHETIC_COMPOSE) up --build --abort-on-container-exit --exit-code-from e2e e2e; then \
		$(SYNTHETIC_COMPOSE) logs --no-color api worker mock-external; \
		exit 1; \
	fi

test-hosted-checkout-daybook-subscriptions:
	@set -eu; \
	cleanup() { $(DAYBOOK_SUBSCRIPTIONS_COMPOSE) down -v --remove-orphans; }; \
	trap cleanup EXIT INT TERM; \
	$(DAYBOOK_SUBSCRIPTIONS_COMPOSE) down -v --remove-orphans; \
	if ! $(DAYBOOK_SUBSCRIPTIONS_COMPOSE) up --build --abort-on-container-exit --exit-code-from e2e e2e; then \
		$(DAYBOOK_SUBSCRIPTIONS_COMPOSE) logs --no-color api worker mock-external; \
		exit 1; \
	fi

test-hosted-checkout-daybook-all-paid:
	@set -eu; \
	cleanup() { $(DAYBOOK_ALL_PAID_COMPOSE) down -v --remove-orphans; }; \
	trap cleanup EXIT INT TERM; \
	$(DAYBOOK_ALL_PAID_COMPOSE) down -v --remove-orphans; \
	$(DAYBOOK_ALL_PAID_COMPOSE) up -d --build --wait api worker; \
	if ! $(DAYBOOK_ALL_PAID_COMPOSE) run --build --rm --no-deps e2e; then \
		$(DAYBOOK_ALL_PAID_COMPOSE) logs --no-color api worker mock-external; \
		exit 1; \
	fi

test-hosted-checkout-emission-pause:
	@set -eu; \
	cleanup() { $(EMISSION_DRAIN_COMPOSE) down -v --remove-orphans; }; \
	trap cleanup EXIT INT TERM; \
	$(EMISSION_DRAIN_COMPOSE) down -v --remove-orphans; \
	$(EMISSION_ACTIVE_COMPOSE) up -d --build --wait api worker; \
	if ! $(EMISSION_ACTIVE_COMPOSE) run --build --rm --no-deps e2e; then \
		$(EMISSION_ACTIVE_COMPOSE) logs --no-color api worker mock-external; \
		exit 1; \
	fi; \
	$(EMISSION_DRAIN_COMPOSE) up -d --no-deps --force-recreate --wait api; \
	if ! $(EMISSION_DRAIN_COMPOSE) run --build --rm --no-deps e2e; then \
		$(EMISSION_DRAIN_COMPOSE) logs --no-color api worker mock-external; \
		exit 1; \
	fi

test-hosted-checkout-web-rollback:
	@set -eu; \
	cleanup() { $(WEB_ROLLBACK_DRAIN_COMPOSE) down -v --remove-orphans; }; \
	trap cleanup EXIT INT TERM; \
	$(WEB_ROLLBACK_DRAIN_COMPOSE) down -v --remove-orphans; \
	$(WEB_ROLLBACK_ACTIVE_COMPOSE) up -d --build --wait api; \
	api_before="$$( $(WEB_ROLLBACK_ACTIVE_COMPOSE) ps -q api )"; \
	test -n "$$api_before"; \
	if ! $(WEB_ROLLBACK_ACTIVE_COMPOSE) run --build --rm --no-deps e2e; then \
		$(WEB_ROLLBACK_ACTIVE_COMPOSE) logs --no-color api mock-external; \
		exit 1; \
	fi; \
	$(WEB_ROLLBACK_DRAIN_COMPOSE) up -d --no-deps --force-recreate --wait api; \
	api_after="$$( $(WEB_ROLLBACK_DRAIN_COMPOSE) ps -q api )"; \
	test -n "$$api_after" && test "$$api_before" != "$$api_after" || { echo 'unified runtime container was not replaced' >&2; exit 1; }; \
	if ! $(WEB_ROLLBACK_DRAIN_COMPOSE) run --build --rm --no-deps e2e; then \
		$(WEB_ROLLBACK_DRAIN_COMPOSE) logs --no-color api mock-external; \
		exit 1; \
	fi

hosted-checkout-dormant-deployment-contracts:
	./tools/api/ci/test-hosted-checkout-dormant-deployment-contracts.sh

hosted-checkout-rollout-profile-contracts:
	./tools/api/ci/test-hosted-checkout-rollout-profile-contracts.sh

hosted-checkout-final-acceptance-contracts:
	./tools/api/ci/test-hosted-checkout-final-acceptance-contracts.sh

test-performance:
	@set -eu; \
	cleanup() { $(PERFORMANCE_COMPOSE) down -v --remove-orphans; }; \
	trap cleanup EXIT INT TERM; \
	$(PERFORMANCE_COMPOSE) down -v --remove-orphans; \
	if ! $(PERFORMANCE_COMPOSE) up --build --abort-on-container-exit --exit-code-from performance performance; then \
		$(PERFORMANCE_COMPOSE) logs --no-color api worker; \
		exit 1; \
	fi

test-clean:
	$(E2E_COMPOSE) down -v --remove-orphans
	$(PERFORMANCE_COMPOSE) down -v --remove-orphans

razorpay-quality:
	./tools/api/ci/run-razorpay-quality-gates.sh all

razorpay-quality-contracts:
	./tools/api/ci/test-razorpay-quality-gate-contracts.sh

razorpay-production-contracts:
	./tools/api/ci/test-razorpay-production-go-live-contracts.sh

razorpay-completion-contracts:
	./tools/api/ci/test-razorpay-release-completion-contracts.sh

razorpay-test-policy:
	./tools/api/ci/verify-razorpay-test-policy.sh

razorpay-security-scan:
	./tools/api/ci/scan-razorpay-release.sh

fmt:
	gofmt -w $$(find . -name '*.go' -not -path './vendor/*')

sqlc:
	sqlc generate
