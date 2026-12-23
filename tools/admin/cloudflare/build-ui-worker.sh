#!/bin/sh
set -eu

fail() { echo "Admin UI Worker build failed: $*" >&2; exit 1; }
[ "$#" -eq 0 ] || fail 'usage: build-ui-worker.sh'
root=$(CDPATH= cd -- "$(dirname "$0")/../../.." && pwd)
dist=$root/web/dist/apps/admin/browser

cd "$root"
CI=true NX_TUI=false NX_DAEMON=false NG_BUILD_MAX_WORKERS=1 NG_BUILD_PARALLEL_TS=0 \
  pnpm --dir web exec nx build admin --configuration production --skip-nx-cache --outputStyle=stream
[ -f "$dist/index.html" ] || fail "build did not create $dist/index.html"
rm -f "$dist/config/config.json" "$dist/config/config.tpl.json" "$dist/_headers" "$dist/release.json"
node tools/admin/cloudflare/ui-release-artifact.mjs verify-neutral "$dist"
artifact_sha256=$(node tools/admin/cloudflare/hash-ui-artifact.mjs "$dist")
printf 'Built neutral admin UI artifact %s (%s).\n' "$dist" "$artifact_sha256"
if [ -n "${GITHUB_OUTPUT:-}" ]; then
  printf 'dist=%s\nartifact_sha256=%s\n' "$dist" "$artifact_sha256" >>"$GITHUB_OUTPUT"
fi
