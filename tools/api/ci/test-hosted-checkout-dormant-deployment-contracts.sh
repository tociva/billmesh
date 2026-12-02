#!/bin/sh
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repository_root=$(CDPATH= cd -- "$script_dir/../../.." && pwd)
verifier="$script_dir/verify-hosted-checkout-dormant-deployment.sh"
workflow="$repository_root/.github/workflows/api-development-deploy.yml"
temporary_dir=$(mktemp -d "${TMPDIR:-/tmp}/billmesh-dormant-deployment.XXXXXX")
cleanup() { rm -rf -- "$temporary_dir"; }
trap cleanup EXIT HUP INT TERM

fail() { echo "FAIL: $*" >&2; exit 1; }
expect_invalid() {
  name=$1
  env_file=$2
  readiness_file=${3:-}
  if [ -n "$readiness_file" ]; then
    "$verifier" "$env_file" "$readiness_file" >"$temporary_dir/output.log" 2>&1 && fail "$name unexpectedly passed"
  else
    "$verifier" "$env_file" >"$temporary_dir/output.log" 2>&1 && fail "$name unexpectedly passed"
  fi
  echo "PASS: $name"
}

environment="$temporary_dir/dormant.env"
cat >"$environment" <<'EOF'
BILLMESH_ENVIRONMENT=development
HOSTED_CHECKOUT_ENABLED=true
HOSTED_CHECKOUT_RESPONSE_EMISSION_ENABLED=false
HOSTED_CHECKOUT_UI_ENABLED=false
HOSTED_CHECKOUT_GENERIC_ORCHESTRATION_ENABLED=false
HOSTED_CHECKOUT_PROVIDER=razorpay
HOSTED_CHECKOUT_ROLLOUT_COHORTS=[]
EOF

readiness="$temporary_dir/readiness.json"
cat >"$readiness" <<'EOF'
{"status":"ready","capabilities":{"hosted_checkout":"enabled"},"payment_adapters":[{"provider":"razorpay","environment":"development","contract_version":"v1","enabled":true,"healthy":true}]}
EOF

"$verifier" "$environment" >/dev/null || fail 'dormant deployment configuration was rejected'
"$verifier" "$environment" "$readiness" >/dev/null || fail 'dormant post-deployment evidence was rejected'
echo 'PASS: dormant deployment configuration and readiness evidence'

unsafe="$temporary_dir/unsafe.env"
sed 's/HOSTED_CHECKOUT_RESPONSE_EMISSION_ENABLED=false/HOSTED_CHECKOUT_RESPONSE_EMISSION_ENABLED=true/' "$environment" >"$unsafe"
expect_invalid 'response emission enabled during dormant deployment' "$unsafe"

active_cohort="$temporary_dir/active-cohort.env"
sed 's/HOSTED_CHECKOUT_ROLLOUT_COHORTS=\[\]/HOSTED_CHECKOUT_ROLLOUT_COHORTS=[{"name":"unexpected"}]/' "$environment" >"$active_cohort"
expect_invalid 'non-empty cohort during dormant deployment' "$active_cohort"

unhealthy="$temporary_dir/unhealthy.json"
sed 's/"healthy":true/"healthy":false/' "$readiness" >"$unhealthy"
expect_invalid 'unhealthy provider after dormant deployment' "$environment" "$unhealthy"

grep -Fq 'hosted_checkout_rollout:' "$workflow" || fail 'deployment workflow does not require rollout intent'
grep -Fq 'verify-hosted-checkout-dormant-deployment.sh "${app_env}"' "$workflow" || fail 'deployment workflow does not validate the dormant profile before mutation'
grep -Fq 'verify-hosted-checkout-dormant-deployment.sh "${APP_ENV_FILE}" "${readiness_file}"' "$workflow" || fail 'deployment workflow does not verify dormant readiness after rollout'
helm_line=$(grep -n 'helm upgrade --install billmesh-api' "$workflow" | cut -d: -f1)
verification_line=$(grep -n 'verify-hosted-checkout-dormant-deployment.sh "${APP_ENV_FILE}" "${readiness_file}"' "$workflow" | cut -d: -f1)
[ -n "$helm_line" ] && [ -n "$verification_line" ] && [ "$verification_line" -gt "$helm_line" ] || fail 'post-deployment verification must follow the blocking migration and Helm rollout'
echo 'PASS: deployment workflow gates and verifies dormant rollout intent'

echo 'Hosted checkout dormant deployment contract tests passed.'
