#!/bin/sh
set -eu

fail() { echo "Admin UI release artifact creation failed: $*" >&2; exit 1; }
[ "$#" -eq 3 ] || fail 'usage: create-ui-release-artifact.sh TAG REVISION OUTPUT_DIR'
release_tag=$1
revision=$2
output_dir=$3
root=$(CDPATH= cd -- "$(dirname "$0")/../../.." && pwd)
dist=$root/web/dist/apps/admin/browser
cd "$root"
[ "$(git rev-parse HEAD)" = "$revision" ] || fail 'checked-out revision does not match release revision'
[ -f "$dist/index.html" ] || fail "neutral dist does not exist: $dist"
mkdir -p "$output_dir"
archive=$output_dir/$release_tag-base-dist.tar.gz
manifest=$output_dir/$release_tag-build-manifest.json
checksum=$archive.sha256
[ ! -e "$archive" ] && [ ! -e "$manifest" ] && [ ! -e "$checksum" ] || fail 'output assets already exist'
COPYFILE_DISABLE=1 tar -C "$dist" -czf "$archive" .
node tools/admin/cloudflare/ui-release-artifact.mjs create "$release_tag" "$revision" "$dist" "$archive" "$manifest" "$checksum"
if [ -n "${GITHUB_OUTPUT:-}" ]; then
  base_digest=$(node -p "JSON.parse(require('fs').readFileSync(process.argv[1], 'utf8')).baseArtifactSha256" "$manifest")
  printf 'archive=%s\nmanifest=%s\nchecksum=%s\nbase_artifact_sha256=%s\n' "$archive" "$manifest" "$checksum" "$base_digest" >>"$GITHUB_OUTPUT"
fi
