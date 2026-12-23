# Billmesh

Billmesh is a modular Go billing service for Daybook and Taskmesh. PostgreSQL is the authoritative ledger; credit mutations are transactional and idempotent, and external identity/payment systems are replaceable at their HTTP boundaries.

## What is included

- One `billmesh` binary with `api`, `worker`, `migrate`, and `healthcheck` commands.
- `net/http` API with IdNest ES256 Delegated Access verification, pair-bound client profiles, structured organization/customer context, and isolated browser OIDC sessions.
- PostgreSQL schema for accounts, products/plans, subscriptions, isolated wallets, grants, reservations, ledger, usage, payments, provider deduplication, outbox events, and webhook delivery.
- Row-locked credit reservations, idempotent grants/reservations/settlement, and append-only ledger writes.
- Durable SSE history with `Last-Event-ID` replay and a retrying webhook worker.
- A minimal Go-rendered hosted checkout with embedded HTML, CSS, and JavaScript.
  The Nx workspace under `web/` contains Console, Admin, and shared TypeScript
  libraries; Console and Admin retain independent deployment workflows.
- Unit tests, real-PostgreSQL integration tests, an E2E topology, fake IdNest/Razorpay/webhook services, Docker image, and CI.

## Repository layout

The Go module remains at the repository root. Frontend applications and
libraries live under `web/`, preserving the imported web repository history
without colliding with root documentation, scripts, or CI configuration.

Common entry points are available from the root:

```sh
make run-api
make test-web
make quality
```

## Documentation

| Document | Audience | Covers |
| --- | --- | --- |
| [Consumer integration guide](docs/how-to-use-billmesh.md) | Application teams | Responsibility boundaries, onboarding, subscriptions, snapshots, payments, and reconciliation |
| [Application configuration guide](docs/application-configuration.md) | Application, catalogue, and platform teams | Environment handoff, IdNest mapping, redirect policy, checkout URLs, verification, and a Daybook example |
| [OpenAPI contract](api/openapi.yaml) | API consumers and client authors | Complete endpoint, request, response, and schema contract |
| [Public API surface](docs/public-api-surface.md) | Consumer SDK authors | Supported consumer operations and deliberately excluded routes |
| [Catalogue transfer](docs/catalogue-transfer.md) | Product and catalogue administrators | Versioned import/export format, validation, delegated access, and safe promotion workflow |
| [IdNest delegated access](docs/idnest-auth-development.md) | Identity and backend engineers | Browser clients, service actors, token contract, trust registry, and acceptance checks |
| [Webhook contract](docs/webhook-contract.md) | Integration engineers | Version 2 signing, delivery semantics, retries, rotation, and receiver requirements |
| [API error codes](docs/api-error-codes.md) | API consumers | Stable machine-readable errors and expected HTTP statuses |
| [Hosted checkout plan](docs/hosted-checkout-plan.md) | Payment, application, security, and operations teams | Provider-neutral hosted checkout for subscriptions, credit packs, and future paid flows |
| [Hosted checkout architecture](docs/hosted-checkout-architecture.md) | Payment, application, security, finance, and operations teams | Resource model, state machines, provider normalization, race precedence, and recovery policy |
| [Hosted checkout API contract](docs/hosted-checkout-api-contract.md) | Application and SDK teams | Redirect-only response, resource lifecycle, idempotency, polling, retries, and compatibility |
| [Hosted checkout database migration](docs/hosted-checkout-migration.md) | Database, payment, and operations teams | Upgrade classification, transactional persistence, evidence-preserving rollback, and verification |
| [Hosted checkout operations](docs/hosted-checkout-operations.md) | Engineering, finance, incident response, and support | Ownership, operational objectives, dashboards, alerts, and escalation boundaries |
| [Hosted checkout runbook](docs/runbooks/hosted-checkout-operations.md) | Payment and incident operators | Incidents, provider outages, webhook backlog, late captures, refunds, token leaks, rollback, and exercise evidence |
| [Hosted checkout data governance](docs/hosted-checkout-data-governance.md) | Security, finance, engineering, and support | Retention, deletion, redaction, access control, legal holds, and verification |
| [Development deployment runbook](docs/deployment.md) | Release engineers and operators | AWS/ECR setup, Kubernetes access, GitHub environments, build, deployment, and rollback |
| [Razorpay operations](docs/razorpay-operations.md) | Payment and operations engineers | Environment isolation, credential handling, rotation, readiness, and reconciliation |
| [Razorpay Dashboard setup](docs/runbooks/razorpay-dashboard-setup.md) | Payment and release operators | Test Mode keys, capture policy, webhook registration, route verification, and secured inventory |
| [Razorpay quality gates](docs/razorpay-quality-gates.md) | Contributors and release engineers | Offline unit, integration, E2E, load, consumer, policy, and security gates |
| [Deployment helper reference](tools/api/ci/README.md) | Release engineers | Purpose of the environment, scan, smoke-test, and Helm validation scripts |
| [Backend test-case manifest](tests/testdata/test-cases.md) | Contributors and reviewers | Unit, integration, E2E, performance, and business-journey coverage |

## Run locally

Requirements: Go 1.24+, Node.js 22, pnpm, Docker, and Docker Compose.

```sh
cp .env.example .env
make db-bootstrap
go run ./cmd/billmesh api
```

If the local database has already been bootstrapped and only needs to be
started, run PostgreSQL without recreating its data:

```sh
docker compose --env-file .env -f deploy/compose.dev.yml up -d --wait postgres
```

Billmesh automatically loads `.env` when it starts. Existing environment variables take precedence, and `.env` is ignored by Git. Copy `.env.example` for local development; production deployments should supply configuration through their environment or secret manager. `DATABASE_SCHEMA` selects the application schema independently from the database connection. Local connectivity uses `DB_HOST`, `DB_PORT`, `DB_NAME`, `DB_USER`, `DB_PASSWORD`, and `DB_SSLMODE`; `DATABASE_URL` remains supported and takes precedence when provided. A URL `search_path` is accepted temporarily for migration compatibility but is removed from the normalized connection URL.

`make db-bootstrap` starts the local PostgreSQL and mock services, synchronizes the local PostgreSQL role password with `DB_PASSWORD`, terminates connections to the local `billmesh` database, drops and recreates it, and applies every migration. It does not install application-specific IdNest clients: delegated access is configured with the product in the admin UI or API. Local bootstrap deliberately manages only the `billmesh` database configured as `DB_NAME=billmesh`.

Trusted delegation profiles are database records, not environment configuration. The API loads an immutable snapshot at startup and refreshes it periodically, so profile changes do not require a restart. Configure each product's authorizer and variable actor bindings through the Admin product UI/API or the create-only catalogue import; Billmesh derives scopes and materializes the runtime profiles atomically. Bootstrap intentionally creates no product-specific clients. The runtime role cannot mutate the profile tables directly and cannot read their audit history.

Application tables, types, functions, indexes, and sequences live in the schema named by `DATABASE_SCHEMA`. Runtime connections use only that schema; migration connections temporarily retain `public` as a fallback so databases created with older migrations can be upgraded safely.

### Local HTTPS with Nginx

The API can be exposed at `https://api-local.billme.sh` through a
developer-managed Nginx reverse proxy, following the same convention as the
Daybook local environment. Nginx terminates TLS and forwards requests to the
local API at `http://127.0.0.1:5001`.

The repository provides a proposed configuration at
[`docs/nginx/api-local.billme.sh.conf.example`](docs/nginx/api-local.billme.sh.conf.example).
It does not install Nginx, create certificates, edit `/etc/hosts`, copy files
outside the repository, or reload Nginx.

The examples below assume Homebrew on Apple Silicon, where Nginx uses
`/opt/homebrew/etc/nginx`. If `brew --prefix` prints another prefix, update the
certificate paths in the proposed configuration before installing it.

1. Install the local prerequisites:

   ```sh
   brew install nginx mkcert
   mkcert -install
   ```

   `mkcert -install` adds the local development CA to this machine's trust
   stores. Run it only on a developer workstation.

2. Create one wildcard certificate covering the Billmesh local subdomains.
   Keep the certificate and private key outside the repositories:

   ```sh
   NGINX_ROOT="$(brew --prefix)/etc/nginx"
   mkdir -p "$NGINX_ROOT/ssl"
   mkcert \
     -cert-file "$NGINX_ROOT/ssl/local.billme.sh.pem" \
     -key-file "$NGINX_ROOT/ssl/local.billme.sh-key.pem" \
     "*.billme.sh"
   chmod 600 "$NGINX_ROOT/ssl/local.billme.sh-key.pem"
   ```

3. Add the local names to `/etc/hosts` (once, without duplicating an existing
   entry):

   ```text
   127.0.0.1 api-local.billme.sh checkout-local.billme.sh console-local.billme.sh admin-local.billme.sh
   ```

4. Copy the proposed API server block into the Homebrew Nginx `servers`
   directory:

   ```sh
   NGINX_ROOT="$(brew --prefix)/etc/nginx"
   mkdir -p "$NGINX_ROOT/servers"
   cp docs/nginx/api-local.billme.sh.conf.example \
     "$NGINX_ROOT/servers/api-local.billme.sh.conf"
   ```

   Ensure the `http` block in `$NGINX_ROOT/nginx.conf` contains
   `include servers/*;`. Install the Console and Admin server blocks from the
   `web/` workspace when those applications are needed.

5. Start Billmesh normally, then validate and reload the developer-managed
   proxy:

   ```sh
   HTTP_ADDR=:5001 go run ./cmd/billmesh api
   nginx -t
   brew services restart nginx
   curl https://api-local.billme.sh/healthz
   curl https://checkout-local.billme.sh/health.json
   ```

`api-local.billme.sh` owns the Console and Admin session cookies. Register the
realm-specific callback and logout URLs from `.env.example` with IdNest. The
API allows credentialed CORS only from `CONSOLE_APP_ORIGIN` and
`ADMIN_APP_ORIGIN`; all browser-authentication URLs must use HTTPS.

Generate URL-safe database passwords with OpenSSL:

```sh
openssl rand -hex 32
```

Generate a 32-byte base64url BFF session-encryption key with:

```sh
printf 'v1:'; openssl rand -base64 32 | tr '+/' '-_' | tr -d '=\n'; printf '\n'
```

Hexadecimal database passwords can be placed directly in a PostgreSQL URL without percent-encoding. Replace the checked-in local-only passwords in deployment configuration; do not commit generated secrets.

The API exposes `GET /healthz`, `GET /readyz`, account/product/wallet creation, grants, reservations, settlement, and `GET /v1/events` for SSE. Protected service endpoints require an IdNest delegated token whose authorizer/actor pair is registered for the route's API profile.

### API documentation

The running API embeds an offline Swagger UI and OpenAPI 3.1 contract. The UI
and raw contract always require authentication. With the local HTTPS gateway
configured:

- Bearer-token users can open [`https://api-local.billme.sh/docs/access`](https://api-local.billme.sh/docs/access). The token remains only in that page's memory and is sent to same-origin documentation and `/v1/*` requests.
- The raw contract at [`https://api-local.billme.sh/openapi.yaml`](https://api-local.billme.sh/openapi.yaml) accepts a bearer token, for example `curl -H 'Authorization: Bearer …' https://api-local.billme.sh/openapi.yaml`. A configured Console or Admin origin may also fetch it with its BFF session.

Without the optional gateway, replace the HTTPS origin above with the direct
development origin `http://localhost:5001`.

Swagger's static JavaScript and CSS assets remain public, but do not contain the
API contract. The source contract is also available in the repository at
[`api/openapi.yaml`](api/openapi.yaml).

Consumer applications should also follow
[`docs/how-to-use-billmesh.md`](docs/how-to-use-billmesh.md), which defines the
Billmesh/application responsibility boundary, the supported integration flow,
and the remaining production-publication gates. The exact consumer route
allowlist is documented in
[`docs/public-api-surface.md`](docs/public-api-surface.md).

The service identity, event-delivery, and failure contracts are documented in
[`docs/idnest-auth-development.md`](docs/idnest-auth-development.md),
[`docs/webhook-contract.md`](docs/webhook-contract.md), and
[`docs/api-error-codes.md`](docs/api-error-codes.md).

The service endpoints under `/v1/*` use bearer tokens. The browser-facing
protected handlers are mirrored under `/api/v1/*` and use a realm-specific
`__Host-billmesh-*-session` cookie plus `X-CSRF-Token` for unsafe requests.

Run `make openapi-check` after changing routes or the API contract. The check
validates the document and fails when a registered route is missing from it or
the contract contains an operation that is not registered by the service.

### Browser BFF

Billmesh exposes a cookie-authenticated browser surface without changing the bearer-only service API:

- `/v1/*` continues to require exactly one `Authorization: Bearer` header.
- `/api/v1/auth/console/*` and `/api/v1/auth/admin/*` implement independent OIDC authorization-code flows with PKCE, session inspection, refresh, and logout.
- `/api/v1/*` uses the opaque session associated with the exact request origin and dispatches to the same protected handlers as `/v1/*`.
- Unsafe BFF requests require the `X-CSRF-Token` returned by the realm's session endpoint and an exact allowed browser origin.
- Access, refresh, and ID tokens stay in encrypted PostgreSQL session records and are never returned to browser code.

Register separate confidential Billmesh Console and Admin clients in IdNest.
Copy the BFF section from `.env.example` into the backend `.env`, then replace
its placeholders with the client values:

```dotenv
CONSOLE_APP_ORIGIN=https://console.billme.sh
ADMIN_APP_ORIGIN=https://admin.billme.sh
BFF_CONSOLE_ISSUER=https://idnest.example
BFF_CONSOLE_CLIENT_ID=replace-with-idnest-console-client-id
BFF_CONSOLE_CLIENT_SECRET=replace-with-idnest-console-client-secret
BFF_CONSOLE_AUDIENCE=billmesh
BFF_CONSOLE_SCOPE=openid profile email offline_access
BFF_CONSOLE_REDIRECT_URI=https://api.billme.sh/api/v1/auth/console/callback
BFF_CONSOLE_POST_LOGOUT_REDIRECT_URI=https://api.billme.sh/api/v1/auth/console/logout/callback
BFF_CONSOLE_STANDALONE_LOGOUT_URI=https://auth.idnest.example/logout
BFF_ADMIN_ISSUER=https://idnest.example
BFF_ADMIN_CLIENT_ID=replace-with-idnest-admin-client-id
BFF_ADMIN_CLIENT_SECRET=replace-with-idnest-admin-client-secret
BFF_ADMIN_AUDIENCE=billme.sh-admins
BFF_ADMIN_SCOPE=openid profile email offline_access
BFF_ADMIN_REDIRECT_URI=https://api.billme.sh/api/v1/auth/admin/callback
BFF_ADMIN_POST_LOGOUT_REDIRECT_URI=https://api.billme.sh/api/v1/auth/admin/logout/callback
BFF_ADMIN_STANDALONE_LOGOUT_URI=https://auth.idnest.example/logout
BFF_SESSION_ENCRYPTION_KEYS=v1:replace-with-base64url-encoded-32-byte-key
```

The client IDs and secrets are credentials of the confidential IdNest clients.
They belong only in the backend environment or deployment secret manager; do
not put them in the web application's runtime configuration or any checked-in
file. Register each realm's redirect and post-logout redirect URI exactly.

Each realm has its own issuer, audience, client, scope, and token verifier. The
default scope requests a refresh token by including `offline_access`; both
IdNest clients must be allowed to issue it. Billmesh recognizes administrative
sessions by the configured Admin issuer/client pair rather than an API
permission scope. The Console and Admin realms must use separate OIDC clients,
and IdNest must restrict the Admin client to approved administrators. Anyone
IdNest permits to complete the Admin client flow receives Billmesh Admin access.

`BFF_SESSION_ENCRYPTION_KEYS` is a Billmesh secret rather than an IdNest
credential. Generate it with the command in the local setup section above. The
first key entry encrypts new session records; retained entries decrypt older
records during key rotation. Browser-authentication origins, issuer endpoints,
and callbacks always require HTTPS. Console and Admin return paths default to
and are restricted to `/app` by application policy.

Get a development token from the test-only fake issuer:

```sh
curl -s http://localhost:8090/test/token -X POST -H 'content-type: application/json' \
  -d '{"org_id":"org-1","app":"daybook","client_id":"daybook-billing-test"}'
```

## Test

```sh
make test-unit         # pure domain and internal unit tests
make test-integration  # provisions, migrates, tests, and removes isolated PostgreSQL
make test-e2e          # migrations + PostgreSQL + running API/worker E2E
make test-performance  # provisions the isolated API/worker stack and runs benchmarks
make test-clean        # remove test containers and volumes
docker builder prune
```

Integration, E2E, restore, and performance databases are disposable test infrastructure. Their Compose projects and volumes are removed automatically when each test command completes or is interrupted. Developers only configure and bootstrap `DB_NAME=billmesh`; never point test database URLs at development or production data.

`make test-performance` is also self-contained. It starts an isolated Compose project, waits for the API health check, runs the benchmark container with the required service URLs, and removes its containers and volumes afterward.

`make test-integration` is self-contained and uses the `billmesh-integration` Compose project with a memory-backed disposable database exposed only on local port `5434`, avoiding the development database on port `5433`. It always removes its container through a shell exit trap, including after failures or interruption. Override `INTEGRATION_DB_PORT` if port `5434` is unavailable, or override `INTEGRATION_DATABASE_URL` only when intentionally testing against another disposable PostgreSQL instance.

Tests are grouped under `tests/unit`, `tests/integration`, `tests/e2e`, and `tests/performance`, then by business category. Every case ID in `tests/testdata/test-cases.md` is exposed as an individually named test or benchmark. The four cross-module business journeys live under `tests/e2e/journeys`.

Test commands use a grouped, Mocha-style reporter. Packages are rendered as suites, nested Go subtests are indented, passing, failing, and skipped cases have distinct colors, and every run ends with a compact test/package summary. Failure logs and assertion details remain visible, followed by a focused diagnostic summary. Set `NO_COLOR=1` to disable ANSI colors or `TEST_OUTPUT_STYLE=raw` to print unformatted `go test` output.

## API transaction guarantees

`POST /v1/wallets/{id}/reservations` locks the wallet and eligible grants, allocates earliest-expiring grants first, changes cached totals, appends a ledger entry, and writes an outbox event in one transaction. The tuple `(wallet_id, execution_id, operation_seq)` is its idempotency key. Settlement is also idempotent and returns unused reserved credits to the latest-expiring allocations first.

Run `sqlc generate` after changing files under `internal/database/queries`. Migrations are embedded into the production binary and managed by Goose.
