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

- an ARM64 VPS or node pool prepared with the
  [VPS and K3s bootstrap runbook](vps-k3s-bootstrap.md);
- a PostgreSQL database and role with runtime and migration permissions;
- a Cloudflare Tunnel connector and Access policy;
- IdNest Console and Admin clients;
- a Cloudflare Worker with Static Assets for Admin and a Pages project for Console;
- Razorpay Test credentials for development and Live credentials for
  production.

Development and production credentials, databases, kubeconfigs, IdNest clients,
Cloudflare deployment credentials, and Razorpay credentials must remain
independent.

Complete the VPS and K3s bootstrap for development and production before
continuing with this runbook. Do not configure a Kubernetes tunnel origin until
its local API answers on `https://127.0.0.1:6443`.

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

## 6. Create empty GitHub Environments and protection rules

Create the shared build Environment and every environment-specific deployment
Environment. These commands create empty containers; they do not upload any
variables or secrets:

```sh
gh api --method PUT repos/tociva/billmesh/environments/ecr-build

gh api --method PUT repos/tociva/billmesh/environments/billmesh-development-api
gh api --method PUT repos/tociva/billmesh/environments/development-admin
gh api --method PUT repos/tociva/billmesh/environments/development-console

gh api --method PUT repos/tociva/billmesh/environments/billmesh-production-api
gh api --method PUT repos/tociva/billmesh/environments/production-admin
gh api --method PUT repos/tociva/billmesh/environments/production-console
```

In **GitHub → Settings → Environments**, configure:

- required reviewers and deployment protection for production;
- appropriate development protection;
- no branch or tag that can bypass the intended `main` release flow;
- only `ecr-build` as the image-publication trust target.

Stop after applying the protection rules. Do not upload variables or secrets
yet. Stage 7 creates independent Cloudflare Access credentials, Stage 9 creates
independent restricted kubeconfigs, and Stage 12 performs the first upload.

## 7. Configure protected Kubernetes access and CI service tokens

Each Kubernetes API must be reachable through its own Cloudflare Access
hostname. Keep development and production on independent tunnel connectors
when they run on different VPS hosts.

Configure the development connector:

```yaml
ingress:
  - hostname: k8s-tociva-dev.tociva.com
    service: tcp://127.0.0.1:6443
  - service: http_status:404
```

Configure the production connector:

```yaml
ingress:
  - hostname: k8s-tociva-prod.tociva.com
    service: tcp://127.0.0.1:6443
  - service: http_status:404
```

Create both DNS routes using their matching tunnel identifiers:

```sh
export DEVELOPMENT_TUNNEL_ID=replace-with-development-tunnel-id
cloudflared tunnel route dns "${DEVELOPMENT_TUNNEL_ID}" \
  k8s-tociva-dev.tociva.com

export PRODUCTION_TUNNEL_ID=replace-with-production-tunnel-id
cloudflared tunnel route dns "${PRODUCTION_TUNNEL_ID}" \
  k8s-tociva-prod.tociva.com
```

Create one Cloudflare Access application for each hostname:

| Environment | Access application hostname | CI service token |
| --- | --- | --- |
| Development | `k8s-tociva-dev.tociva.com` | `billmesh-development-kubernetes-ci` |
| Production | `k8s-tociva-prod.tociva.com` | `billmesh-production-kubernetes-ci` |

In the Cloudflare dashboard, open **Zero Trust → Access controls → Service
credentials → Service Tokens** and perform these steps independently for
development and production:

1. Select **Create Service Token**.
2. Use the matching name from the table and choose a reviewed expiration.
3. Add an `environment=development` or `environment=production` tag.
4. Generate the token and immediately capture both its Client ID and Client
   Secret.
5. In the matching Access application's policy configuration, add a **Service
   Auth** policy with an **Include → Service Token** rule that selects only that
   environment's token.

See Cloudflare's
[service-token documentation](https://developers.cloudflare.com/cloudflare-one/access-controls/service-credentials/service-tokens/)
for the current dashboard and rotation procedure. Keep a separate administrator
policy for approved interactive users. Never reuse a token between environments
and never expose TCP 6443 without Access.

Cloudflare shows a service-token secret only when the token is created. Copy
the development token directly into `tmp/development.env` using a trusted
local editor:

```text
CLOUDFLARE_ACCESS_CLIENT_ID=<development-service-token-client-id>.access
CLOUDFLARE_ACCESS_CLIENT_SECRET=<development-service-token-client-secret>
```

Copy the separate production token into `tmp/production.env`:

```text
CLOUDFLARE_ACCESS_CLIENT_ID=<production-service-token-client-id>.access
CLOUDFLARE_ACCESS_CLIENT_SECRET=<production-service-token-client-secret>
```

Do not print, log, commit, or paste either secret into chat. The GitHub
deployment workflows expose these values to `cloudflared` as
`TUNNEL_SERVICE_TOKEN_ID` and `TUNNEL_SERVICE_TOKEN_SECRET`.

### 7.1 Verify development administrator access

In Terminal 1, authenticate and open the development proxy:

```sh
cloudflared access login "https://k8s-tociva-dev.tociva.com"
cloudflared access tcp \
  --hostname k8s-tociva-dev.tociva.com \
  --url 127.0.0.1:6443
```

In Terminal 2, use the development administrator kubeconfig:

```sh
export KUBECONFIG=replace-with-development-admin-kubeconfig
nc -vz 127.0.0.1 6443
kubectl config view --minify \
  -o jsonpath='{.clusters[0].cluster.server}{"\n"}'
curl --noproxy '*' --insecure --verbose \
  --connect-timeout 5 --max-time 15 \
  https://127.0.0.1:6443/version
kubectl --request-timeout=15s get --raw=/version
kubectl get nodes -o wide
```

Stop the development proxy before opening the production proxy on the same
local port.

### 7.2 Verify production administrator access

In Terminal 1, authenticate and open the production proxy:

```sh
cloudflared access login "https://k8s-tociva-prod.tociva.com"
cloudflared access tcp \
  --hostname k8s-tociva-prod.tociva.com \
  --url 127.0.0.1:6443
```

In Terminal 2, use the production administrator kubeconfig:

```sh
export KUBECONFIG=replace-with-production-admin-kubeconfig
nc -vz 127.0.0.1 6443
kubectl config view --minify \
  -o jsonpath='{.clusters[0].cluster.server}{"\n"}'
curl --noproxy '*' --insecure --verbose \
  --connect-timeout 5 --max-time 15 \
  https://127.0.0.1:6443/version
kubectl --request-timeout=15s get --raw=/version
kubectl get nodes -o wide
```

Both administrator kubeconfigs must point to `https://127.0.0.1:6443`. An
unauthenticated `401` or `403` from `curl` proves TLS forwarding works;
authenticated `kubectl` must return the matching cluster version.

## 8. Bootstrap Kubernetes on each VPS

Complete the
[VPS and K3s bootstrap runbook](vps-k3s-bootstrap.md) for both environments
before this stage. Keep the matching Access proxy active while operating on
each cluster.

### 8.1 Development cluster

Select the development administrator kubeconfig, verify the cluster, and apply
the development resources:

```sh
export KUBECONFIG=replace-with-development-admin-kubeconfig
kubectl cluster-info
kubectl get nodes -o wide
kubectl create namespace billmesh-development \
  --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -f deploy/environments/development/routing-services.yaml
kubectl apply -f deploy/environments/development/deployer-rbac.yaml
```

### 8.2 Production cluster

After stopping the development proxy and starting the production proxy, select
the production administrator kubeconfig, verify the cluster, and apply the
production resources:

```sh
export KUBECONFIG=replace-with-production-admin-kubeconfig
kubectl cluster-info
kubectl get nodes -o wide
kubectl create namespace billmesh-production \
  --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -f deploy/environments/production/routing-services.yaml
kubectl apply -f deploy/environments/production/deployer-rbac.yaml
```

The two ClusterIP Services are stable routing resources owned by the cluster
administrator. Application deployment identities may read them but may not
create, patch, or delete Services or NetworkPolicies.

## 9. Create restricted CI kubeconfigs

Create one namespace-scoped kubeconfig per environment. Never derive one from
the other.

### 9.1 Development restricted kubeconfig

Keep the development Access proxy active and select the development
administrator kubeconfig:

```sh
export KUBECONFIG=replace-with-development-admin-kubeconfig
development_namespace=billmesh-development
development_cluster=billmesh-development
development_restricted_kubeconfig="$HOME/.kube/restricted-billmesh-development.yaml"

until kubectl get secret billmesh-api-deployer-token \
  --namespace "${development_namespace}" \
  -o jsonpath='{.data.token}' | grep -q .; do
  sleep 1
done

development_temporary_ca="${TMPDIR:-/tmp}/billmesh-development-ca.crt"
kubectl config view --raw --minify \
  -o jsonpath='{.clusters[0].cluster.certificate-authority-data}' | \
  openssl base64 -d -A >"${development_temporary_ca}"

development_ci_token="$(kubectl get secret billmesh-api-deployer-token \
  --namespace "${development_namespace}" \
  -o jsonpath='{.data.token}' | openssl base64 -d -A)"

kubectl config set-cluster "${development_cluster}" \
  --server=https://127.0.0.1:6443 \
  --certificate-authority="${development_temporary_ca}" \
  --embed-certs=true \
  --kubeconfig="${development_restricted_kubeconfig}"
kubectl config set-credentials billmesh-api-deployer \
  --token="${development_ci_token}" \
  --kubeconfig="${development_restricted_kubeconfig}"
unset development_ci_token
kubectl config set-context "${development_cluster}" \
  --cluster="${development_cluster}" \
  --user=billmesh-api-deployer \
  --namespace="${development_namespace}" \
  --kubeconfig="${development_restricted_kubeconfig}"
kubectl config use-context "${development_cluster}" \
  --kubeconfig="${development_restricted_kubeconfig}"
chmod 600 "${development_restricted_kubeconfig}"
rm -f "${development_temporary_ca}"
```

Verify the development permissions:

```sh
kubectl --kubeconfig "$HOME/.kube/restricted-billmesh-development.yaml" \
  get deployments --namespace billmesh-development
kubectl --kubeconfig "$HOME/.kube/restricted-billmesh-development.yaml" \
  auth can-i create deployments.apps --namespace billmesh-development
kubectl --kubeconfig "$HOME/.kube/restricted-billmesh-development.yaml" \
  auth can-i create services --namespace billmesh-development
```

### 9.2 Production restricted kubeconfig

Stop the development proxy, start the production proxy, and select the
production administrator kubeconfig:

```sh
export KUBECONFIG=replace-with-production-admin-kubeconfig
production_namespace=billmesh-production
production_cluster=billmesh-production
production_restricted_kubeconfig="$HOME/.kube/restricted-billmesh-production.yaml"

until kubectl get secret billmesh-api-deployer-token \
  --namespace "${production_namespace}" \
  -o jsonpath='{.data.token}' | grep -q .; do
  sleep 1
done

production_temporary_ca="${TMPDIR:-/tmp}/billmesh-production-ca.crt"
kubectl config view --raw --minify \
  -o jsonpath='{.clusters[0].cluster.certificate-authority-data}' | \
  openssl base64 -d -A >"${production_temporary_ca}"

production_ci_token="$(kubectl get secret billmesh-api-deployer-token \
  --namespace "${production_namespace}" \
  -o jsonpath='{.data.token}' | openssl base64 -d -A)"

kubectl config set-cluster "${production_cluster}" \
  --server=https://127.0.0.1:6443 \
  --certificate-authority="${production_temporary_ca}" \
  --embed-certs=true \
  --kubeconfig="${production_restricted_kubeconfig}"
kubectl config set-credentials billmesh-api-deployer \
  --token="${production_ci_token}" \
  --kubeconfig="${production_restricted_kubeconfig}"
unset production_ci_token
kubectl config set-context "${production_cluster}" \
  --cluster="${production_cluster}" \
  --user=billmesh-api-deployer \
  --namespace="${production_namespace}" \
  --kubeconfig="${production_restricted_kubeconfig}"
kubectl config use-context "${production_cluster}" \
  --kubeconfig="${production_restricted_kubeconfig}"
chmod 600 "${production_restricted_kubeconfig}"
rm -f "${production_temporary_ca}"
```

Verify the production permissions:

```sh
kubectl --kubeconfig "$HOME/.kube/restricted-billmesh-production.yaml" \
  get deployments --namespace billmesh-production
kubectl --kubeconfig "$HOME/.kube/restricted-billmesh-production.yaml" \
  auth can-i create deployments.apps --namespace billmesh-production
kubectl --kubeconfig "$HOME/.kube/restricted-billmesh-production.yaml" \
  auth can-i create services --namespace billmesh-production
```

For both environments, the expected answers are `yes` for creating
Deployments and `no` for creating Services.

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

After copying the value locally into
`KUBECONFIG_BASE64` in `tmp/production.env`, securely remove the temporary
encoded file:

```sh
rm -f "${TMPDIR:-/tmp}/billmesh-production-kubeconfig.base64"
```

Never commit, log, paste into chat, or share either kubeconfig or its encoded
value.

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

Admin is a Cloudflare Worker Static Assets application and Console is a
Cloudflare Pages application. Neither is routed to the Billmesh ClusterIP
Service.

## 11. Complete and validate environment sources

Before completing the remaining settings, confirm that the credentials created
in Stages 7 and 9 are present in the matching source:

| Key | Development source | Production source |
| --- | --- | --- |
| `KUBECONFIG_BASE64` | Restricted development kubeconfig | Restricted production kubeconfig |
| `CLOUDFLARE_ACCESS_CLIENT_ID` | Development CI service token | Production CI service token |
| `CLOUDFLARE_ACCESS_CLIENT_SECRET` | Development CI service-token secret | Production CI service-token secret |

Populate every other required value independently in `tmp/development.env`
and `tmp/production.env`. Remaining environment-specific values include:

- database URLs, application schema names, and optional private CA Secret references;
- IdNest Console/Admin client IDs and secrets;
- session-encryption keys;
- Cloudflare Worker/Pages names and scoped API tokens;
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

Do not continue until both development and production validations pass.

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
`DATABASE_SCHEMA` independently selects the application schema and must contain
one normalized PostgreSQL identifier, such as `billmesh_dev`. Do not add a new
`search_path` parameter to `DATABASE_URL`; it is accepted only as a temporary
compatibility fallback and must match `DATABASE_SCHEMA` when both are present.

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

Run **Deploy API to development** or **Deploy API to production** from `main`.
The selected workflow fixes the target environment, so it cannot be changed at
dispatch time. Supply:

- `version`: the version without the `api-v` prefix;
- `confirm`: `DEPLOY` for development or `DEPLOY PRODUCTION` for production;
- `reason`: a short change or incident reference.

Both entry-point workflows call the shared `api-deploy.yml` workflow, which
verifies the release tag and digest, checks the ECR scan, opens the selected
authenticated Kubernetes tunnel, synchronizes runtime and image-pull Secrets,
and performs an atomic Helm upgrade.

The migration Job must complete before either Deployment changes. Helm restores
the previous Kubernetes revision after a failed migration or rollout, but it
does not reverse database migrations.

After a development deployment, verify both development routes:

```sh
curl --fail --silent --show-error \
  https://api-dev.billme.sh/readyz
curl --fail --silent --show-error \
  https://checkout-dev.billme.sh/health.json
```

After a production deployment, verify both production routes:

```sh
curl --fail --silent --show-error \
  https://api.billme.sh/readyz
curl --fail --silent --show-error \
  https://checkout.billme.sh/health.json
```

Never use an issued checkout token in a deployment or health check. Retain the
workflow summary as deployment evidence.

## 16. Deploy Admin and Console

Run **Release admin UI to Workers** from `main` to create an Admin release. Pick
the semantic-version increment for `web/apps/admin/package.json`; `patch` is the
default. The workflow validates the source, commits and tags the version, builds
one environment-neutral static artifact, deploys a configured copy to the
`development-admin` Worker, and publishes the checksummed base artifact on the
`web-admin-<version>` GitHub Release. Supply an existing version to resume a
failed release without creating another version commit or tag.

Run **Promote admin UI to production** from `main` to promote an existing Admin
release. Enter the complete `web-admin-<version>` tag and the confirmation
phrase `DEPLOY PRODUCTION`. The workflow verifies the annotated tag and package
version, restores the immutable GitHub Release artifact, applies the
`production-admin` runtime configuration, and promotes the resulting Cloudflare
Worker version. It does not rebuild the UI or change Git history.

The workflows render `/config/config.json`, `/release.json`, and `_headers`
after restoring the neutral artifact. Development and production therefore use
their own Auth, API, public URL, Worker, account, and token values while sharing
the exact same compiled application files.

The Console workflow continues to use its `target_environment` choice. Frontend
releases remain independent of the API image. Verify their public URLs after
each deployment and retain each workflow summary as deployment evidence.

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
development TLS or `kubectl` times out, stop the proxy and restart the
development connection with diagnostics:

```sh
cloudflared access login "https://k8s-tociva-dev.tociva.com"
cloudflared access tcp \
  --hostname k8s-tociva-dev.tociva.com \
  --url 127.0.0.1:6443 \
  --loglevel debug \
  --logfile "${TMPDIR:-/tmp}/billmesh-development-k8s-access.log"
```

With the development administrator kubeconfig selected, inspect the
development connection:

```sh
export KUBECONFIG=replace-with-development-admin-kubeconfig
curl --noproxy '*' --insecure --verbose \
  --connect-timeout 5 --max-time 15 \
  https://127.0.0.1:6443/version
kubectl --request-timeout=15s get --raw=/version
tail -n 100 "${TMPDIR:-/tmp}/billmesh-development-k8s-access.log"
```

If production TLS or `kubectl` times out, stop the development proxy and
restart the production connection with diagnostics:

```sh
cloudflared access login "https://k8s-tociva-prod.tociva.com"
cloudflared access tcp \
  --hostname k8s-tociva-prod.tociva.com \
  --url 127.0.0.1:6443 \
  --loglevel debug \
  --logfile "${TMPDIR:-/tmp}/billmesh-production-k8s-access.log"
```

With the production administrator kubeconfig selected, inspect the production
connection:

```sh
export KUBECONFIG=replace-with-production-admin-kubeconfig
curl --noproxy '*' --insecure --verbose \
  --connect-timeout 5 --max-time 15 \
  https://127.0.0.1:6443/version
kubectl --request-timeout=15s get --raw=/version
tail -n 100 "${TMPDIR:-/tmp}/billmesh-production-k8s-access.log"
```

If either environment still fails, inspect its Access application, connector
health, DNS route, and tunnel origin. Namespace existence is unrelated to
Kubernetes API forwarding.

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
