# Billmesh deployment

Billmesh development and production run on Kubernetes and are released in two
explicit phases:

1. Build and publish a tested, scanned, immutable API image.
2. Promote an already-published version to an explicitly selected environment.

## Environment separation

Billmesh follows the same protected-source strategy as Idnest:

| Environment | Local source (ignored) | GitHub Environment | Namespace | Helm values |
| --- | --- | --- | --- | --- |
| Development | `tmp/development.env` | `billmesh-development-api` | `billmesh-development` | `deploy/environments/development/api.values.yaml` |
| Production | `tmp/production.env` | `billmesh-production-api` | `billmesh-production` | `deploy/environments/production/api.values.yaml` |

Create, validate, generate, and upload one environment at a time:

```sh
./tools/api/ci/create-environment-env.sh development
./tools/api/ci/create-environment-env.sh production
./tools/api/ci/sync-production-shared-values.sh

./tools/api/ci/validate-environment.sh development
./tools/api/ci/validate-environment.sh production

./tools/api/ci/generate-github-environments.sh development
./tools/api/ci/generate-github-environments.sh production

./tools/api/ci/upload-github-environment.sh development
./tools/api/ci/upload-github-environment.sh production
```

The same scripts handle both environments, but their credentials, databases,
Kubernetes access, Idnest clients, Razorpay modes, Cloudflare projects, and
GitHub protection rules remain independent. The validator requires
`BILLMESH_ENVIRONMENT` and `KUBE_NAMESPACE` to match the selected environment,
requires Razorpay Test keys outside production and Live keys in production,
and validates the generated runtime file before anything is uploaded.
Uploading production never changes the shared `ecr-build` GitHub Environment;
image publication remains a separate delivery stage. Production source files
therefore do not contain `AWS_BUILD_ROLE_ARN` or generate `ecr-build` files.

The existing development-named generation and upload scripts are compatibility
wrappers. New automation should use the environment-agnostic commands above.
Production infrastructure and its restricted kubeconfig must be provisioned
and reviewed independently; the production template intentionally contains
placeholders and no development secret is copied into it.

The **Deploy admin to Cloudflare Pages** and **Deploy console to Cloudflare
Pages** workflows use the same explicit `target_environment` choice and select
`<environment>-admin` and `<environment>-console`, respectively. Console keeps
its separately managed GitHub Environment because it is not part of the API
runtime-secret source.

The deployment contains three workloads from the same image:

- `billmesh migrate up` runs as a blocking Helm hook Job.
- `billmesh api` runs as the HTTP API Deployment and owns the ClusterIP Service.
- `billmesh worker` runs as a separate background-worker Deployment.

The application chart does not create an Ingress, HTTPRoute, LoadBalancer, or
NodePort. The cluster's existing Cloudflare Tunnel must route the public API
hostname to the `billmesh-api` Service in the Billmesh namespace.

For the Razorpay webhook, the public edge must expose HTTPS on TCP 443 only,
require TLS 1.2 or newer, and forward internally to the ClusterIP service.
Plaintext HTTP, alternate public ports, and direct service exposure are not
supported. Enable the chart NetworkPolicy in production and restrict ingress to
the tunnel namespace and pod labels. The complete webhook boundary, source-IP
allowlisting decision, and threat model are in
[`razorpay-security.md`](razorpay-security.md).

The API and worker each expose Prometheus metrics on the separate cluster-only
port configured by `metrics.port` (default `9090`). The API Service includes a
named `metrics` port and the worker has a dedicated metrics Service. Do not route
either metrics port through the public tunnel. When NetworkPolicy is enabled,
only pods matching `metrics.scrapeNamespace` and `metrics.scrapePodLabels` may
scrape it. Import `deploy/observability/hosted-checkout-dashboard.json` and apply
`deploy/observability/hosted-checkout-alerts.yaml` for the provider-neutral
checkout view. Keep the deeper Razorpay assets alongside them while Razorpay is
active. Replace runbook URLs with the deployment's documentation URL and bind
every alert owner to a monitored rotation before enabling traffic.

Hosted checkout is an always-on Billmesh capability. Every API and worker
deployment must provide the complete Razorpay configuration; startup fails
when any required provider value is missing or invalid. Checkout bearer tokens
are opaque random handles whose SHA-256 hashes are stored in PostgreSQL, so no
checkout signing or master key is configured. There are no runtime feature, UI,
response-emission, provider-selection, or consumer rollout flags.

The checkout base URL and exact success and cancellation URLs are catalogue
data. Configure them for each product and environment through
`PUT /v1/admin/products/{id}/checkout-configurations/{environment}` before
making paid offers available. Catalogue schema v4 exports and imports these
records with the product, so deployment secrets never contain application names
or application-specific return URLs.

The hosted checkout HTML, CSS, and minimal JavaScript are embedded in the
Billmesh binary and served by the API process. API and checkout therefore deploy and roll
back atomically to one immutable image digest. Console and Admin remain
independent Cloudflare Pages deployments. No deployment or health check may
receive an issued checkout token. See
[`hosted-checkout-rollback-boundaries.md`](hosted-checkout-rollback-boundaries.md)
for the database, API, hosted-app, provider-policy, and consumer boundaries.

## Required infrastructure

- An ARM64 Kubernetes node pool.
- A dedicated namespace per environment: `billmesh-development` or
  `billmesh-production`.
- A restricted kubeconfig whose API server is `https://127.0.0.1:6443`.
- An interactive Cloudflare Access identity for workstation administration and
  a service token for CI, both allowed to reach the protected Kubernetes access
  hostname.
- An ECR repository with scan-on-push enabled.
- GitHub OIDC build and deployment roles. No static AWS access keys are used.
- A PostgreSQL role used by the API, worker, and migrations, with permission to
  apply every schema migration bundled with Billmesh.
- A Cloudflare Tunnel route from each environment's API and checkout hostnames
  to `http://billmesh-api.billmesh-<environment>.svc.cluster.local`.

The deployment role needs ECR read and scan permissions. The restricted
Kubernetes identity needs access to the Billmesh namespace to manage Helm
releases, Deployments, Jobs, Services, ServiceAccounts, and the two Secrets
used by the release (`billmesh-ecr` and `billmesh-api-runtime`).

## Development bootstrap sequence

Complete these steps in order. GitHub environment names are part of the AWS
OIDC trust policy, and the final GitHub configuration requires both Terraform
outputs and a namespace-scoped Kubernetes credential.

### 1. Prepare GitHub

Authenticate the GitHub CLI with an account that can administer the repository:

```sh
gh auth login -h github.com
gh auth status -h github.com
```

Read the immutable numeric owner and repository IDs. These are REST API `id`
values, not names or `node_id` values:

```sh
gh api repos/tociva/billmesh \
  --jq '{github_repository_owner_id: (.owner.id|tostring), github_repository_id: (.id|tostring)}'
```

For `tociva/billmesh`, the expected values are:

```hcl
github_repository_owner_id = "217876362"
github_repository_id       = "1388804484"
```

Billmesh uses GitHub's immutable OIDC subject, so Terraform combines these IDs
with the repository and environment names when constructing each IAM role trust
policy. A name-only `repo:tociva/billmesh:...` subject will not authenticate.

Prepare `terraform.tfvars` and the known values in the ignored
`tmp/development.env` file. It also imports matching populated values from the
root `.env` only when the deployment value is empty or still a placeholder. The
script preserves populated deployment values and can be rerun safely as later
values become available:

```sh
KUBERNETES_ACCESS_HOSTNAME=k8s-tociva-dev.tociva.com \
  ./tools/api/ci/bootstrap-development-config.sh
```

Create the three repository environments before uploading configuration. The
ECR and API environments are also used by the Terraform-managed OIDC roles:

```sh
gh api --method PUT repos/tociva/billmesh/environments/ecr-build
gh api --method PUT \
  repos/tociva/billmesh/environments/billmesh-development-api
gh api --method PUT \
  repos/tociva/billmesh/environments/development-admin
```

Configure the desired reviewers and deployment protection rules for all three
environments in **GitHub → Settings → Environments**. Variables and secrets are
uploaded after AWS and Kubernetes bootstrap is complete.

### 2. Authenticate and open the shared Kubernetes tunnel

The development Kubernetes API uses the same protected access path as Daybook.
It is not reachable directly from a workstation. Install `cloudflared` and
`kubectl`, then use two terminals.

In **Terminal 1**, authenticate explicitly. The command opens a browser; do not
share the temporary login URL if it is printed in the terminal:

```sh
export KUBERNETES_ACCESS_HOSTNAME=k8s-tociva-dev.tociva.com
cloudflared access login "https://${KUBERNETES_ACCESS_HOSTNAME}"
```

After authentication succeeds, start the local TCP proxy and leave it running:

```sh
cloudflared access tcp \
  --hostname "${KUBERNETES_ACCESS_HOSTNAME}" \
  --url 127.0.0.1:6443
```

Do not start a second proxy on port `6443`. This process is only the workstation
administrative path; it is separate from the server-side tunnel serving the
public Billmesh API and hosted checkout. The server-side tunnel must publish
both `api-dev.billme.sh` and `checkout-dev.billme.sh` to the same Billmesh API
origin; the application separates the API and checkout surfaces by hostname.

In **Terminal 2**, select the existing development-cluster administrator
kubeconfig and verify TCP, TLS, and authenticated Kubernetes access:

```sh
export KUBECONFIG="$HOME/.kube/tociva-dev-admin.yaml"

nc -vz 127.0.0.1 6443
kubectl config current-context
kubectl config view --minify \
  -o jsonpath='{.clusters[0].cluster.server}{"\n"}'
curl --noproxy '*' --insecure --verbose \
  --connect-timeout 5 --max-time 15 \
  https://127.0.0.1:6443/version
kubectl --request-timeout=15s get --raw=/version
kubectl cluster-info
kubectl get nodes -o wide
```

The context may be named `default`; that is normal for the K3s administrator
kubeconfig. The server must be `https://127.0.0.1:6443`. An HTTP `401` or `403`
from `curl` proves TLS forwarding works because `curl` does not present the
client certificate. The authenticated `kubectl get --raw=/version` command must
return Kubernetes version JSON before continuing.

If the administrator kubeconfig is absent, retrieve a fresh K3s administrator
kubeconfig using the secure Daybook procedure, save it as
`$HOME/.kube/tociva-dev-admin.yaml`, and set its mode to `600`. Never commit or
share it.

#### Troubleshoot a TLS handshake timeout

A successful `nc` check proves only that the local proxy is listening. If
`curl` or `kubectl` reports `TLS handshake timeout`, stop the Terminal 1 proxy
with `Ctrl-C`, authenticate again, and restart one proxy with diagnostics:

```sh
cloudflared access login "https://${KUBERNETES_ACCESS_HOSTNAME}"
cloudflared access tcp \
  --hostname "${KUBERNETES_ACCESS_HOSTNAME}" \
  --url 127.0.0.1:6443 \
  --loglevel debug \
  --logfile "${TMPDIR:-/tmp}/tociva-k8s-access.log"
```

Repeat the TLS and Kubernetes checks from Terminal 2, then inspect the log:

```sh
curl --noproxy '*' --insecure --verbose \
  --connect-timeout 5 --max-time 15 \
  https://127.0.0.1:6443/version
kubectl --request-timeout=15s get --raw=/version
tail -n 100 "${TMPDIR:-/tmp}/tociva-k8s-access.log"
```

If TLS still does not complete, inspect the Cloudflare Access policy, the
shared connector's health, and the `${KUBERNETES_ACCESS_HOSTNAME}` route to
K3s. The
Billmesh namespace does not need to exist for `/version` to succeed.

### 3. Provision AWS with Terraform

From the repository root, create the ignored variable file without overwriting
an existing one:

```sh
cd tools/api/infrastructure/aws-development
test -f terraform.tfvars || cp terraform.tfvars.example terraform.tfvars
```

Review `terraform.tfvars`; the bootstrap script fills its GitHub IDs. Keep
`deploy_environment_name = "billmesh-development-api"` so the IAM trust policy
matches the deployment and rollback workflows. Then run:

```sh
terraform fmt terraform.tfvars
terraform init
terraform plan
terraform apply
terraform output
cd -
```

The configuration creates or references the immutable ECR repository and
creates environment-bound GitHub OIDC roles. Keep Terraform state in a secured
remote backend; populated variable files and local state must not be committed.
Set `create_github_oidc_provider=true` only if this state is the designated
owner of the account-wide GitHub OIDC provider.

### 4. Create the Billmesh namespace and CI identity

Keep Terminal 1's Cloudflare proxy running. From Terminal 2 or another terminal
using the administrator kubeconfig, create the namespace idempotently and apply
the namespace-scoped deployment identity:

```sh
kubectl create namespace billmesh-development \
  --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -f deploy/environments/development/routing-services.yaml
kubectl apply -f deploy/environments/development/deployer-rbac.yaml
```

The API and worker-metrics `ClusterIP` Services are stable routing resources
owned by the cluster administrator. The Helm release has `service.create=false`
in development, and its restricted deployer can read these Services but cannot
create, patch, or delete Services or NetworkPolicies. Apply routing changes with
an administrator kubeconfig after review; application deployments must not
change the network routing boundary.

Interactive administrators can continue using the existing administrator
kubeconfig. The following one-time step creates the least-privilege credential
used by the GitHub Actions deploy and rollback workflows:

```sh
until kubectl get secret billmesh-api-deployer-token \
  --namespace billmesh-development -o jsonpath='{.data.token}' | grep -q .; do
  sleep 1
done

mkdir -p "$HOME/.kube/billmesh-ci"
kubectl config view --raw --minify \
  -o jsonpath='{.clusters[0].cluster.certificate-authority-data}' | \
  openssl base64 -d -A > "$HOME/.kube/billmesh-ci/ca.crt"

CI_TOKEN="$(kubectl get secret billmesh-api-deployer-token \
  --namespace billmesh-development \
  -o jsonpath='{.data.token}' | openssl base64 -d -A)"

kubectl config set-cluster billmesh-development \
  --server=https://127.0.0.1:6443 \
  --certificate-authority="$HOME/.kube/billmesh-ci/ca.crt" \
  --embed-certs=true \
  --kubeconfig="$HOME/.kube/restricted-billmesh-kubeconfig.yaml"
kubectl config set-credentials billmesh-api-deployer \
  --token="$CI_TOKEN" \
  --kubeconfig="$HOME/.kube/restricted-billmesh-kubeconfig.yaml"
unset CI_TOKEN
kubectl config set-context billmesh-development \
  --cluster=billmesh-development \
  --user=billmesh-api-deployer \
  --namespace=billmesh-development \
  --kubeconfig="$HOME/.kube/restricted-billmesh-kubeconfig.yaml"
kubectl config use-context billmesh-development \
  --kubeconfig="$HOME/.kube/restricted-billmesh-kubeconfig.yaml"
chmod 600 "$HOME/.kube/restricted-billmesh-kubeconfig.yaml"
```

Verify the restricted identity while the proxy is still running:

```sh
kubectl --kubeconfig "$HOME/.kube/restricted-billmesh-kubeconfig.yaml" \
  get deployments --namespace billmesh-development
kubectl --kubeconfig "$HOME/.kube/restricted-billmesh-kubeconfig.yaml" \
  auth can-i create deployments.apps --namespace billmesh-development
```

The second command must print `yes`. Stop the Terminal 1 proxy with `Ctrl-C`
after Kubernetes setup and verification are complete.

### 5. Populate the GitHub environments

The ignored `tmp/development.env` file is the local source of truth for
`ecr-build`, `billmesh-development-api`, and `development-admin`. Rerun the
bootstrap script now that Terraform outputs and the restricted kubeconfig
exist:

```sh
KUBERNETES_ACCESS_HOSTNAME=k8s-tociva-dev.tociva.com \
  ./tools/api/ci/bootstrap-development-config.sh
```

Populate the Razorpay test-mode credentials in `tmp/development.env`. Configure
each product's checkout base URL and return URLs through the Admin API or a
catalogue schema v4 import after deployment; they do not belong in the runtime
environment.

The script fills AWS outputs, fixed Billmesh development values, the Admin
runtime URLs, and `KUBECONFIG_BASE64` without printing secret values. Manually
replace the remaining placeholders for database credentials, Cloudflare Access
service tokens, IdNest clients, session-encryption keys, the Cloudflare Pages
project name, Cloudflare account ID, and the scoped Pages API token. It never
invents or overwrites those external values.

The Admin entries are classified as follows when uploaded:

| GitHub Environment variable | GitHub Environment secret |
| --- | --- |
| `AUTH_BFF_BASE_URL` | `CLOUDFLARE_ACCOUNT_ID` |
| `API_BASE_URL` | `CLOUDFLARE_API_TOKEN` |
| `ADMIN_PUBLIC_URL` | |
| `CF_ADMIN_PROJECT_NAME` | |

The validator requires all six entries, rejects placeholders, verifies the
Cloudflare formats, and checks that the Admin URLs match `API_HOSTNAME` and
`ADMIN_APP_ORIGIN` before generating or uploading any environment files.

Validate the complete configuration without displaying secret values:

```sh
./tools/api/ci/upload-development-github-environment.sh \
  --check tmp/development.env
```

Optionally generate the exact variable and secret files for reviewing key
names, then upload them:

```sh
./tools/api/ci/generate-development-github-environments.sh \
  tmp/development.env tmp/github-environments
gh auth status -h github.com
./tools/api/ci/upload-development-github-environment.sh tmp/development.env
```

Use `--replace` only when all three GitHub environments must be made identical
to the local source of truth. It validates first, then deletes existing
variables and secrets from exactly `ecr-build`, `billmesh-development-api`, and
`development-admin` before uploading the replacement set.

## Production bootstrap sequence

Production is not bootstrapped from the development Terraform state or
kubeconfig. Before the first production deployment:

1. Provision or select the production Kubernetes cluster, database, Cloudflare
   Access path, and edge routes independently.
2. Create the `billmesh-production` namespace and apply
   `deploy/environments/production/routing-services.yaml` and
   `deploy/environments/production/deployer-rbac.yaml` with an administrator
   kubeconfig.
3. Configure and apply the deploy-only Terraform stack under
   `tools/api/infrastructure/aws-production`. Its GitHub OIDC trust is restricted
   to `billmesh-production-api`; the shared `ecr-build` role remains the only
   image publisher. Then run `./tools/api/ci/bootstrap-production-config.sh` to
   import its outputs into `tmp/production.env`.
4. Create a restricted production kubeconfig using
   `https://127.0.0.1:6443`, then populate the independent values in
   `tmp/production.env`.
5. Create `billmesh-production-api`, `production-admin`, and
   `production-console` in GitHub and configure required reviewers and
   production protection rules before uploading configuration.
6. Run `./tools/api/ci/validate-environment.sh production`, upload with
   `./tools/api/ci/upload-github-environment.sh production`, and configure the
   separately managed `production-console` variables and secrets.
7. Verify database backup and restore procedures, routing, alerts, Idnest
   clients, and Razorpay Live-mode readiness before selecting production in a
   deploy workflow.

Production deployment runs forward database migrations. The workflow does not
reverse them during image rollback, so a reviewed database backup and recovery
plan is a production prerequisite.

## Database identities

`DATABASE_URL` is the PostgreSQL connection used by the API, worker, and Helm
migration Job. Its database role must have both application data access and the
schema permissions required by every migration bundled with the deployed
Billmesh image.

If PostgreSQL uses a private CA, create that CA Secret in the namespace before
deployment and configure `POSTGRES_CA_SECRET_NAME` and
`POSTGRES_CA_SECRET_KEY`. Add the chart mount path to `DATABASE_URL`, for
example `sslrootcert=/run/billmesh/tls/postgres-ca.crt`.

An independent outbound CA can be mounted with `OUTBOUND_CA_SECRET_NAME` and
`OUTBOUND_CA_SECRET_KEY`. When configured, the workflow sets
`SSL_CERT_FILE=/run/billmesh/tls/outbound-ca.crt`.

## Build and verify the image locally

Before creating a release, start Docker and run the local ARM64 image check
from the repository root:

```sh
./tools/api/ci/build-and-verify-api-image.sh
```

The script builds `billmesh-api:local-verify`, verifies the Linux ARM64
platform, non-root runtime user, and minimum patched OpenSSL and zlib versions,
applies Billmesh migrations to a disposable PostgreSQL database, and checks the
API's readiness and liveness endpoints. To use another local tag, pass it as the
only argument:

```sh
./tools/api/ci/build-and-verify-api-image.sh billmesh-api:pre-release
```

This catches runtime and known package-floor problems locally. The release
workflow still performs the authoritative ECR vulnerability scan after push.

## Build a release

Run **Build and publish API image** from the `main` branch and choose a minor or
major increment. The workflow:

1. Runs static checks, unit tests, integration/E2E tests, and Helm contract tests.
2. Creates an annotated `api-v<major>.<minor>.0` tag on the tested revision.
3. Builds the ARM64 image with OCI metadata, provenance, and an SBOM.
4. Publishes both the version tag and `git-<full-revision>` tag.
5. Blocks on ECR HIGH/CRITICAL vulnerability findings.
6. Runs migrations and starts the published image in an isolated smoke stack.

Building does not change the Kubernetes environment.

## Deploy a release

Run **Deploy API image** from `main` with:

- `target_environment`: `development` or `production`.
- `version`: the version without the `api-v` prefix.
- `confirm`: exactly `DEPLOY` for development or `DEPLOY PRODUCTION` for
  production.
- `reason`: a short change or incident reference.

The workflow verifies that the tag belongs to `main`, that both ECR tags resolve
to the same digest, and that the digest still passes the vulnerability gate. It
then opens the authenticated Kubernetes tunnel, synchronizes the runtime
Secret, refreshes ECR pull credentials, and performs an atomic Helm upgrade
pinned to the exact digest.

The migration Job completes before either Deployment is changed. A failed
migration or rollout causes Helm to restore the previous Kubernetes revision.
Database migrations are intentionally not reversed.

Before any Kubernetes mutation, environment validation requires the hosted
checkout infrastructure and complete Razorpay configuration. After the
blocking migration and atomic Helm rollout, the workflow verifies both the API
and checkout hosts are ready. Retain the workflow summary as deployment
evidence.

## Roll back

Run **Roll back API** with the same `target_environment` and a Helm revision, or
`0` for the immediately preceding revision. Type `ROLLBACK` for development or
`ROLLBACK PRODUCTION` for production, and provide a reason.

Rollback opens the same authenticated Cloudflare tunnel, refreshes ECR pull
credentials, restores the selected Helm revision, waits for both Deployments,
and verifies public readiness. It does not run down migrations.

Inspect available revisions before choosing a non-zero revision:

```sh
helm history billmesh-api --namespace billmesh-development
```

## Local deployment checks

With Helm and Docker installed and Docker running:

```sh
./tools/api/ci/test-kubernetes-deployment-contracts.sh
go test ./internal/config ./cmd/billmesh
./tools/api/ci/build-and-verify-api-image.sh
```

The Compose files under `deploy/` remain the supported local, integration, and
end-to-end test environments. They are not used for Kubernetes promotion.
