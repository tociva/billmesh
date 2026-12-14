# API deployment helpers

These helpers implement the Billmesh image and Kubernetes deployment contract.
Development and production use isolated protected source files, Kubernetes
namespaces, and GitHub Environments. Shared scripts require an explicit
`development` or `production` argument and reject cross-environment files.

- `create-environment-env.sh` creates `tmp/<environment>.env` from the matching
  `deploy/env/<environment>.env.example` without overwriting an existing file.
- `validate-environment.sh` validates the complete protected source without
  printing secret values.
- `upload-github-environment.sh` splits the selected source into
  `billmesh-<environment>-api` and `<environment>-admin` variables and secrets.
  Development additionally generates and uploads the shared `ecr-build`
  configuration. `--generate` writes reviewable key files; `--replace` is the
  explicit destructive synchronization mode. Production upload and replacement
  deliberately leave the shared `ecr-build` Environment unchanged.
- `generate-github-environments.sh` is the generation-only entry point.
- `sync-production-shared-values.sh` fills the shared Cloudflare account ID
  from development when production is missing it. It removes build-role
  configuration and never copies AWS values, environment-bound credentials, or
  secrets. Production AWS values come from Terraform outputs.
- `bootstrap-production-config.sh` imports the applied deploy-only production
  Terraform outputs into `tmp/production.env` without touching unrelated
  production configuration.
- `test-production-terraform-contracts.sh` proves the production stack owns no
  build role, OIDC provider, or ECR repository and has no image-publish actions.

- `bootstrap-development-config.sh` discovers immutable GitHub IDs, prepares
  Terraform variables, imports matching values from the root `.env` when the
  deployment value is still missing, fills known development defaults (with
  `KUBERNETES_ACCESS_HOSTNAME` available as an environment override), and imports
  available Terraform outputs and the restricted kubeconfig without replacing
  populated values.
- `upload-development-github-environment.sh` validates the ignored canonical
  configuration, splits variables from secrets, and optionally uploads the
  ECR, API, and Admin GitHub Environments.
- `test-development-github-environment-contracts.sh` verifies that every Admin
  deployment value is required, validated, and routed to the correct GitHub
  variable or secret file.
- `generate-development-github-environments.sh` performs generation only.
  It remains as a compatibility wrapper around the environment-agnostic tool.
- `build-and-verify-api-image.sh` builds the local ARM64 runtime image, checks
  its platform, non-root user, and patched OpenSSL and zlib floors, then runs
  migrations and the API smoke test against a disposable PostgreSQL database.
- `gate-ecr-image-scan.sh` blocks images with HIGH or CRITICAL ECR findings.
- `smoke-test-api-image.sh` migrates a disposable database and verifies the
  published image's readiness and liveness endpoints.
- `test-kubernetes-deployment-contracts.sh` lints and renders the Helm chart and
  checks digest pinning, workload separation, and pod hardening.
- `verify-razorpay-webhook-route.sh` sends a secret-free invalid-signature probe
  and accepts only the expected Billmesh webhook response, proving that the
  public HTTPS route reaches the application.
- `test-razorpay-dashboard-setup-contracts.sh` verifies the fixed Dashboard
  runbook, secret-safe operational inventory, and route verifier contracts.
- `test-razorpay-production-go-live-contracts.sh` verifies the Live/Test
  isolation, production evidence, smoke-payment/refund, and rollback gates.
- `test-razorpay-release-completion-contracts.sh` uses mock evidence to verify
  the final checklist, future-scope, configuration, defect, and sign-off gate.
- `verify-razorpay-release-completion.sh` validates the reviewed plan,
  secret-free completion evidence, and exact production environment without
  printing either environment file.
- `run-razorpay-quality-gates.sh` is the release-order entry point for focused,
  PostgreSQL, E2E, race, failure, load, contract, policy, scan, and consumer
  checks.
- `test-razorpay-quality-gate-contracts.sh` prevents required quality-gate
  commands, scenarios, or consumer assets from silently disappearing.
- `verify-razorpay-test-policy.sh` rejects skipped payment tests and requires
  named scenario plus TDD evidence for relevant production pull requests.
- `scan-razorpay-release.sh` runs pinned Go dependency, secret, filesystem,
  misconfiguration, and runtime-image vulnerability gates.
- `run-hosted-checkout-incident-exercise.sh` exercises every provider-neutral
  checkout alert and incident-runbook scenario in a non-production tabletop,
  rejects production targets, and writes checksum-sealed, redacted evidence.
- `test-hosted-checkout-final-acceptance-contracts.sh` verifies the
  provider-neutral evidence, zero-blocker, and six-owner sign-off contract.
- `verify-hosted-checkout-final-acceptance.sh` validates the restricted final
  acceptance evidence without printing it or implying deployment completion.

See the [deployment runbook](../../../docs/deployment.md) for the complete
operator procedure.
