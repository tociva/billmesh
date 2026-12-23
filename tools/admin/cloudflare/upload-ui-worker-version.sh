#!/bin/sh
set -eu

fail() { echo "Admin UI Worker upload failed: $*" >&2; exit 1; }
[ "$#" -eq 3 ] || fail 'usage: upload-ui-worker-version.sh dev|prod TAG REVISION'
environment=$1; release_tag=$2; revision=$3
case "$environment" in dev|prod) ;; *) fail "unsupported environment: $environment" ;; esac
printf '%s' "$release_tag" | grep -Eq '^[a-z0-9][a-z0-9.-]{0,62}$' || fail 'release tag contains unsupported characters'
printf '%s' "$revision" | grep -Eq '^[a-f0-9]{40}$' || fail 'revision must be a full Git SHA'
short_revision=$(printf '%.7s' "$revision")
printf '%s' "$release_tag" | grep -Eq "^web-admin-[0-9]+\\.[0-9]+\\.[0-9]+-${short_revision}$" || fail 'Cloudflare version tag does not match the release revision'
for name in CF_WORKER_NAME CLOUDFLARE_ACCOUNT_ID CLOUDFLARE_API_TOKEN; do eval "value=\${$name:-}"; [ -n "$value" ] || fail "$name is not configured"; done
root=$(CDPATH= cd -- "$(dirname "$0")/../../.." && pwd)
cd "$root"
node tools/admin/cloudflare/validate-ui-worker-environment.mjs "$environment"
temporary=$(mktemp -d "${TMPDIR:-/tmp}/billmesh-admin-wrangler-upload.XXXXXX")
cleanup() { rm -f "$temporary/list.json" "$temporary/output.json"; rmdir "$temporary" 2>/dev/null || true; }
trap cleanup EXIT HUP INT TERM
pnpm --dir web exec wrangler versions list --config wrangler.admin.jsonc --env "$environment" --name "$CF_WORKER_NAME" --json >"$temporary/list.json"
set +e
version_id=$(node tools/admin/cloudflare/parse-wrangler-output.mjs list "$temporary/list.json" "$CF_WORKER_NAME" "$release_tag" "$revision")
status=$?
set -e
if [ "$status" -eq 3 ]; then
  export WRANGLER_OUTPUT_FILE_PATH="$temporary/output.json"
  pnpm --dir web exec wrangler versions upload --config wrangler.admin.jsonc --env "$environment" --name "$CF_WORKER_NAME" --tag "$release_tag" --message "admin $release_tag revision $revision" --strict
  version_id=$(node tools/admin/cloudflare/parse-wrangler-output.mjs upload "$temporary/output.json" "$CF_WORKER_NAME")
elif [ "$status" -ne 0 ]; then
  fail 'could not validate an existing Cloudflare version tag'
else
  echo "Reusing Cloudflare version $release_tag for $revision."
fi
if [ -n "${GITHUB_OUTPUT:-}" ]; then
  printf 'worker_name=%s\ncloudflare_version_id=%s\ncloudflare_version_tag=%s\n' "$CF_WORKER_NAME" "$version_id" "$release_tag" >>"$GITHUB_OUTPUT"
fi
