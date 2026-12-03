#!/bin/sh
set -eu

fail() { echo "Billmesh environment validation failed: $*" >&2; exit 1; }
[ "$#" -eq 1 ] || fail 'usage: validate-app-env.sh ENV_FILE'
env_file=$1
[ -f "$env_file" ] && [ ! -L "$env_file" ] || fail 'environment file must be a regular file'
[ -s "$env_file" ] || fail 'environment file is empty'

for command in awk cmp grep iconv jq sort tr wc; do
  command -v "$command" >/dev/null 2>&1 || fail "missing required command: $command"
done

[ "$(wc -c <"$env_file" | tr -d ' ')" -le 65536 ] || fail 'environment file exceeds 64 KiB'
LC_ALL=C tr -d '\000\015' <"$env_file" | cmp -s - "$env_file" || fail 'environment file contains NUL or carriage-return bytes'
iconv -f UTF-8 -t UTF-8 "$env_file" >/dev/null 2>&1 || fail 'environment file is not valid UTF-8'

allowed='BILLMESH_ENVIRONMENT DATABASE_URL DELEGATION_ISSUER DELEGATION_DISCOVERY_URL DELEGATION_AUDIENCE DELEGATION_PROFILE_REFRESH_INTERVAL DELEGATION_PROFILE_MAX_STALENESS WEBHOOK_TIMEOUT WORKER_INTERVAL WEBHOOK_ALLOWED_PRIVATE_HOSTS AUTH_FAILURES_PER_MINUTE MUTATION_RATE_PER_SECOND MUTATION_BURST CONSOLE_APP_ORIGIN ADMIN_APP_ORIGIN BFF_CONSOLE_ISSUER BFF_CONSOLE_CLIENT_ID BFF_CONSOLE_CLIENT_SECRET BFF_CONSOLE_AUDIENCE BFF_CONSOLE_SCOPE BFF_CONSOLE_REDIRECT_URI BFF_CONSOLE_POST_LOGOUT_REDIRECT_URI BFF_CONSOLE_STANDALONE_LOGOUT_URI BFF_ADMIN_ISSUER BFF_ADMIN_CLIENT_ID BFF_ADMIN_CLIENT_SECRET BFF_ADMIN_AUDIENCE BFF_ADMIN_SCOPE BFF_ADMIN_REDIRECT_URI BFF_ADMIN_POST_LOGOUT_REDIRECT_URI BFF_ADMIN_STANDALONE_LOGOUT_URI BFF_SESSION_ENCRYPTION_KEYS BFF_SESSION_IDLE_TTL BFF_SESSION_ABSOLUTE_TTL BFF_LOGIN_TTL BFF_LOGOUT_TTL BFF_REFRESH_SKEW BFF_LOGIN_ATTEMPTS_PER_MINUTE HOSTED_CHECKOUT_ENABLED HOSTED_CHECKOUT_RESPONSE_EMISSION_ENABLED HOSTED_CHECKOUT_UI_ENABLED HOSTED_CHECKOUT_GENERIC_ORCHESTRATION_ENABLED HOSTED_CHECKOUT_PROVIDER HOSTED_CHECKOUT_ROLLOUT_COHORTS HOSTED_CHECKOUT_BASE_URL HOSTED_CHECKOUT_TOKEN_KEY HOSTED_CHECKOUT_RETURN_URLS BILLMESH_API_PUBLIC_HOST BILLMESH_CHECKOUT_PUBLIC_HOST CHECKOUT_ASSET_ORIGIN RAZORPAY_BASE_URL RAZORPAY_KEY_ID RAZORPAY_KEY_SECRET RAZORPAY_CHECKOUT_URL RAZORPAY_WEBHOOK_SECRET RAZORPAY_ACCOUNT_ID RAZORPAY_PREVIOUS_WEBHOOK_SECRET RAZORPAY_PREVIOUS_WEBHOOK_SECRET_EXPIRES_AT SSL_CERT_FILE'
required='BILLMESH_ENVIRONMENT DATABASE_URL DELEGATION_ISSUER DELEGATION_DISCOVERY_URL DELEGATION_AUDIENCE CONSOLE_APP_ORIGIN ADMIN_APP_ORIGIN BFF_CONSOLE_ISSUER BFF_CONSOLE_CLIENT_ID BFF_CONSOLE_CLIENT_SECRET BFF_CONSOLE_AUDIENCE BFF_CONSOLE_REDIRECT_URI BFF_CONSOLE_POST_LOGOUT_REDIRECT_URI BFF_CONSOLE_STANDALONE_LOGOUT_URI BFF_ADMIN_ISSUER BFF_ADMIN_CLIENT_ID BFF_ADMIN_CLIENT_SECRET BFF_ADMIN_AUDIENCE BFF_ADMIN_REDIRECT_URI BFF_ADMIN_POST_LOGOUT_REDIRECT_URI BFF_ADMIN_STANDALONE_LOGOUT_URI BFF_SESSION_ENCRYPTION_KEYS'

awk -v allowed="$allowed" -v required="$required" '
  BEGIN {
    n=split(allowed,a," "); for(i=1;i<=n;i++) permitted[a[i]]=1
    n=split(required,a," "); for(i=1;i<=n;i++) mandatory[a[i]]=1
  }
  {
    separator=index($0,"=")
    if(separator==0){printf "invalid line %d\n",NR > "/dev/stderr"; failed=1; next}
    key=substr($0,1,separator-1); value=substr($0,separator+1)
    if(key !~ /^[A-Z][A-Z0-9_]*$/ || !(key in permitted)){printf "unexpected key on line %d\n",NR > "/dev/stderr"; failed=1}
    if(seen[key]++){printf "duplicate key %s\n",key > "/dev/stderr"; failed=1}
    if(length(value)==0){printf "empty value for %s\n",key > "/dev/stderr"; failed=1}
    lowered=tolower(value)
    if(lowered ~ /<[^>]+>/ || lowered ~ /replace-with/ || lowered ~ /change-me/ || lowered ~ /todo/){printf "placeholder value for %s\n",key > "/dev/stderr"; failed=1}
  }
  END {for(key in mandatory) if(!(key in seen)){printf "missing key %s\n",key > "/dev/stderr"; failed=1}; exit failed}
' "$env_file" || fail 'environment contract failed'

value_for() {
  awk -v wanted="$1" 'index($0,"=")>0 && substr($0,1,index($0,"=")-1)==wanted {print substr($0,index($0,"=")+1); exit}' "$env_file"
}
key_present() { grep -Eq "^$1=" "$env_file"; }
require_https() { case "$(value_for "$1")" in https://?*) ;; *) fail "$1 must be an absolute HTTPS URL" ;; esac; }

case "$(value_for DATABASE_URL)" in postgres://*|postgresql://*) ;; *) fail 'DATABASE_URL must be a PostgreSQL URL' ;; esac
case "$(value_for BILLMESH_ENVIRONMENT)" in development|staging|production) ;; *) fail 'BILLMESH_ENVIRONMENT must be development, staging, or production' ;; esac
for key in DELEGATION_ISSUER DELEGATION_DISCOVERY_URL DELEGATION_AUDIENCE CONSOLE_APP_ORIGIN ADMIN_APP_ORIGIN BFF_CONSOLE_ISSUER BFF_CONSOLE_REDIRECT_URI BFF_CONSOLE_POST_LOGOUT_REDIRECT_URI BFF_CONSOLE_STANDALONE_LOGOUT_URI BFF_ADMIN_ISSUER BFF_ADMIN_REDIRECT_URI BFF_ADMIN_POST_LOGOUT_REDIRECT_URI BFF_ADMIN_STANDALONE_LOGOUT_URI; do
  require_https "$key"
done

for realm in CONSOLE ADMIN; do
  redirect=$(value_for "BFF_${realm}_REDIRECT_URI")
  logout=$(value_for "BFF_${realm}_POST_LOGOUT_REDIRECT_URI")
  lower=$(printf '%s' "$realm" | tr '[:upper:]' '[:lower:]')
  case "$redirect" in */api/v1/auth/$lower/callback) ;; *) fail "BFF_${realm}_REDIRECT_URI has the wrong callback path" ;; esac
  case "$logout" in */api/v1/auth/$lower/logout/callback) ;; *) fail "BFF_${realm}_POST_LOGOUT_REDIRECT_URI has the wrong callback path" ;; esac
done

printf '%s\n' "$(value_for BFF_SESSION_ENCRYPTION_KEYS)" | grep -Eq '^[A-Za-z0-9_-]+:[A-Za-z0-9_-]{43}(,[A-Za-z0-9_-]+:[A-Za-z0-9_-]{43})*$' || fail 'BFF_SESSION_ENCRYPTION_KEYS must contain base64url 32-byte keys'

hosted_checkout_enabled=false
if key_present HOSTED_CHECKOUT_ENABLED; then
  hosted_checkout_enabled=$(value_for HOSTED_CHECKOUT_ENABLED)
  case "$hosted_checkout_enabled" in true|false) ;; *) fail 'HOSTED_CHECKOUT_ENABLED must be true or false' ;; esac
fi

for key in HOSTED_CHECKOUT_RESPONSE_EMISSION_ENABLED HOSTED_CHECKOUT_UI_ENABLED HOSTED_CHECKOUT_GENERIC_ORCHESTRATION_ENABLED; do
  if key_present "$key"; then
    case "$(value_for "$key")" in true|false) ;; *) fail "$key must be true or false" ;; esac
  fi
done

hosted_rollout_configured=false
for key in HOSTED_CHECKOUT_RESPONSE_EMISSION_ENABLED HOSTED_CHECKOUT_UI_ENABLED HOSTED_CHECKOUT_GENERIC_ORCHESTRATION_ENABLED HOSTED_CHECKOUT_PROVIDER HOSTED_CHECKOUT_ROLLOUT_COHORTS; do
  key_present "$key" && hosted_rollout_configured=true
done
if key_present HOSTED_CHECKOUT_PROVIDER; then
  printf '%s\n' "$(value_for HOSTED_CHECKOUT_PROVIDER)" | grep -Eq '^[a-z][a-z0-9_-]{0,63}$' || fail 'HOSTED_CHECKOUT_PROVIDER must be a normalized provider name'
fi
if [ "$hosted_rollout_configured" = true ]; then
  emit_responses=$(value_for HOSTED_CHECKOUT_RESPONSE_EMISSION_ENABLED)
  serve_ui=$(value_for HOSTED_CHECKOUT_UI_ENABLED)
  generic_orchestration=$(value_for HOSTED_CHECKOUT_GENERIC_ORCHESTRATION_ENABLED)
  if [ "$emit_responses" = true ] && { [ "$serve_ui" != true ] || [ "$generic_orchestration" != true ]; }; then
    fail 'hosted checkout response emission requires the hosted UI and generic orchestration'
  fi
  if [ "$generic_orchestration" = true ] && ! key_present HOSTED_CHECKOUT_PROVIDER; then
    fail 'HOSTED_CHECKOUT_PROVIDER is required when generic orchestration is enabled'
  fi
fi
if key_present HOSTED_CHECKOUT_ROLLOUT_COHORTS; then
  selected_provider=$(value_for HOSTED_CHECKOUT_PROVIDER)
  printf '%s\n' "$(value_for HOSTED_CHECKOUT_ROLLOUT_COHORTS)" | jq -e --arg provider "$selected_provider" '
    def normalized: type == "string" and length > 0 and (gsub("^\\s+|\\s+$"; "") == .);
    type == "array" and
    ([.[].name] | length == (unique | length)) and
    all(.[ ];
      ((keys - ["application", "cohort_basis_points", "currencies", "environment", "name", "provider", "purposes"]) | length == 0) and
      (.name | normalized) and (.application | normalized) and (.environment | normalized) and
      (.provider | . == $provider and test("^[a-z][a-z0-9_-]{0,63}$")) and
      (.cohort_basis_points | type == "number" and floor == . and . >= 1 and . <= 10000) and
      (.purposes | type == "array" and length > 0 and length == (unique | length) and all(. == "subscription_transition" or . == "credit_pack_purchase")) and
      ((.currencies // []) | type == "array" and length == (unique | length) and all(test("^[A-Z]{3}$")))
    )
  ' >/dev/null || fail 'HOSTED_CHECKOUT_ROLLOUT_COHORTS must be a valid rollout cohort JSON array'
fi
if [ "$hosted_checkout_enabled" = true ]; then
  key_present HOSTED_CHECKOUT_BASE_URL || fail 'HOSTED_CHECKOUT_BASE_URL is required when hosted checkout is enabled'
  key_present HOSTED_CHECKOUT_TOKEN_KEY || fail 'HOSTED_CHECKOUT_TOKEN_KEY is required when hosted checkout is enabled'
  key_present HOSTED_CHECKOUT_RETURN_URLS || fail 'HOSTED_CHECKOUT_RETURN_URLS is required when hosted checkout is enabled'
  require_https HOSTED_CHECKOUT_BASE_URL
  printf '%s\n' "$(value_for HOSTED_CHECKOUT_TOKEN_KEY)" | grep -Eq '^[A-Za-z0-9_-]{43,}$' || fail 'HOSTED_CHECKOUT_TOKEN_KEY must be an unpadded base64url key of at least 32 bytes'
  [ "$(value_for HOSTED_CHECKOUT_RETURN_URLS)" != '[]' ] || fail 'HOSTED_CHECKOUT_RETURN_URLS must not be empty when hosted checkout is enabled'
  if key_present BILLMESH_API_PUBLIC_HOST || key_present BILLMESH_CHECKOUT_PUBLIC_HOST; then
    for key in BILLMESH_API_PUBLIC_HOST BILLMESH_CHECKOUT_PUBLIC_HOST; do
      key_present "$key" || fail "$key must be configured with both public hosts"
      printf '%s\n' "$(value_for "$key")" | grep -Eq '^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$' || fail "$key must be a normalized hostname"
    done
    [ "$(value_for BILLMESH_API_PUBLIC_HOST)" != "$(value_for BILLMESH_CHECKOUT_PUBLIC_HOST)" ] || fail 'API and checkout public hosts must be different'
  fi
  key_present CHECKOUT_ASSET_ORIGIN && require_https CHECKOUT_ASSET_ORIGIN
fi

payment_keys='RAZORPAY_BASE_URL RAZORPAY_KEY_ID RAZORPAY_KEY_SECRET RAZORPAY_WEBHOOK_SECRET'
payment_count=0
for key in $payment_keys; do key_present "$key" && payment_count=$((payment_count + 1)); done
[ "$payment_count" -eq 0 ] || [ "$payment_count" -eq 4 ] || fail 'Razorpay core configuration must be omitted or configured completely'
if [ "$hosted_checkout_enabled" = true ] && [ "$payment_count" -ne 4 ]; then
  fail 'hosted checkout requires complete Razorpay core configuration'
fi
if key_present RAZORPAY_CHECKOUT_URL && [ "$payment_count" -ne 4 ]; then
  fail 'RAZORPAY_CHECKOUT_URL requires complete Razorpay core configuration'
fi
if key_present RAZORPAY_ACCOUNT_ID && [ "$payment_count" -ne 4 ]; then
  fail 'RAZORPAY_ACCOUNT_ID requires complete Razorpay core configuration'
fi
if key_present RAZORPAY_PREVIOUS_WEBHOOK_SECRET && ! key_present RAZORPAY_PREVIOUS_WEBHOOK_SECRET_EXPIRES_AT; then
  fail 'RAZORPAY_PREVIOUS_WEBHOOK_SECRET requires RAZORPAY_PREVIOUS_WEBHOOK_SECRET_EXPIRES_AT'
fi
if key_present RAZORPAY_PREVIOUS_WEBHOOK_SECRET_EXPIRES_AT && ! key_present RAZORPAY_PREVIOUS_WEBHOOK_SECRET; then
  fail 'RAZORPAY_PREVIOUS_WEBHOOK_SECRET_EXPIRES_AT requires RAZORPAY_PREVIOUS_WEBHOOK_SECRET'
fi
if key_present RAZORPAY_PREVIOUS_WEBHOOK_SECRET && [ "$payment_count" -ne 4 ]; then
  fail 'Razorpay webhook secret rotation requires complete Razorpay core configuration'
fi
if key_present RAZORPAY_PREVIOUS_WEBHOOK_SECRET_EXPIRES_AT; then
  printf '%s\n' "$(value_for RAZORPAY_PREVIOUS_WEBHOOK_SECRET_EXPIRES_AT)" | grep -Eq '^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?(Z|[+-][0-9]{2}:[0-9]{2})$' || fail 'RAZORPAY_PREVIOUS_WEBHOOK_SECRET_EXPIRES_AT must use RFC3339'
fi
if [ "$payment_count" -eq 4 ]; then
  require_https RAZORPAY_BASE_URL
  key_id=$(value_for RAZORPAY_KEY_ID)
  case "$(value_for BILLMESH_ENVIRONMENT):$key_id" in
    production:rzp_live_*) ;;
    development:rzp_test_*|staging:rzp_test_*) ;;
    production:*) fail 'production requires an rzp_live_ Razorpay key' ;;
    *) fail 'non-production requires an rzp_test_ Razorpay key' ;;
  esac
  [ "$(value_for RAZORPAY_KEY_SECRET)" != "$(value_for RAZORPAY_WEBHOOK_SECRET)" ] || fail 'RAZORPAY_KEY_SECRET and RAZORPAY_WEBHOOK_SECRET must be distinct'
  if [ "$(value_for BILLMESH_ENVIRONMENT)" = production ]; then
    [ "$(value_for RAZORPAY_BASE_URL)" = 'https://api.razorpay.com' ] || fail 'production RAZORPAY_BASE_URL must be https://api.razorpay.com'
    key_present RAZORPAY_ACCOUNT_ID || fail 'production requires RAZORPAY_ACCOUNT_ID'
    printf '%s\n' "$(value_for RAZORPAY_ACCOUNT_ID)" | grep -Eq '^acc_.+' || fail 'production RAZORPAY_ACCOUNT_ID must be a Razorpay account identifier'
  fi
fi
if key_present RAZORPAY_PREVIOUS_WEBHOOK_SECRET; then
  previous_secret=$(value_for RAZORPAY_PREVIOUS_WEBHOOK_SECRET)
  [ "$previous_secret" != "$(value_for RAZORPAY_WEBHOOK_SECRET)" ] || fail 'RAZORPAY_PREVIOUS_WEBHOOK_SECRET must differ from RAZORPAY_WEBHOOK_SECRET'
  [ "$previous_secret" != "$(value_for RAZORPAY_KEY_SECRET)" ] || fail 'RAZORPAY_PREVIOUS_WEBHOOK_SECRET must differ from RAZORPAY_KEY_SECRET'
fi
if key_present RAZORPAY_CHECKOUT_URL; then
  require_https RAZORPAY_CHECKOUT_URL
fi

echo 'Billmesh environment validation passed.'
