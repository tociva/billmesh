#!/bin/sh
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$script_dir/../../.." && pwd)
uploader="$script_dir/upload-development-github-environment.sh"
generic_uploader="$script_dir/upload-github-environment.sh"
production_sync="$script_dir/sync-production-shared-values.sh"
temporary_dir=$(mktemp -d "${TMPDIR:-/tmp}/billmesh-development-env-test.XXXXXX")
cleanup() { rm -rf -- "$temporary_dir"; }
trap cleanup EXIT HUP INT TERM

fail() { echo "FAIL: $*" >&2; exit 1; }
pass() { echo "PASS: $*"; }

kubeconfig_base64=$(printf '%s\n' \
  'apiVersion: v1' \
  'clusters:' \
  '- cluster:' \
  '    server: https://127.0.0.1:6443' \
  '  name: billmesh-development' | openssl base64 -A)

valid_env=$temporary_dir/development.env
cat >"$valid_env" <<EOF
AWS_ACCOUNT_ID=123456789012
AWS_REGION=ap-south-1
AWS_BUILD_ROLE_ARN=arn:aws:iam::123456789012:role/build
AWS_DEPLOY_ROLE_ARN=arn:aws:iam::123456789012:role/deploy
ECR_REPOSITORY=billmesh/api
KUBE_NAMESPACE=billmesh-development
API_HOSTNAME=api-dev.billme.sh
CHECKOUT_HOSTNAME=checkout-dev.billme.sh
KUBERNETES_ACCESS_HOSTNAME=k8s-dev.example.com
KUBECONFIG_BASE64=$kubeconfig_base64
CLOUDFLARE_ACCESS_CLIENT_ID=test-client.access
CLOUDFLARE_ACCESS_CLIENT_SECRET=access-secret
BILLMESH_ENVIRONMENT=development
DATABASE_URL=postgres://billmesh:secret@database.example:5432/billmesh
DATABASE_SCHEMA=billmesh_dev
DELEGATION_ISSUER=https://auth.example/delegation
DELEGATION_DISCOVERY_URL=https://auth.example/.well-known/delegation
DELEGATION_AUDIENCE=https://api-dev.billme.sh
CONSOLE_APP_ORIGIN=https://console-dev.billme.sh
ADMIN_APP_ORIGIN=https://admin-dev.billme.sh
BFF_CONSOLE_ISSUER=https://auth.example/
BFF_CONSOLE_CLIENT_ID=billmesh-console
BFF_CONSOLE_CLIENT_SECRET=console-secret
BFF_CONSOLE_AUDIENCE=billmesh
BFF_CONSOLE_REDIRECT_URI=https://api-dev.billme.sh/api/v1/auth/console/callback
BFF_CONSOLE_POST_LOGOUT_REDIRECT_URI=https://api-dev.billme.sh/api/v1/auth/console/logout/callback
BFF_CONSOLE_STANDALONE_LOGOUT_URI=https://auth.example/logout
BFF_ADMIN_ISSUER=https://auth.example/
BFF_ADMIN_CLIENT_ID=billmesh-admin
BFF_ADMIN_CLIENT_SECRET=admin-secret
BFF_ADMIN_AUDIENCE=billme.sh-admins
BFF_ADMIN_REDIRECT_URI=https://api-dev.billme.sh/api/v1/auth/admin/callback
BFF_ADMIN_POST_LOGOUT_REDIRECT_URI=https://api-dev.billme.sh/api/v1/auth/admin/logout/callback
BFF_ADMIN_STANDALONE_LOGOUT_URI=https://auth.example/logout
BFF_SESSION_ENCRYPTION_KEYS=v1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA
RAZORPAY_BASE_URL=https://api.razorpay.com
RAZORPAY_KEY_ID=rzp_test_billmesh
RAZORPAY_KEY_SECRET=provider-secret
RAZORPAY_WEBHOOK_SECRET=webhook-secret
AUTH_BFF_BASE_URL=https://api-dev.billme.sh/api/v1/auth/admin
API_BASE_URL=https://api-dev.billme.sh/api/v1
ADMIN_PUBLIC_URL=https://admin-dev.billme.sh
CF_WORKER_NAME=admin-billmesh-ui-dev
CLOUDFLARE_ACCOUNT_ID=0123456789abcdef0123456789abcdef
CLOUDFLARE_ADMIN_WORKER_API_TOKEN=test_cloudflare_api_token_1234567890
EOF
chmod 600 "$valid_env"

output_dir=$temporary_dir/generated
"$uploader" --check "$valid_env" "$output_dir" >"$temporary_dir/valid.log"
for expected in AUTH_BFF_BASE_URL API_BASE_URL ADMIN_PUBLIC_URL CF_WORKER_NAME CLOUDFLARE_ACCOUNT_ID; do
  grep -Eq "^${expected}=" "$output_dir/development-admin.vars.env" || fail "$expected was not routed to admin variables"
done
for expected in CLOUDFLARE_API_TOKEN; do
  grep -Eq "^${expected}=" "$output_dir/development-admin.secrets.env" || fail "$expected was not routed to admin secrets"
  ! grep -Eq "^${expected}=" "$output_dir/development-admin.vars.env" || fail "$expected leaked into admin variables"
done
grep -Fq 'DATABASE_SCHEMA=billmesh_dev' "$output_dir/billmesh-development-api.runtime.vars.env" || fail 'DATABASE_SCHEMA was not routed to API runtime variables'
! grep -Fq 'DATABASE_SCHEMA=' "$output_dir/billmesh-development-api.runtime.secrets.env" || fail 'DATABASE_SCHEMA was incorrectly treated as a secret'
pass 'complete development configuration generates separated admin variables and secrets'

for missing in AUTH_BFF_BASE_URL API_BASE_URL ADMIN_PUBLIC_URL CF_WORKER_NAME CLOUDFLARE_ACCOUNT_ID CLOUDFLARE_ADMIN_WORKER_API_TOKEN; do
  incomplete=$temporary_dir/missing-$missing.env
  awk -v key="$missing" 'index($0, key "=") != 1' "$valid_env" >"$incomplete"
  chmod 600 "$incomplete"
  if "$uploader" --check "$incomplete" "$temporary_dir/missing-output-$missing" >"$temporary_dir/missing-$missing.log" 2>&1; then
    fail "configuration without $missing unexpectedly passed"
  fi
  grep -Fq "$missing is missing" "$temporary_dir/missing-$missing.log" || fail "missing $missing did not produce a targeted error"
done
pass 'every admin deployment entry is required'

placeholder=$temporary_dir/placeholder.env
sed 's/^CF_WORKER_NAME=.*/CF_WORKER_NAME=<to-be-filled>/' "$valid_env" >"$placeholder"
chmod 600 "$placeholder"
if "$uploader" --check "$placeholder" "$temporary_dir/placeholder-output" >"$temporary_dir/placeholder.log" 2>&1; then
  fail 'Cloudflare project placeholder unexpectedly passed'
fi
grep -Fq 'CF_WORKER_NAME still contains a placeholder' "$temporary_dir/placeholder.log" || fail 'placeholder did not produce a targeted error'
pass 'admin deployment placeholders are rejected'

mismatch=$temporary_dir/mismatch.env
sed 's#^ADMIN_PUBLIC_URL=.*#ADMIN_PUBLIC_URL=https://wrong.example#' "$valid_env" >"$mismatch"
chmod 600 "$mismatch"
if "$uploader" --check "$mismatch" "$temporary_dir/mismatch-output" >"$temporary_dir/mismatch.log" 2>&1; then
  fail 'mismatched admin public URL unexpectedly passed'
fi
grep -Fq 'ADMIN_PUBLIC_URL must match ADMIN_APP_ORIGIN' "$temporary_dir/mismatch.log" || fail 'URL mismatch did not produce a targeted error'
pass 'admin deployment URLs must match the API runtime origins'

production_env=$temporary_dir/production.env
sed \
  -e '/^AWS_BUILD_ROLE_ARN=/d' \
  -e 's/billmesh-development/billmesh-production/g' \
  -e 's/BILLMESH_ENVIRONMENT=development/BILLMESH_ENVIRONMENT=production/' \
  -e 's/api-dev\.billme\.sh/api.billme.sh/g' \
  -e 's/checkout-dev\.billme\.sh/checkout.billme.sh/g' \
  -e 's/console-dev\.billme\.sh/console.billme.sh/g' \
  -e 's/admin-dev\.billme\.sh/admin.billme.sh/g' \
  -e 's/CF_WORKER_NAME=admin-billmesh-ui-dev/CF_WORKER_NAME=admin-billmesh-ui-prod/' \
  -e 's/RAZORPAY_KEY_ID=rzp_test_billmesh/RAZORPAY_KEY_ID=rzp_live_billmesh/' \
  "$valid_env" >"$production_env"
printf '%s\n' 'RAZORPAY_ACCOUNT_ID=acc_billmesh' >>"$production_env"
chmod 600 "$production_env"
production_output=$temporary_dir/production-output
"$generic_uploader" production --check "$production_env" "$production_output" >"$temporary_dir/production.log"
for expected in \
  billmesh-production-api.deployment.vars.env \
  billmesh-production-api.deployment.secrets.env \
  billmesh-production-api.runtime.vars.env \
  billmesh-production-api.runtime.secrets.env \
  production-admin.vars.env \
  production-admin.secrets.env; do
  [ -f "$production_output/$expected" ] || fail "production output is missing $expected"
done
! [ -e "$production_output/ecr-build.vars.env" ] || fail 'production unexpectedly generated ecr-build configuration'
pass 'production configuration uses isolated GitHub Environment files'

production_with_build=$temporary_dir/production-with-build.env
cp "$production_env" "$production_with_build"
printf '%s\n' 'AWS_BUILD_ROLE_ARN=arn:aws:iam::123456789012:role/build' >>"$production_with_build"
if "$generic_uploader" production --check "$production_with_build" "$temporary_dir/production-with-build-output" >"$temporary_dir/production-with-build.log" 2>&1; then
  fail 'production source unexpectedly accepted build-role configuration'
fi
grep -Fq 'unexpected key: AWS_BUILD_ROLE_ARN' "$temporary_dir/production-with-build.log" || fail 'production build-role rejection did not produce a targeted error'
pass 'production source rejects build-only configuration'

if "$generic_uploader" development --check "$production_env" "$temporary_dir/mislabeled-output" >"$temporary_dir/mislabeled.log" 2>&1; then
  fail 'production source accepted as development'
fi
grep -Fq 'BILLMESH_ENVIRONMENT must be development' "$temporary_dir/mislabeled.log" || fail 'environment mismatch did not produce a targeted error'
pass 'environment labels cannot cross deployment boundaries'

sync_target=$temporary_dir/production-sync.env
sed \
  -e 's/^AWS_ACCOUNT_ID=.*/AWS_ACCOUNT_ID=<to-be-filled>/' \
  -e 's/^CLOUDFLARE_ACCOUNT_ID=.*/CLOUDFLARE_ACCOUNT_ID=<to-be-filled>/' \
  -e 's#^DATABASE_URL=.*#DATABASE_URL=<to-be-filled>#' \
  "$production_env" >"$sync_target"
printf '%s\n' 'AWS_BUILD_ROLE_ARN=arn:aws:iam::123456789012:role/build' >>"$sync_target"
chmod 600 "$sync_target"
(cd "$temporary_dir" && "$production_sync" "$valid_env" "$sync_target") >"$temporary_dir/production-sync.log"
grep -Fq 'AWS_ACCOUNT_ID=<to-be-filled>' "$sync_target" || fail 'Terraform-owned AWS account was copied from development'
grep -Fq 'CLOUDFLARE_ACCOUNT_ID=0123456789abcdef0123456789abcdef' "$sync_target" || fail 'shared Cloudflare account was not copied'
grep -Fq 'DATABASE_URL=<to-be-filled>' "$sync_target" || fail 'environment-bound database value was copied'
! grep -Fq 'AWS_BUILD_ROLE_ARN=' "$sync_target" || fail 'production build-role configuration was not removed'
pass 'production reconciliation copies only externally shared values'

development_keys=$temporary_dir/development-template.keys
production_keys=$temporary_dir/production-template.keys
awk -F= '/^[A-Z][A-Z0-9_]*=/{print $1}' "$repo_root/deploy/env/development.env.example" | grep -v '^AWS_BUILD_ROLE_ARN$' | sort >"$development_keys"
awk -F= '/^[A-Z][A-Z0-9_]*=/{print $1}' "$repo_root/deploy/env/production.env.example" | sort >"$production_keys"
cmp -s "$development_keys" "$production_keys" || fail 'production template differs from development beyond build-only keys'
! grep -Fq 'AWS_BUILD_ROLE_ARN=' "$repo_root/deploy/env/production.env.example" || fail 'production template contains build-role configuration'
pass 'production template excludes only build-specific configuration'

echo 'GitHub environment contract tests passed.'
