#!/bin/sh
set -eu

fail() { echo "Hosted checkout dormant deployment verification failed: $*" >&2; exit 1; }
usage() { fail 'usage: verify-hosted-checkout-dormant-deployment.sh ENV_FILE [READINESS_JSON]'; }

[ "$#" -ge 1 ] && [ "$#" -le 2 ] || usage
env_file=$1
readiness_file=${2:-}
[ -f "$env_file" ] && [ ! -L "$env_file" ] && [ -s "$env_file" ] || fail 'environment file must be a non-empty regular file'

for command in awk grep jq; do
  command -v "$command" >/dev/null 2>&1 || fail "missing required command: $command"
done

value_for() {
  awk -v wanted="$1" 'index($0,"=")>0 && substr($0,1,index($0,"=")-1)==wanted {print substr($0,index($0,"=")+1); exit}' "$env_file"
}
require_value() {
  key=$1
  expected=$2
  actual=$(value_for "$key")
  [ "$actual" = "$expected" ] || fail "$key does not match the dormant profile"
}

require_value HOSTED_CHECKOUT_ENABLED true
require_value HOSTED_CHECKOUT_RESPONSE_EMISSION_ENABLED false
require_value HOSTED_CHECKOUT_UI_ENABLED false
require_value HOSTED_CHECKOUT_GENERIC_ORCHESTRATION_ENABLED false

provider=$(value_for HOSTED_CHECKOUT_PROVIDER)
printf '%s\n' "$provider" | grep -Eq '^[a-z][a-z0-9_-]{0,63}$' || fail 'HOSTED_CHECKOUT_PROVIDER is missing or invalid'
printf '%s\n' "$(value_for HOSTED_CHECKOUT_ROLLOUT_COHORTS)" | jq -e 'type == "array" and length == 0' >/dev/null ||
  fail 'HOSTED_CHECKOUT_ROLLOUT_COHORTS must be an explicit empty array'

if [ -z "$readiness_file" ]; then
  echo 'Hosted checkout dormant deployment configuration passed.'
  exit 0
fi

[ -f "$readiness_file" ] && [ ! -L "$readiness_file" ] && [ -s "$readiness_file" ] || fail 'readiness evidence must be a non-empty regular file'
environment=$(value_for BILLMESH_ENVIRONMENT)
jq -e --arg provider "$provider" --arg environment "$environment" '
  .status == "ready" and
  .capabilities.hosted_checkout == "enabled" and
  ([.payment_adapters[] |
    select(.provider == $provider and .environment == $environment and
      .contract_version == "v1" and .enabled == true and .healthy == true)] | length == 1)
' "$readiness_file" >/dev/null || fail 'public readiness does not show the configured healthy adapter'

echo 'Hosted checkout dormant deployment verification passed.'
