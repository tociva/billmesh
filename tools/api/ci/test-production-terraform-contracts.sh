#!/bin/sh
set -eu

fail() { echo "Production Terraform contract failed: $*" >&2; exit 1; }
root=$(CDPATH= cd -- "$(dirname "$0")/../../.." && pwd)
terraform_dir=$root/tools/api/infrastructure/aws-production
main=$terraform_dir/main.tf
outputs=$terraform_dir/outputs.tf
versions=$terraform_dir/versions.tf
tfvars=$terraform_dir/terraform.tfvars.example
bootstrap=$root/tools/api/ci/bootstrap-production-config.sh

for file in "$main" "$outputs" "$versions" "$tfvars" "$bootstrap"; do
  [ -f "$file" ] || fail "missing file: $file"
done

require_text() { grep -Fq -- "$2" "$1" || fail "$1 does not contain: $2"; }
forbid_text() { ! grep -Fq -- "$2" "$1" || fail "$1 contains forbidden text: $2"; }

require_text "$main" 'data "aws_iam_openid_connect_provider" "github"'
require_text "$main" 'data "aws_ecr_repository" "api"'
require_text "$main" 'deploy_environment_name         = "billmesh-production-api"'
require_text "$main" 'deploy_role_name                = "billmesh-api-production-deploy"'
require_text "$main" 'resource "aws_iam_role" "github_deploy"'
require_text "$main" 'resource "aws_iam_role_policy" "github_deploy"'
require_text "$main" 'prevent_destroy = true'
require_text "$main" '"ecr:GetAuthorizationToken"'
require_text "$main" '"ecr:BatchGetImage"'
require_text "$main" '"ecr:DescribeImageScanFindings"'
require_text "$outputs" 'output "aws_deploy_role_arn"'
forbid_text "$versions" 'backend "'
[ "$(grep -c '^resource "' "$main")" -eq 2 ] || fail 'production Terraform must own exactly two resources'

for forbidden in \
  'resource "aws_ecr_repository"' \
  'resource "aws_iam_openid_connect_provider"' \
  'github_build' \
  'build_role' \
  'ecr:PutImage' \
  'ecr:InitiateLayerUpload' \
  'ecr:UploadLayerPart' \
  'ecr:CompleteLayerUpload'; do
  forbid_text "$main" "$forbidden"
done

temporary_dir=$(mktemp -d "${TMPDIR:-/tmp}/billmesh-production-terraform-test.XXXXXX")
cleanup() { rm -rf "$temporary_dir"; }
trap cleanup EXIT HUP INT TERM
mkdir -p "$temporary_dir/bin" "$temporary_dir/terraform"
cp "$root/deploy/env/production.env.example" "$temporary_dir/production.env"
chmod 600 "$temporary_dir/production.env"
cat >"$temporary_dir/bin/terraform" <<'EOF'
#!/bin/sh
cat <<'JSON'
{
  "aws_account_id": {"value": "123456789012"},
  "aws_region": {"value": "ap-south-1"},
  "aws_deploy_role_arn": {"value": "arn:aws:iam::123456789012:role/billmesh-api-production-deploy"},
  "ecr_repository": {"value": "billmesh/api"}
}
JSON
EOF
chmod 700 "$temporary_dir/bin/terraform"
PATH="$temporary_dir/bin:$PATH" "$bootstrap" "$temporary_dir/production.env" "$temporary_dir/terraform" >/dev/null
require_text "$temporary_dir/production.env" 'AWS_ACCOUNT_ID=123456789012'
require_text "$temporary_dir/production.env" 'AWS_DEPLOY_ROLE_ARN=arn:aws:iam::123456789012:role/billmesh-api-production-deploy'
require_text "$temporary_dir/production.env" 'DATABASE_URL=<to-be-filled>'
require_text "$temporary_dir/production.env" 'DATABASE_SCHEMA=billmesh_prod'
forbid_text "$temporary_dir/production.env" 'AWS_BUILD_ROLE_ARN='

duplicate_env=$temporary_dir/production-duplicate.env
cp "$temporary_dir/production.env" "$duplicate_env"
printf '%s\n' 'AWS_ACCOUNT_ID=123456789012' >>"$duplicate_env"
if PATH="$temporary_dir/bin:$PATH" "$bootstrap" "$duplicate_env" "$temporary_dir/terraform" >/dev/null 2>&1; then
  fail 'bootstrap accepted duplicate AWS configuration'
fi

echo 'Production Terraform contracts passed.'
