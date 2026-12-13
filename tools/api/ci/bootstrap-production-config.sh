#!/bin/sh
set -eu

fail() { echo "Production configuration bootstrap failed: $*" >&2; exit 1; }
usage() { echo "usage: $0 [ENV_FILE [TERRAFORM_DIR]]" >&2; exit 2; }
[ "$#" -le 2 ] || usage

script_dir=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$script_dir/../../.." && pwd)
env_file=${1:-$repo_root/tmp/production.env}
terraform_dir=${2:-$repo_root/tools/api/infrastructure/aws-production}

for command in awk chmod jq mktemp mv terraform tr; do
  command -v "$command" >/dev/null 2>&1 || fail "missing command: $command"
done
[ -f "$env_file" ] && [ ! -L "$env_file" ] || fail "$env_file must be a regular file"
[ -d "$terraform_dir" ] || fail "missing Terraform directory: $terraform_dir"

terraform_outputs=$(terraform -chdir="$terraform_dir" output -json 2>/dev/null) ||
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
for shared_key in AWS_ACCOUNT_ID AWS_REGION ECR_REPOSITORY; do
  current=$(value_for "$shared_key")
  case "$shared_key" in
    AWS_ACCOUNT_ID) expected=$aws_account_id ;;
    AWS_REGION) expected=$aws_region ;;
    ECR_REPOSITORY) expected=$ecr_repository ;;
  esac
  case "$current" in
    ''|*'<'*'>'*|*replace-with*|*change-me*|*TODO*) ;;
    "$expected") ;;
    *) fail "$shared_key conflicts with the production Terraform output" ;;
  esac
done

work_dir=$(mktemp -d "${TMPDIR:-/tmp}/billmesh-production-bootstrap.XXXXXX")
cleanup() { rm -rf "$work_dir"; }
trap cleanup EXIT HUP INT TERM

set_env_value() {
  env_key=$1
  env_value=$2
  single_line=$(printf '%s' "$env_value" | tr -d '\015\012')
  [ "$single_line" = "$env_value" ] || fail "$env_key must be a single-line value"
  result=$work_dir/$env_key
  awk -v wanted="$env_key" -v replacement="$env_value" '
    index($0,wanted "=")==1 { print wanted "=" replacement; found=1; next }
    { print }
    END { if (!found) exit 1 }
  ' "$env_file" >"$result" || fail "$env_key is missing from $env_file"
  chmod 600 "$result"
  mv "$result" "$env_file"
}

set_env_value AWS_ACCOUNT_ID "$aws_account_id"
set_env_value AWS_REGION "$aws_region"
set_env_value AWS_DEPLOY_ROLE_ARN "$aws_deploy_role_arn"
set_env_value ECR_REPOSITORY "$ecr_repository"
chmod 600 "$env_file"

echo "Applied production Terraform outputs to $env_file."
