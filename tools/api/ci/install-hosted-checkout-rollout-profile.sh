#!/bin/sh
set -eu

fail() { echo "Hosted checkout rollout profile installation failed: $*" >&2; exit 1; }
usage() { fail 'usage: install-hosted-checkout-rollout-profile.sh [--check] PROFILE ENV_FILE'; }

mode=install
if [ "${1:-}" = --check ]; then
  mode=check
  shift
fi
[ "$#" -eq 2 ] || usage
profile_name=$1
env_file=$2

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repository_root=$(CDPATH= cd -- "$script_dir/../../.." && pwd)
case "$profile_name" in
  00-dormant|00-dormant.env|10-internal-synthetic|10-internal-synthetic.env|20-daybook-development-subscriptions|20-daybook-development-subscriptions.env|30-daybook-development-all-paid|30-daybook-development-all-paid.env) ;;
  *) fail 'profile must be one of the ordered hosted-checkout rollout profiles' ;;
esac
case "$profile_name" in *.env) ;; *) profile_name=$profile_name.env ;; esac
profile="$repository_root/deploy/hosted-checkout/rollout/$profile_name"

[ -f "$profile" ] && [ ! -L "$profile" ] || fail 'rollout profile must be a regular repository file'
[ -f "$env_file" ] && [ ! -L "$env_file" ] && [ -s "$env_file" ] || fail 'target environment must be a non-empty regular file'

for command in awk chmod grep mktemp mv tr; do
  command -v "$command" >/dev/null 2>&1 || fail "missing required command: $command"
done

temporary_dir=$(mktemp -d "${TMPDIR:-/tmp}/billmesh-rollout-profile.XXXXXX")
cleanup() { rm -rf -- "$temporary_dir"; }
trap cleanup EXIT HUP INT TERM
normalized_profile=$temporary_dir/profile.env

allowed='HOSTED_CHECKOUT_ENABLED HOSTED_CHECKOUT_RESPONSE_EMISSION_ENABLED HOSTED_CHECKOUT_UI_ENABLED HOSTED_CHECKOUT_GENERIC_ORCHESTRATION_ENABLED HOSTED_CHECKOUT_PROVIDER HOSTED_CHECKOUT_ROLLOUT_COHORTS'
seen=' '
while IFS= read -r line || [ -n "$line" ]; do
  case "$line" in ''|'#'*) continue ;; *=*) ;; *) fail 'rollout profile contains an invalid line' ;; esac
  key=${line%%=*}
  value=${line#*=}
  case " $allowed " in *" $key "*) ;; *) fail "rollout profile contains unsupported key: $key" ;; esac
  case "$seen" in *" $key "*) fail "rollout profile repeats key: $key" ;; esac
  seen="$seen$key "
  case "$value" in
    \'*\') value=${value#\'}; value=${value%\'} ;;
  esac
  single_line=$(printf '%s' "$value" | tr -d '\015\012')
  [ -n "$value" ] && [ "$single_line" = "$value" ] || fail "$key must contain one non-empty line"
  printf '%s=%s\n' "$key" "$value" >>"$normalized_profile"
done <"$profile"

for key in $allowed; do
  case "$seen" in *" $key "*) ;; *) fail "rollout profile is missing key: $key" ;; esac
done

duplicates=$(awk -F= '/^[A-Z][A-Z0-9_]*=/{if(seen[$1]++) print $1}' "$env_file")
[ -z "$duplicates" ] || fail 'target environment contains duplicate keys'

if [ "$mode" = check ]; then
  while IFS= read -r line; do
    key=${line%%=*}
    expected=${line#*=}
    actual=$(awk -v wanted="$key" 'index($0,wanted "=")==1 {print substr($0,length(wanted)+2); exit}' "$env_file")
    [ "$actual" = "$expected" ] || fail "$key does not match $profile_name"
  done <"$normalized_profile"
  echo "Hosted checkout rollout profile matches: $profile_name"
  exit 0
fi

result=$temporary_dir/environment.env
awk -F= '
  FNR == NR {
    key=$1
    value=substr($0,length(key)+2)
    order[++count]=key
    replacement[key]=value
    next
  }
  /^[A-Z][A-Z0-9_]*=/ {
    key=$1
    if(key in replacement){print key "=" replacement[key]; written[key]=1; next}
  }
  {print}
  END {for(i=1;i<=count;i++) if(!(order[i] in written)) print order[i] "=" replacement[order[i]]}
' "$normalized_profile" "$env_file" >"$result"

append_if_missing() {
  key=$1
  value=$2
  grep -Eq "^${key}=" "$result" || printf '%s=%s\n' "$key" "$value" >>"$result"
}

append_if_missing BILLMESH_ENVIRONMENT development
append_if_missing RAZORPAY_BASE_URL https://api.razorpay.com
append_if_missing RAZORPAY_KEY_ID '<razorpay-test-key-id>'
append_if_missing RAZORPAY_KEY_SECRET '<razorpay-key-secret>'
append_if_missing RAZORPAY_WEBHOOK_SECRET '<razorpay-webhook-secret>'
append_if_missing RAZORPAY_ACCOUNT_ID '<razorpay-account-id>'
append_if_missing HOSTED_CHECKOUT_BASE_URL https://checkout.billme.sh
append_if_missing HOSTED_CHECKOUT_TOKEN_KEY '<base64url-32-byte-hosted-checkout-key>'
append_if_missing HOSTED_CHECKOUT_RETURN_URLS '<registered-hosted-checkout-return-url-json>'

chmod 600 "$result"
mv "$result" "$env_file"
echo "Installed hosted checkout rollout profile: $profile_name"
echo 'Existing provider and hosted-checkout credential values were preserved; validate placeholders before upload.'
