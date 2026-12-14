#!/bin/sh
set -eu
umask 077

fail() { echo "Production configuration bootstrap failed: $*" >&2; exit 1; }
usage() { echo "usage: $0 [ENV_FILE [TERRAFORM_DIR]]" >&2; exit 2; }
[ "$#" -le 2 ] || usage

script_dir=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$script_dir/../../.." && pwd)
env_file=${1:-$repo_root/tmp/production.env}
terraform_dir=${2:-$repo_root/tools/api/infrastructure/aws-production}

for command in awk chmod jq mktemp mv terraform; do
  command -v "$command" >/dev/null 2>&1 || fail "missing command: $command"
done
[ -d "$terraform_dir" ] || fail "missing Terraform directory: $terraform_dir"

terraform_outputs=$(terraform -chdir="$terraform_dir" output -json) ||
  fail 'production Terraform outputs are unavailable; apply the production stack first'
printf '%s\n' "$terraform_outputs" | jq -e '
  .aws_account_id.value and .aws_region.value and
  .aws_deploy_role_arn.value and .ecr_repository.value
' >/dev/null || fail 'production Terraform outputs are incomplete'

aws_account_id=$(printf '%s\n' "$terraform_outputs" | jq -er '.aws_account_id.value | tostring | select(test("^[0-9]{12}$"))') || fail 'invalid aws_account_id output'
aws_region=$(printf '%s\n' "$terraform_outputs" | jq -er '.aws_region.value | tostring | select(test("^[a-z0-9-]+$"))') || fail 'invalid aws_region output'
aws_deploy_role_arn=$(printf '%s\n' "$terraform_outputs" | jq -er '.aws_deploy_role_arn.value | tostring') || fail 'invalid aws_deploy_role_arn output'
ecr_repository=$(printf '%s\n' "$terraform_outputs" | jq -er '.ecr_repository.value | tostring | select(test("^[a-z0-9][a-z0-9._/-]*$"))') || fail 'invalid ecr_repository output'

case "$aws_deploy_role_arn" in
  "arn:aws:iam::$aws_account_id:role/billmesh-api-production-deploy") ;;
  *) fail 'aws_deploy_role_arn output is not the expected production role' ;;
esac

value_for() {
  awk -v wanted="$1" 'index($0,wanted "=")==1 {print substr($0,index($0,"=")+1); exit}' "$env_file"
}
if [ -e "$env_file" ]; then
  [ -f "$env_file" ] && [ ! -L "$env_file" ] || fail "$env_file must be a regular file"
  [ "$(value_for BILLMESH_ENVIRONMENT)" = production ] || fail "$env_file is not a production environment file"
fi

"$script_dir/create-environment-env.sh" production "$env_file" >/dev/null
[ -f "$env_file" ] && [ ! -L "$env_file" ] || fail "$env_file must be a regular file"
[ "$(value_for BILLMESH_ENVIRONMENT)" = production ] || fail "$env_file is not a production environment file"

for shared_key in AWS_ACCOUNT_ID AWS_REGION AWS_DEPLOY_ROLE_ARN ECR_REPOSITORY; do
  current=$(value_for "$shared_key")
  case "$shared_key" in
    AWS_ACCOUNT_ID) expected=$aws_account_id ;;
    AWS_REGION) expected=$aws_region ;;
    AWS_DEPLOY_ROLE_ARN) expected=$aws_deploy_role_arn ;;
    ECR_REPOSITORY) expected=$ecr_repository ;;
  esac
  case "$current" in
    ''|*'<'*'>'*|*replace-with*|*change-me*|*TODO*) ;;
    "$expected") ;;
    *) fail "$shared_key conflicts with the production Terraform output" ;;
  esac
done

temporary=$(mktemp "${env_file}.XXXXXX")
cleanup() { rm -f "$temporary"; }
trap cleanup EXIT HUP INT TERM

awk \
  -v aws_account_id="$aws_account_id" \
  -v aws_region="$aws_region" \
  -v aws_deploy_role_arn="$aws_deploy_role_arn" \
  -v ecr_repository="$ecr_repository" '
  BEGIN {
    replacement["AWS_ACCOUNT_ID"] = aws_account_id
    replacement["AWS_REGION"] = aws_region
    replacement["AWS_DEPLOY_ROLE_ARN"] = aws_deploy_role_arn
    replacement["ECR_REPOSITORY"] = ecr_repository
  }
  /^AWS_BUILD_ROLE_ARN=/ { next }
  /^[A-Z][A-Z0-9_]*=/ {
    key=$0
    sub(/=.*/, "", key)
    if (key in replacement) {
      seen[key]++
      print key "=" replacement[key]
      next
    }
  }
  { print }
  END {
    for (key in replacement) if (seen[key] != 1) exit 1
  }
' "$env_file" >"$temporary" || fail "$env_file has missing or duplicate AWS keys"

chmod 600 "$temporary"
mv "$temporary" "$env_file"
temporary=
chmod 600 "$env_file"

echo "Applied production Terraform outputs to $env_file."
