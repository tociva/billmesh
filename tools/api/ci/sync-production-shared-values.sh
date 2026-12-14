#!/bin/sh
set -eu
umask 077

fail() { echo "Production shared-value sync failed: $*" >&2; exit 1; }
[ "$#" -le 2 ] || fail 'usage: sync-production-shared-values.sh [DEVELOPMENT_ENV [PRODUCTION_ENV]]'

script_dir=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$script_dir/../../.." && pwd)
development_file=${1:-$repo_root/tmp/development.env}
production_file=${2:-$repo_root/tmp/production.env}
for file in "$development_file" "$production_file"; do
  [ -f "$file" ] && [ ! -L "$file" ] || fail "$file must be a regular file"
done
[ ! "$development_file" -ef "$production_file" ] || fail 'development and production files must be different'

value_for() {
  awk -v wanted="$2" 'index($0,wanted "=")==1 {print substr($0,index($0,"=")+1); exit}' "$1"
}
[ "$(value_for "$development_file" BILLMESH_ENVIRONMENT)" = development ] ||
  fail "$development_file is not a development environment file"
[ "$(value_for "$production_file" BILLMESH_ENVIRONMENT)" = production ] ||
  fail "$production_file is not a production environment file"

temporary=$(mktemp "${production_file}.XXXXXX")
copied_keys=$(mktemp "${TMPDIR:-/tmp}/billmesh-production-shared-keys.XXXXXX")
cleanup() { rm -f "$temporary" "$copied_keys"; }
trap cleanup EXIT HUP INT TERM

# These values identify shared infrastructure. Environment-bound roles,
# credentials, databases, kubeconfigs, clients, keys, and provider secrets must
# remain independent even when development currently has populated values.
# AWS account, region, role, and ECR values come from production Terraform via
# bootstrap-production-config.sh. Cloudflare account ownership is external to
# that stack and is the only value copied from development here.
shared_keys='CLOUDFLARE_ACCOUNT_ID'

awk -v shared="$shared_keys" -v copied="$copied_keys" '
  BEGIN {
    count=split(shared, keys, " ")
    for (i=1; i<=count; i++) allowed[keys[i]]=1
  }
  FNR == NR {
    if ($0 ~ /^[A-Z][A-Z0-9_]*=/) {
      key=$0; sub(/=.*/, "", key)
      value=$0; sub(/^[^=]*=/, "", value)
      if (key in allowed && value != "" && value !~ /<[^>]+>|replace-with|change-me|TODO/) source[key]=$0
    }
    next
  }
  $0 ~ /^AWS_BUILD_ROLE_ARN=/ { next }
  $0 ~ /^[A-Z][A-Z0-9_]*=/ {
    key=$0; sub(/=.*/, "", key)
    value=$0; sub(/^[^=]*=/, "", value)
    seen[key]=1
    if (key in allowed && key in source && (value == "" || value ~ /<[^>]+>|replace-with|change-me|TODO/)) {
      print source[key]
      print key > copied
      next
    }
  }
  { print }
  END {
    for (i=1; i<=count; i++) {
      key=keys[i]
      if (!(key in seen) && key in source) {
        print source[key]
        print key > copied
      }
    }
  }
' "$development_file" "$production_file" >"$temporary"

chmod 600 "$temporary"
mv "$temporary" "$production_file"
temporary=

if [ -s "$copied_keys" ]; then
  echo "Copied shared values into $production_file:"
  sort -u "$copied_keys"
else
  echo "No missing shared values in $production_file."
fi
echo 'Removed production build-role configuration; AWS and environment-bound values were preserved.'
