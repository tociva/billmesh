#!/bin/sh
set -eu

fail() { echo "Billmesh environment upload failed: $*" >&2; exit 1; }
usage() { echo "usage: $0 development|production [--check|--generate|--replace] [ENV_FILE] [OUTPUT_DIR]" >&2; exit 2; }

[ "$#" -ge 1 ] || usage
environment=$1
shift
case "$environment" in
  development|production) ;;
  *) fail 'environment must be development or production' ;;
esac

mode=upload
case "${1:-}" in
  --check) mode=check; shift ;;
  --generate) mode=generate; shift ;;
  --replace) mode=replace; shift ;;
esac
[ "$#" -le 2 ] || usage

env_file=${1:-tmp/$environment.env}
output_dir=${2:-tmp/github-environments/$environment}
[ -f "$env_file" ] && [ ! -L "$env_file" ] || fail "$env_file must be a regular file"
script_dir=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
api_environment="billmesh-$environment-api"
admin_environment="$environment-admin"

for command in awk grep mktemp openssl; do command -v "$command" >/dev/null 2>&1 || fail "missing command: $command"; done

ecr_variables='AWS_ACCOUNT_ID AWS_REGION AWS_BUILD_ROLE_ARN ECR_REPOSITORY'
deployment_variables='AWS_ACCOUNT_ID AWS_REGION AWS_DEPLOY_ROLE_ARN ECR_REPOSITORY KUBE_NAMESPACE API_HOSTNAME CHECKOUT_HOSTNAME KUBERNETES_ACCESS_HOSTNAME POSTGRES_CA_SECRET_NAME POSTGRES_CA_SECRET_KEY OUTBOUND_CA_SECRET_NAME OUTBOUND_CA_SECRET_KEY'
deployment_secrets='KUBECONFIG_BASE64 CLOUDFLARE_ACCESS_CLIENT_ID CLOUDFLARE_ACCESS_CLIENT_SECRET'
runtime_variables='BILLMESH_ENVIRONMENT DATABASE_SCHEMA DELEGATION_ISSUER DELEGATION_DISCOVERY_URL DELEGATION_AUDIENCE DELEGATION_PROFILE_REFRESH_INTERVAL DELEGATION_PROFILE_MAX_STALENESS WEBHOOK_TIMEOUT WORKER_INTERVAL WEBHOOK_ALLOWED_PRIVATE_HOSTS AUTH_FAILURES_PER_MINUTE MUTATION_RATE_PER_SECOND MUTATION_BURST CONSOLE_APP_ORIGIN ADMIN_APP_ORIGIN BFF_CONSOLE_ISSUER BFF_CONSOLE_CLIENT_ID BFF_CONSOLE_AUDIENCE BFF_CONSOLE_SCOPE BFF_CONSOLE_REDIRECT_URI BFF_CONSOLE_POST_LOGOUT_REDIRECT_URI BFF_CONSOLE_STANDALONE_LOGOUT_URI BFF_ADMIN_ISSUER BFF_ADMIN_CLIENT_ID BFF_ADMIN_AUDIENCE BFF_ADMIN_SCOPE BFF_ADMIN_REDIRECT_URI BFF_ADMIN_POST_LOGOUT_REDIRECT_URI BFF_ADMIN_STANDALONE_LOGOUT_URI BFF_SESSION_IDLE_TTL BFF_SESSION_ABSOLUTE_TTL BFF_LOGIN_TTL BFF_LOGOUT_TTL BFF_REFRESH_SKEW BFF_LOGIN_ATTEMPTS_PER_MINUTE RAZORPAY_BASE_URL RAZORPAY_ACCOUNT_ID RAZORPAY_PREVIOUS_WEBHOOK_SECRET_EXPIRES_AT RAZORPAY_RAW_PAYLOAD_RETENTION SSL_CERT_FILE'
runtime_secrets='DATABASE_URL BFF_CONSOLE_CLIENT_SECRET BFF_ADMIN_CLIENT_SECRET BFF_SESSION_ENCRYPTION_KEYS RAZORPAY_KEY_ID RAZORPAY_KEY_SECRET RAZORPAY_WEBHOOK_SECRET RAZORPAY_PREVIOUS_WEBHOOK_SECRET'
admin_variables='AUTH_BFF_BASE_URL API_BASE_URL ADMIN_PUBLIC_URL CF_WORKER_NAME CLOUDFLARE_ACCOUNT_ID'
admin_source_secrets='CLOUDFLARE_ADMIN_WORKER_API_TOKEN'
allowed_keys="$deployment_variables $deployment_secrets $runtime_variables $runtime_secrets $admin_variables $admin_source_secrets"
required_keys='AWS_ACCOUNT_ID AWS_REGION AWS_DEPLOY_ROLE_ARN ECR_REPOSITORY KUBE_NAMESPACE API_HOSTNAME CHECKOUT_HOSTNAME KUBERNETES_ACCESS_HOSTNAME KUBECONFIG_BASE64 CLOUDFLARE_ACCESS_CLIENT_ID CLOUDFLARE_ACCESS_CLIENT_SECRET BILLMESH_ENVIRONMENT DATABASE_URL DATABASE_SCHEMA DELEGATION_ISSUER DELEGATION_DISCOVERY_URL DELEGATION_AUDIENCE CONSOLE_APP_ORIGIN ADMIN_APP_ORIGIN BFF_CONSOLE_ISSUER BFF_CONSOLE_CLIENT_ID BFF_CONSOLE_CLIENT_SECRET BFF_CONSOLE_AUDIENCE BFF_CONSOLE_REDIRECT_URI BFF_CONSOLE_POST_LOGOUT_REDIRECT_URI BFF_CONSOLE_STANDALONE_LOGOUT_URI BFF_ADMIN_ISSUER BFF_ADMIN_CLIENT_ID BFF_ADMIN_CLIENT_SECRET BFF_ADMIN_AUDIENCE BFF_ADMIN_REDIRECT_URI BFF_ADMIN_POST_LOGOUT_REDIRECT_URI BFF_ADMIN_STANDALONE_LOGOUT_URI BFF_SESSION_ENCRYPTION_KEYS RAZORPAY_BASE_URL RAZORPAY_KEY_ID RAZORPAY_KEY_SECRET RAZORPAY_WEBHOOK_SECRET AUTH_BFF_BASE_URL API_BASE_URL ADMIN_PUBLIC_URL CF_WORKER_NAME CLOUDFLARE_ACCOUNT_ID CLOUDFLARE_ADMIN_WORKER_API_TOKEN'
if [ "$environment" = development ]; then
  allowed_keys="$ecr_variables $allowed_keys"
  required_keys="AWS_BUILD_ROLE_ARN $required_keys"
fi

temporary_dir=$(mktemp -d "${TMPDIR:-/tmp}/billmesh-$environment-github-env.XXXXXX")
cleanup() { rm -rf "$temporary_dir"; }
trap cleanup EXIT HUP INT TERM

ecr_name=ecr-build.vars.env
deployment_variables_name="$api_environment.deployment.vars.env"
deployment_secrets_name="$api_environment.deployment.secrets.env"
runtime_variables_name="$api_environment.runtime.vars.env"
runtime_secrets_name="$api_environment.runtime.secrets.env"
admin_variables_name="$admin_environment.vars.env"
admin_secrets_name="$admin_environment.secrets.env"
ecr_file=$temporary_dir/$ecr_name
deployment_variables_file=$temporary_dir/$deployment_variables_name
deployment_secrets_file=$temporary_dir/$deployment_secrets_name
runtime_variables_file=$temporary_dir/$runtime_variables_name
runtime_secrets_file=$temporary_dir/$runtime_secrets_name
admin_variables_file=$temporary_dir/$admin_variables_name
admin_secrets_file=$temporary_dir/$admin_secrets_name
app_env_file=$temporary_dir/application.env
kubeconfig_file=$temporary_dir/kubeconfig.yaml

generated_files="$deployment_variables_file $deployment_secrets_file $runtime_variables_file $runtime_secrets_file $admin_variables_file $admin_secrets_file"
[ "$environment" = production ] || generated_files="$ecr_file $generated_files"
for generated_file in $generated_files; do
  echo "# Generated from tmp/$environment.env; do not edit." >"$generated_file"
  chmod 600 "$generated_file"
done
: >"$kubeconfig_file"
chmod 600 "$kubeconfig_file"

contains_key() { case " $1 " in *" $2 "*) return 0 ;; *) return 1 ;; esac; }
key_present() { case "$seen_keys" in *" $1 "*) return 0 ;; *) return 1 ;; esac; }
value_for() { awk -v wanted="$1" 'index($0,"=")>0 && substr($0,1,index($0,"=")-1)==wanted {print substr($0,index($0,"=")+1); exit}' "$env_file"; }

seen_keys=' '
while IFS= read -r line || [ -n "$line" ]; do
  case "$line" in ''|'#'*) continue ;; esac
  case "$line" in *=*) ;; *) fail "invalid line in $env_file" ;; esac
  key=${line%%=*}
  value=${line#*=}
  printf '%s' "$key" | grep -Eq '^[A-Z][A-Z0-9_]*$' || fail "invalid key: $key"
  contains_key "$allowed_keys" "$key" || fail "unexpected key: $key"
  key_present "$key" && fail "duplicate key: $key"
  seen_keys="$seen_keys$key "
  [ -n "$value" ] || fail "$key is empty"
  case "$value" in *'<'*'>'*|*replace-with*|*change-me*|*TODO*) fail "$key still contains a placeholder" ;; esac

  if [ "$environment" = development ] && contains_key "$ecr_variables" "$key"; then
    printf '%s=%s\n' "$key" "$value" >>"$ecr_file"
  fi
  contains_key "$deployment_variables" "$key" && printf '%s=%s\n' "$key" "$value" >>"$deployment_variables_file"
  contains_key "$deployment_secrets" "$key" && printf '%s=%s\n' "$key" "$value" >>"$deployment_secrets_file"
  contains_key "$runtime_variables" "$key" && printf '%s=%s\n' "$key" "$value" >>"$runtime_variables_file"
  contains_key "$runtime_secrets" "$key" && printf '%s=%s\n' "$key" "$value" >>"$runtime_secrets_file"
  contains_key "$admin_variables" "$key" && printf '%s=%s\n' "$key" "$value" >>"$admin_variables_file"
  contains_key "$admin_source_secrets" "$key" && printf 'CLOUDFLARE_API_TOKEN=%s\n' "$value" >>"$admin_secrets_file"
done <"$env_file"

[ "$(value_for BILLMESH_ENVIRONMENT)" = "$environment" ] || fail "BILLMESH_ENVIRONMENT must be $environment"
[ "$(value_for KUBE_NAMESPACE)" = "billmesh-$environment" ] || fail "KUBE_NAMESPACE must be billmesh-$environment"
for key in $required_keys; do key_present "$key" || fail "$key is missing"; done
if [ "$environment" = production ]; then
  expected_api_hostname=api.billme.sh
  expected_checkout_hostname=checkout.billme.sh
  expected_console_origin=https://console.billme.sh
  expected_admin_origin=https://admin.billme.sh
  expected_admin_worker=admin-billmesh-ui-prod
else
  expected_api_hostname=api-dev.billme.sh
  expected_checkout_hostname=checkout-dev.billme.sh
  expected_console_origin=https://console-dev.billme.sh
  expected_admin_origin=https://admin-dev.billme.sh
  expected_admin_worker=admin-billmesh-ui-dev
fi
[ "$(value_for API_HOSTNAME)" = "$expected_api_hostname" ] || fail "API_HOSTNAME must be $expected_api_hostname"
[ "$(value_for CHECKOUT_HOSTNAME)" = "$expected_checkout_hostname" ] || fail "CHECKOUT_HOSTNAME must be $expected_checkout_hostname"
[ "$(value_for CONSOLE_APP_ORIGIN)" = "$expected_console_origin" ] || fail "CONSOLE_APP_ORIGIN must be $expected_console_origin"
[ "$(value_for ADMIN_APP_ORIGIN)" = "$expected_admin_origin" ] || fail "ADMIN_APP_ORIGIN must be $expected_admin_origin"
[ "$(value_for DELEGATION_AUDIENCE)" = "https://$expected_api_hostname" ] || fail "DELEGATION_AUDIENCE must target $expected_api_hostname"
[ "$(value_for BFF_CONSOLE_REDIRECT_URI)" = "https://$expected_api_hostname/api/v1/auth/console/callback" ] || fail 'BFF_CONSOLE_REDIRECT_URI must target the selected API environment'
[ "$(value_for BFF_ADMIN_REDIRECT_URI)" = "https://$expected_api_hostname/api/v1/auth/admin/callback" ] || fail 'BFF_ADMIN_REDIRECT_URI must target the selected API environment'

require_complete_pair() {
  first=$1
  second=$2
  if key_present "$first" || key_present "$second"; then
    key_present "$first" && key_present "$second" || fail "$first and $second must be configured together"
  fi
}
require_complete_pair POSTGRES_CA_SECRET_NAME POSTGRES_CA_SECRET_KEY
require_complete_pair OUTBOUND_CA_SECRET_NAME OUTBOUND_CA_SECRET_KEY

printf '%s' "$(value_for AWS_ACCOUNT_ID)" | grep -Eq '^[0-9]{12}$' || fail 'AWS_ACCOUNT_ID must contain 12 digits'
printf '%s' "$(value_for AWS_REGION)" | grep -Eq '^[a-z0-9-]+$' || fail 'AWS_REGION is invalid'
printf '%s' "$(value_for ECR_REPOSITORY)" | grep -Eq '^[a-z0-9][a-z0-9._/-]*$' || fail 'ECR_REPOSITORY is invalid'
printf '%s' "$(value_for API_HOSTNAME)" | grep -Eq '^[a-z0-9.-]+$' || fail 'API_HOSTNAME is invalid'
printf '%s' "$(value_for CHECKOUT_HOSTNAME)" | grep -Eq '^[a-z0-9.-]+$' || fail 'CHECKOUT_HOSTNAME is invalid'
[ "$(value_for API_HOSTNAME)" != "$(value_for CHECKOUT_HOSTNAME)" ] || fail 'API_HOSTNAME and CHECKOUT_HOSTNAME must be different'
printf '%s' "$(value_for KUBERNETES_ACCESS_HOSTNAME)" | grep -Eq '^[A-Za-z0-9.-]+$' || fail 'KUBERNETES_ACCESS_HOSTNAME is invalid'

expected_api_base_url="https://$(value_for API_HOSTNAME)/api/v1"
[ "$(value_for API_BASE_URL)" = "$expected_api_base_url" ] || fail "API_BASE_URL must be $expected_api_base_url"
[ "$(value_for AUTH_BFF_BASE_URL)" = "$expected_api_base_url/auth/admin" ] || fail "AUTH_BFF_BASE_URL must be $expected_api_base_url/auth/admin"
[ "$(value_for ADMIN_PUBLIC_URL)" = "$(value_for ADMIN_APP_ORIGIN)" ] || fail 'ADMIN_PUBLIC_URL must match ADMIN_APP_ORIGIN'
[ "$(value_for CF_WORKER_NAME)" = "$expected_admin_worker" ] || fail "CF_WORKER_NAME must be $expected_admin_worker"
printf '%s' "$(value_for CLOUDFLARE_ACCOUNT_ID)" | grep -Eq '^[A-Fa-f0-9]{32}$' || fail 'CLOUDFLARE_ACCOUNT_ID must contain 32 hexadecimal characters'
printf '%s' "$(value_for CLOUDFLARE_ADMIN_WORKER_API_TOKEN)" | grep -Eq '^[A-Za-z0-9_-]{20,}$' || fail 'CLOUDFLARE_ADMIN_WORKER_API_TOKEN has an unexpected format'

printf '%s' "$(value_for KUBECONFIG_BASE64)" | openssl base64 -d -A >"$kubeconfig_file" 2>/dev/null || fail 'KUBECONFIG_BASE64 is not valid base64'
grep -Fq 'apiVersion: v1' "$kubeconfig_file" || fail 'KUBECONFIG_BASE64 does not decode to a kubeconfig'
grep -Fq 'server: https://127.0.0.1:6443' "$kubeconfig_file" || fail 'restricted kubeconfig must use https://127.0.0.1:6443'
printf '%s' "$(value_for CLOUDFLARE_ACCESS_CLIENT_ID)" | grep -Eq '^[A-Za-z0-9_-]+\.access$' || fail 'CLOUDFLARE_ACCESS_CLIENT_ID has an unexpected format'

grep -v '^#' "$runtime_variables_file" >"$app_env_file"
grep -v '^#' "$runtime_secrets_file" >>"$app_env_file"
"$script_dir/../kubernetes/validate-app-env.sh" "$app_env_file" >/dev/null

[ ! -L "$output_dir" ] || fail "$output_dir must not be a symbolic link"
mkdir -p "$output_dir"
output_names="$deployment_variables_name $deployment_secrets_name $runtime_variables_name $runtime_secrets_name $admin_variables_name $admin_secrets_name"
[ "$environment" = production ] || output_names="$ecr_name $output_names"
for output_name in $output_names; do
  [ ! -L "$output_dir/$output_name" ] || fail "$output_dir/$output_name must not be a symbolic link"
  mv "$temporary_dir/$output_name" "$output_dir/$output_name"
done

if [ "$environment" = production ]; then
  echo "Generated $api_environment and $admin_environment files in $output_dir."
else
  echo "Generated ecr-build, $api_environment, and $admin_environment files in $output_dir."
fi
if [ "$mode" = check ] || [ "$mode" = generate ]; then
  echo "Validated $environment environment: $env_file"
  exit 0
fi

command -v gh >/dev/null 2>&1 || fail 'GitHub CLI is not installed'
gh auth status >/dev/null

if [ "$mode" = replace ]; then
  replace_environments="$api_environment $admin_environment"
  [ "$environment" = production ] || replace_environments="ecr-build $replace_environments"
  for github_environment in $replace_environments; do
    for name in $(gh variable list --env "$github_environment" --json name --jq '.[].name'); do gh variable delete "$name" --env "$github_environment"; done
    for name in $(gh secret list --env "$github_environment" --json name --jq '.[].name'); do gh secret delete "$name" --env "$github_environment"; done
  done
fi

[ "$environment" = production ] || gh variable set --env ecr-build --env-file "$output_dir/$ecr_name"
gh variable set --env "$api_environment" --env-file "$output_dir/$deployment_variables_name"
gh variable set --env "$api_environment" --env-file "$output_dir/$runtime_variables_name"
gh secret set --env "$api_environment" --env-file "$output_dir/$deployment_secrets_name"
gh secret set --env "$api_environment" --env-file "$output_dir/$runtime_secrets_name"
gh variable set --env "$admin_environment" --env-file "$output_dir/$admin_variables_name"
gh secret set --env "$admin_environment" --env-file "$output_dir/$admin_secrets_name"
if [ "$environment" = production ]; then
  echo "Uploaded $api_environment and $admin_environment variables/secrets; shared ecr-build was left unchanged."
else
  echo "Uploaded ecr-build, $api_environment, and $admin_environment variables/secrets."
fi
