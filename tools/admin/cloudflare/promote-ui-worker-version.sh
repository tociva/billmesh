#!/bin/sh
set -eu

fail() { echo "Admin UI Worker promotion failed: $*" >&2; exit 1; }
[ "$#" -eq 3 ] || fail 'usage: promote-ui-worker-version.sh dev|prod TAG REVISION'
environment=$1; release_tag=$2; revision=$3
case "$environment" in dev|prod) ;; *) fail "unsupported environment: $environment" ;; esac
printf '%s' "$revision" | grep -Eq '^[a-f0-9]{40}$' || fail 'revision must be a full Git SHA'
short_revision=$(printf '%.7s' "$revision")
printf '%s' "$release_tag" | grep -Eq "^web-admin-[0-9]+\\.[0-9]+\\.[0-9]+-${short_revision}$" || fail 'Cloudflare version tag does not match the release revision'
base_release_tag=${release_tag%-$short_revision}
for name in CF_WORKER_NAME CLOUDFLARE_ACCOUNT_ID CLOUDFLARE_API_TOKEN ADMIN_PUBLIC_URL AUTH_BFF_BASE_URL API_BASE_URL; do eval "value=\${$name:-}"; [ -n "$value" ] || fail "$name is not configured"; done
root=$(CDPATH= cd -- "$(dirname "$0")/../../.." && pwd)
cd "$root"
node tools/admin/cloudflare/validate-ui-worker-environment.mjs "$environment"
temporary=$(mktemp "${TMPDIR:-/tmp}/billmesh-admin-wrangler-deploy.XXXXXX")
cleanup() { rm -f "$temporary"; }
trap cleanup EXIT HUP INT TERM
export WRANGLER_OUTPUT_FILE_PATH=$temporary
pnpm --dir web exec wrangler versions deploy --config wrangler.admin.jsonc --env "$environment" --name "$CF_WORKER_NAME" --version-tag "$release_tag" --percentage 100 --message "admin $release_tag revision $revision" --yes
deployment_id=$(node tools/admin/cloudflare/parse-wrangler-output.mjs deploy "$temporary" "$CF_WORKER_NAME")
node tools/admin/cloudflare/verify-ui-release.mjs live "$environment" "$ADMIN_PUBLIC_URL" "$base_release_tag" "$revision"
if [ -n "${GITHUB_OUTPUT:-}" ]; then
  printf 'cloudflare_deployment_id=%s\nverified_url=%s\n' "$deployment_id" "$ADMIN_PUBLIC_URL" >>"$GITHUB_OUTPUT"
fi
