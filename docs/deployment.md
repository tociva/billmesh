# Billmesh deployment runbook

This runbook bootstraps and operates Billmesh development and production. Work
through the numbered stages in order for a new environment. Commands are run
from the repository root unless a section changes directory explicitly.

Billmesh delivery has two independent phases:

1. Build, test, scan, and publish one immutable ARM64 API image.
2. Promote an already-published image to development or production.

Production never builds or publishes images. It only verifies and deploys an
existing digest from the shared ECR repository.

## 1. Environment inventory

| Setting | Development | Production |
| --- | --- | --- |
| AWS Terraform | `tools/api/infrastructure/aws-development` | `tools/api/infrastructure/aws-production` |
| Protected local source | `tmp/development.env` | `tmp/production.env` |
| API GitHub Environment | `billmesh-development-api` | `billmesh-production-api` |
| Admin GitHub Environment | `development-admin` | `production-admin` |
| Console GitHub Environment | `development-console` | `production-console` |
| Kubernetes namespace | `billmesh-development` | `billmesh-production` |
| Helm values | `deploy/environments/development/api.values.yaml` | `deploy/environments/production/api.values.yaml` |
| Public API | `https://api-dev.billme.sh` | `https://api.billme.sh` |
| Hosted checkout | `https://checkout-dev.billme.sh` | `https://checkout.billme.sh` |
| Admin application | `https://admin-dev.billme.sh` | `https://admin.billme.sh` |
| Console application | `https://console-dev.billme.sh` | `https://console.billme.sh` |
| Kubernetes Access hostname | `k8s-tociva-dev.tociva.com` | `k8s-tociva-prod.tociva.com` |
| Razorpay mode | Test | Live |

The shared `ecr-build` GitHub Environment is used only for image publication.
Development Terraform creates or references the shared image infrastructure.
Production Terraform only creates the production deployment role.

Each environment contains three workloads from the same image:

- a blocking `billmesh migrate up` Helm hook Job;
- the `billmesh api` HTTP Deployment;
- the `billmesh worker` background Deployment.

The chart does not create an Ingress, HTTPRoute, LoadBalancer, or NodePort.
Cluster-administrator-owned Services and Cloudflare Tunnel routes provide public
access.

## 2. Prerequisites

Install these tools on the operator workstation:

- `aws`, `gh`, and `terraform`;
- `cloudflared`, `kubectl`, `helm`, `jq`, and `openssl`;
- Docker with ARM64 build support for local image verification.

Prepare the following external infrastructure for each environment:

- an ARM64 VPS or node pool running the approved K3s/Kubernetes configuration;
- a PostgreSQL database and role with runtime and migration permissions;
- a Cloudflare Tunnel connector and Access policy;
- IdNest Console and Admin clients;
- Cloudflare Pages projects for Admin and Console;
- Razorpay Test credentials for development and Live credentials for
  production.

Development and production credentials, databases, kubeconfigs, IdNest clients,
Cloudflare deployment credentials, and Razorpay credentials must remain
independent.

## 3. Resolve the GitHub repository identity

The same immutable repository identity is used by both AWS stacks. Authenticate
the GitHub CLI with an account that can administer `tociva/billmesh`:

```sh
gh auth login -h github.com
gh auth status -h github.com
```

Read the numeric owner and repository IDs. Do not use names or `node_id` values:

```sh
gh api repos/tociva/billmesh \
  --jq '{github_repository_owner_id: (.owner.id|tostring), github_repository_id: (.id|tostring)}'
```

The expected identity is:

```hcl
github_repository_owner_id = "217876362"
github_repository_id       = "1388804484"
```

Both Terraform stacks bind their OIDC trust to these immutable claims. A
name-only `repo:tociva/billmesh:...` subject is not sufficient.

## 4. Create AWS infrastructure

### 4.1 Development and shared image infrastructure

Development Terraform owns or references:

- the account-wide GitHub OIDC provider;
- the immutable `billmesh/api` ECR repository;
- the shared `ecr-build` image-publication role;
- the `billmesh-development-api` deployment role.

Prepare the ignored variable file:

```sh
cd tools/api/infrastructure/aws-development
test -f terraform.tfvars || cp terraform.tfvars.example terraform.tfvars
```

Set the immutable GitHub IDs and review these required values:

```hcl
build_environment_name  = "ecr-build"
deploy_environment_name = "billmesh-development-api"
build_role_name          = "billmesh-api-development-build"
deploy_role_name         = "billmesh-api-development-deploy"
ecr_repository_name      = "billmesh/api"
```

Only the designated owner of the account-wide OIDC provider may set
`create_github_oidc_provider=true`. Only the designated ECR state may set
`create_ecr_repository=true`.

Review and apply:

```sh
terraform fmt terraform.tfvars
terraform init
terraform validate
terraform plan
terraform apply
terraform output
cd -
```

Keep populated variables and state out of Git. The repository currently uses
ignored local state; migrate both environments together when an approved
encrypted remote backend is available.

### 4.2 Production deployment-only infrastructure

Production Terraform reads the existing GitHub OIDC provider and shared ECR
repository. It owns only:

- `aws_iam_role.github_deploy`;
- `aws_iam_role_policy.github_deploy`.

The role trusts only `billmesh-production-api` and has ECR read/scan
permissions. It has no image-publish actions.

Prepare the production variables:

```sh
cd tools/api/infrastructure/aws-production
test -f terraform.tfvars || cp terraform.tfvars.example terraform.tfvars
```

The repository currently uses ignored local Terraform state for both stacks.
Protect each state file and never copy or share state between environments.
When an approved remote backend is introduced, migrate both stacks together
with separate state keys and locking.

Review and apply:

```sh
terraform fmt -check -recursive
terraform init
terraform validate
terraform plan
terraform apply
terraform output
cd -
```

The initial plan must create exactly the production deploy role and its inline
ECR policy. OIDC and ECR must appear only as data sources.

## 5. Create the protected environment files

Create both ignored sources without overwriting an existing file:

```sh
./tools/api/ci/create-environment-env.sh development
./tools/api/ci/create-environment-env.sh production
```

Set `KUBERNETES_ACCESS_HOSTNAME=k8s-tociva-prod.tociva.com` in
`tmp/production.env`. The production bootstrap does not invent or overwrite
external routing values.

Reconcile values that are genuinely shared by both environments:

```sh
./tools/api/ci/sync-production-shared-values.sh
```

This copies only the Cloudflare account ID when production is missing it. It
never copies AWS values, deployment roles, database credentials, kubeconfigs,
Access service tokens, IdNest credentials, session keys, Cloudflare API tokens,
or Razorpay credentials. Production AWS values come from Terraform outputs.

Bootstrap each environment after its Terraform stack has been applied:

```sh
./tools/api/ci/bootstrap-development-config.sh
./tools/api/ci/bootstrap-production-config.sh
```

The development bootstrap uses `k8s-tociva-dev.tociva.com` by default and can
be rerun after its restricted kubeconfig exists. The production bootstrap
imports only deploy-role Terraform outputs; it preserves the separately set
`k8s-tociva-prod.tociva.com` routing value. Neither script invents external
production secrets.

At this point the files may still contain placeholders. Final validation occurs
after Kubernetes credentials and external application values are populated.

## 6. Create GitHub Environments and protection rules

Create the shared and environment-specific GitHub Environments:

```sh
for github_environment in \
  ecr-build \
  billmesh-development-api development-admin development-console \
  billmesh-production-api production-admin production-console; do
  gh api --method PUT \
    "repos/tociva/billmesh/environments/${github_environment}"
done
```

In **GitHub → Settings → Environments**, configure:

- required reviewers and deployment protection for production;
- appropriate development protection;
- no branch or tag that can bypass the intended `main` release flow;
- only `ecr-build` as the image-publication trust target.

Do not upload variables yet. API uploads require the restricted kubeconfig
created in Stage 9.

## 7. Configure protected Kubernetes access tunnels

Each Kubernetes API must be reachable through its own Cloudflare Access
hostname. The connector-side tunnel route should forward the hostname to the
K3s API on TCP 6443. A representative connector configuration is:

```yaml
ingress:
  - hostname: k8s-tociva-dev.tociva.com
    service: tcp://127.0.0.1:6443
  - hostname: k8s-tociva-prod.tociva.com
    service: tcp://replace-with-production-k3s-address:6443
  - service: http_status:404
```

If development and production use independent VPS hosts or connectors, keep one
Kubernetes route in each connector configuration instead of combining them.

Create the DNS routes using the correct tunnel identifiers:

```sh
export DEVELOPMENT_TUNNEL_ID=replace-with-development-tunnel-id
export PRODUCTION_TUNNEL_ID=replace-with-production-tunnel-id

cloudflared tunnel route dns "${DEVELOPMENT_TUNNEL_ID}" \
  k8s-tociva-dev.tociva.com
cloudflared tunnel route dns "${PRODUCTION_TUNNEL_ID}" \
  k8s-tociva-prod.tociva.com
```

Create Cloudflare Access applications for both hostnames. Permit approved
interactive administrators and separate CI service tokens. Never expose TCP
6443 without Access.

For one environment at a time, authenticate and open the local proxy in
Terminal 1:

```sh
export KUBERNETES_ACCESS_HOSTNAME=replace-with-selected-access-hostname
cloudflared access login "https://${KUBERNETES_ACCESS_HOSTNAME}"
cloudflared access tcp \
  --hostname "${KUBERNETES_ACCESS_HOSTNAME}" \
  --url 127.0.0.1:6443
```

Do not run two local proxies on port 6443. In Terminal 2, select the matching
administrator kubeconfig and verify the connection:

```sh
export KUBECONFIG=replace-with-selected-admin-kubeconfig

nc -vz 127.0.0.1 6443
kubectl config view --minify \
  -o jsonpath='{.clusters[0].cluster.server}{"\n"}'
curl --noproxy '*' --insecure --verbose \
  --connect-timeout 5 --max-time 15 \
  https://127.0.0.1:6443/version
kubectl --request-timeout=15s get --raw=/version
kubectl get nodes -o wide
```

The selected administrator kubeconfig must point to
`https://127.0.0.1:6443`. An unauthenticated `401` or `403` from `curl` proves
TLS forwarding works; authenticated `kubectl` must return the cluster version.

## 8. Bootstrap Kubernetes on each VPS

The repository assumes K3s/Kubernetes is already installed and hardened on each
ARM64 VPS. Verify the selected cluster before creating Billmesh resources:

```sh
kubectl cluster-info
kubectl get nodes -o wide
```

With the matching administrator kubeconfig and Access proxy active, bootstrap
development:

```sh
kubectl create namespace billmesh-development \
  --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -f deploy/environments/development/routing-services.yaml
kubectl apply -f deploy/environments/development/deployer-rbac.yaml
```

Repeat against the production cluster:

```sh
kubectl create namespace billmesh-production \
  --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -f deploy/environments/production/routing-services.yaml
kubectl apply -f deploy/environments/production/deployer-rbac.yaml
```

The two ClusterIP Services are stable routing resources owned by the cluster
administrator. Application deployment identities may read them but may not
create, patch, or delete Services or NetworkPolicies.

## 9. Create restricted CI kubeconfigs

Create one namespace-scoped kubeconfig per environment. Keep the matching
administrator kubeconfig and Access proxy active while running these commands.

Set environment-specific parameters:

```sh
environment=development # repeat later with production
namespace="billmesh-${environment}"
cluster="billmesh-${environment}"
restricted_kubeconfig="$HOME/.kube/restricted-billmesh-${environment}.yaml"
```

Wait for the service-account token and create the restricted kubeconfig:

```sh
until kubectl get secret billmesh-api-deployer-token \
  --namespace "${namespace}" -o jsonpath='{.data.token}' | grep -q .; do
  sleep 1
done

temporary_ca="${TMPDIR:-/tmp}/billmesh-${environment}-ca.crt"
kubectl config view --raw --minify \
  -o jsonpath='{.clusters[0].cluster.certificate-authority-data}' | \
  openssl base64 -d -A >"${temporary_ca}"

ci_token="$(kubectl get secret billmesh-api-deployer-token \
  --namespace "${namespace}" \
  -o jsonpath='{.data.token}' | openssl base64 -d -A)"

kubectl config set-cluster "${cluster}" \
  --server=https://127.0.0.1:6443 \
  --certificate-authority="${temporary_ca}" \
  --embed-certs=true \
  --kubeconfig="${restricted_kubeconfig}"
kubectl config set-credentials billmesh-api-deployer \
  --token="${ci_token}" \
  --kubeconfig="${restricted_kubeconfig}"
unset ci_token
kubectl config set-context "${cluster}" \
  --cluster="${cluster}" \
  --user=billmesh-api-deployer \
  --namespace="${namespace}" \
  --kubeconfig="${restricted_kubeconfig}"
kubectl config use-context "${cluster}" \
  --kubeconfig="${restricted_kubeconfig}"
chmod 600 "${restricted_kubeconfig}"
rm -f "${temporary_ca}"
```

Verify least-privilege access:

```sh
kubectl --kubeconfig "${restricted_kubeconfig}" \
  get deployments --namespace "${namespace}"
kubectl --kubeconfig "${restricted_kubeconfig}" \
  auth can-i create deployments.apps --namespace "${namespace}"
kubectl --kubeconfig "${restricted_kubeconfig}" \
  auth can-i create services --namespace "${namespace}"
```

The expected answers are `yes` for Deployments and `no` for Services. Repeat the
entire section with `environment=production` against the production cluster.

Encode the matching restricted kubeconfig into each protected local source.
The development bootstrap can do this automatically when given its path:

```sh
KUBERNETES_ACCESS_HOSTNAME=k8s-tociva-dev.tociva.com \
  ./tools/api/ci/bootstrap-development-config.sh \
  tmp/development.env \
  tools/api/infrastructure/aws-development/terraform.tfvars \
  "$HOME/.kube/restricted-billmesh-development.yaml"
```

For production, encode without printing the value and place it into
`KUBECONFIG_BASE64` using a trusted local editor:

```sh
umask 077
openssl base64 -A \
  <"$HOME/.kube/restricted-billmesh-production.yaml" \
  >"${TMPDIR:-/tmp}/billmesh-production-kubeconfig.base64"
```

After copying the value locally into `tmp/production.env`, securely remove the
temporary encoded file. Never commit, log, paste into chat, or share either
kubeconfig or its encoded value.

## 10. Configure public API and checkout routes

The server-side Cloudflare Tunnel connector must publish both public hostnames
for each environment to the same Billmesh API Service:

| Environment | Public hostnames | Kubernetes origin |
| --- | --- | --- |
| Development | `api-dev.billme.sh`, `checkout-dev.billme.sh` | `http://billmesh-api.billmesh-development.svc.cluster.local` |
| Production | `api.billme.sh`, `checkout.billme.sh` | `http://billmesh-api.billmesh-production.svc.cluster.local` |

A representative in-cluster connector configuration is:

```yaml
ingress:
  - hostname: api-dev.billme.sh
    service: http://billmesh-api.billmesh-development.svc.cluster.local
  - hostname: checkout-dev.billme.sh
    service: http://billmesh-api.billmesh-development.svc.cluster.local
  - hostname: api.billme.sh
    service: http://billmesh-api.billmesh-production.svc.cluster.local
  - hostname: checkout.billme.sh
    service: http://billmesh-api.billmesh-production.svc.cluster.local
  - service: http_status:404
```

If the environments use different connectors, split the configuration by
environment. Create the DNS routes with the correct tunnel identifiers:

```sh
cloudflared tunnel route dns "${DEVELOPMENT_TUNNEL_ID}" api-dev.billme.sh
cloudflared tunnel route dns "${DEVELOPMENT_TUNNEL_ID}" checkout-dev.billme.sh
cloudflared tunnel route dns "${PRODUCTION_TUNNEL_ID}" api.billme.sh
cloudflared tunnel route dns "${PRODUCTION_TUNNEL_ID}" checkout.billme.sh
```

The public edge must:

- accept HTTPS on TCP 443 only;
- require TLS 1.2 or newer;
- never expose the Kubernetes API, metrics ports, NodePorts, or LoadBalancers;
- route API and checkout hosts to port 80 of the ClusterIP Service;
- route neither API nor checkout traffic to the worker metrics Service.

Admin and Console are Cloudflare Pages applications and are not routed to the
Billmesh ClusterIP Service.

## 11. Complete and validate environment sources

Populate every remaining value in `tmp/development.env` and
`tmp/production.env`. Environment-specific values include:

- database URLs and optional private CA Secret references;
- Cloudflare Access service tokens;
- IdNest Console/Admin client IDs and secrets;
- session-encryption keys;
- Cloudflare Pages project names and scoped API tokens;
- Razorpay Test or Live credentials and webhook secrets.

Checkout base URLs and success/cancellation URLs are catalogue data. Configure
them through
`PUT /v1/admin/products/{id}/checkout-configurations/{environment}` or schema v4
catalogue import; do not put them in deployment secrets.

Validate without displaying secret values:

```sh
./tools/api/ci/validate-environment.sh development
./tools/api/ci/validate-environment.sh production
```

Validation enforces:

- the selected Billmesh environment and Kubernetes namespace;
- exact API, checkout, Admin, and Console origins;
- complete runtime and BFF configuration;
- Test-mode Razorpay keys outside production;
- Live-mode Razorpay keys and merchant identity in production;
- kubeconfig decoding and the loopback Kubernetes API address;
- absence of placeholders and unexpected keys.

Do not continue until both selected environment validations pass.

## 12. Generate and upload GitHub configuration

Generate reviewable key files without uploading secrets:

```sh
./tools/api/ci/generate-github-environments.sh development
./tools/api/ci/generate-github-environments.sh production
```

Review filenames and key names only. Then upload:

```sh
gh auth status -h github.com
./tools/api/ci/upload-github-environment.sh development
./tools/api/ci/upload-github-environment.sh production
```

The upload behavior is:

| Source | GitHub Environments updated |
| --- | --- |
| Development | `ecr-build`, `billmesh-development-api`, `development-admin` |
| Production | `billmesh-production-api`, `production-admin` |

Production never modifies `ecr-build`. Configure `development-console` and
`production-console` separately because Console deployment configuration is not
part of the API runtime-secret source.

Use `--replace` only after reviewing the complete local source. Replacement
deletes existing variables and secrets in the selected managed environments
before uploading the validated set.

## 13. Database and TLS identities

`DATABASE_URL` is used by the API, worker, and migration Job. Its role must have
application data access and permission to apply every bundled migration.

If PostgreSQL uses a private CA, create the CA Secret in the selected namespace
and set `POSTGRES_CA_SECRET_NAME` and `POSTGRES_CA_SECRET_KEY`. Add the chart
mount path to `DATABASE_URL`, for example:

```text
sslrootcert=/run/billmesh/tls/postgres-ca.crt
```

An independent outbound CA can be mounted using `OUTBOUND_CA_SECRET_NAME` and
`OUTBOUND_CA_SECRET_KEY`. The deployment then sets:

```text
SSL_CERT_FILE=/run/billmesh/tls/outbound-ca.crt
```

Production requires a reviewed database backup and recovery procedure before
deployment. Migrations are forward-only and are not reversed by image rollback.

## 14. Build and publish an image

This stage is shared. It does not target development or production.

Before creating a release, verify the ARM64 image locally:

```sh
./tools/api/ci/build-and-verify-api-image.sh
```

Run **Build and publish API image** from `main` and choose a minor or major
increment. The workflow:

1. runs static, unit, integration/E2E, Helm, and deployment-contract checks;
2. creates an annotated `api-v<major>.<minor>.0` tag;
3. builds the ARM64 image with OCI metadata, provenance, and an SBOM;
4. publishes the version and `git-<revision>` tags;
5. blocks HIGH or CRITICAL ECR findings;
6. smoke-tests the published digest.

Only `ecr-build` may publish images. Building never changes Kubernetes.

## 15. Deploy development or production

Run **Deploy API image** from `main` with:

- `target_environment`: `development` or `production`;
- `version`: the version without the `api-v` prefix;
- `confirm`: `DEPLOY` for development or `DEPLOY PRODUCTION` for production;
- `reason`: a short change or incident reference.

The workflow verifies the release tag and digest, checks the ECR scan, opens the
selected authenticated Kubernetes tunnel, synchronizes runtime and image-pull
Secrets, and performs an atomic Helm upgrade.

The migration Job must complete before either Deployment changes. Helm restores
the previous Kubernetes revision after a failed migration or rollout, but it
does not reverse database migrations.

After deployment, verify:

```sh
export API_HOSTNAME=api-dev.billme.sh
export CHECKOUT_HOSTNAME=checkout-dev.billme.sh

curl --fail --silent --show-error \
  "https://${API_HOSTNAME}/readyz"
curl --fail --silent --show-error \
  "https://${CHECKOUT_HOSTNAME}/health.json"
```

Use `api.billme.sh` and `checkout.billme.sh` when verifying production.

Never use an issued checkout token in a deployment or health check. Retain the
workflow summary as deployment evidence.

## 16. Deploy Admin and Console

Run **Deploy admin to Cloudflare Pages** or **Deploy console to Cloudflare
Pages** with the same `target_environment` choice. The workflows select
`<environment>-admin` and `<environment>-console`, respectively.

Frontend releases remain independent of the API image. Verify their public URLs
after each deployment.

## 17. Roll back

Run **Roll back API** with:

- the same `target_environment`;
- a Helm revision, or `0` for the immediately preceding revision;
- `ROLLBACK` for development or `ROLLBACK PRODUCTION` for production;
- an incident or change reference.

Inspect history with the selected namespace:

```sh
helm history billmesh-api --namespace billmesh-development
helm history billmesh-api --namespace billmesh-production
```

Rollback restores the selected Helm revision and waits for both Deployments. It
does not run down migrations.

## 18. Observability and security boundaries

The API and worker expose Prometheus metrics on the cluster-only port configured
by `metrics.port` (default `9090`). Do not publish this port through Cloudflare.

Import:

- `deploy/observability/hosted-checkout-dashboard.json`;
- `deploy/observability/hosted-checkout-alerts.yaml`;
- the deeper Razorpay dashboard and alerts while Razorpay is active.

Replace runbook URLs, assign monitored owners, and exercise alerts before
production traffic.

Hosted checkout is always enabled. API and worker startup fails when required
provider configuration is missing. Checkout handles are opaque; only their
SHA-256 hashes are stored. See
[`hosted-checkout-rollback-boundaries.md`](hosted-checkout-rollback-boundaries.md)
and [`razorpay-security.md`](razorpay-security.md) for the full trust and
rollback boundaries.

## 19. Troubleshoot Kubernetes Access

A successful TCP connection proves only that the local proxy is listening. If
TLS or `kubectl` times out, stop the proxy, authenticate again, and restart it
with diagnostics:

```sh
cloudflared access login "https://${KUBERNETES_ACCESS_HOSTNAME}"
cloudflared access tcp \
  --hostname "${KUBERNETES_ACCESS_HOSTNAME}" \
  --url 127.0.0.1:6443 \
  --loglevel debug \
  --logfile "${TMPDIR:-/tmp}/billmesh-k8s-access.log"
```

Repeat the TLS and Kubernetes checks, then inspect the log:

```sh
curl --noproxy '*' --insecure --verbose \
  --connect-timeout 5 --max-time 15 \
  https://127.0.0.1:6443/version
kubectl --request-timeout=15s get --raw=/version
tail -n 100 "${TMPDIR:-/tmp}/billmesh-k8s-access.log"
```

If TLS still fails, inspect the selected Access application, connector health,
DNS route, and tunnel origin. Namespace existence is unrelated to Kubernetes
API forwarding.

## 20. Local deployment checks

Run the focused deployment contracts from the repository root:

```sh
./tools/api/ci/test-development-github-environment-contracts.sh
./tools/api/ci/test-production-terraform-contracts.sh
./tools/api/ci/test-kubernetes-deployment-contracts.sh
go test ./internal/config ./cmd/billmesh
```

With Docker running, also run:

```sh
./tools/api/ci/build-and-verify-api-image.sh
```

The Compose files under `deploy/` remain the supported local, integration, and
end-to-end environments. They are not used for Kubernetes promotion.
