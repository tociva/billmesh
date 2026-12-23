#!/bin/sh
set -eu

fail() { echo "Admin UI release asset resolution failed: $*" >&2; exit 1; }
[ "$#" -eq 3 ] || fail 'usage: resolve-ui-release-assets.sh TAG REVISION OUTPUT_DIR'
release_tag=$1; revision=$2; output_dir=$3
[ -n "${GH_TOKEN:-}" ] || fail 'GH_TOKEN is not configured'
archive_name=$release_tag-base-dist.tar.gz
manifest_name=$release_tag-build-manifest.json
checksum_name=$archive_name.sha256
names=$(gh release view "$release_tag" --json assets --jq '.assets[].name')
for name in "$archive_name" "$manifest_name" "$checksum_name"; do
  printf '%s\n' "$names" | grep -Fx "$name" >/dev/null || fail "GitHub Release is missing required asset: $name"
done
mkdir -p "$output_dir"
[ -z "$(find "$output_dir" -mindepth 1 -maxdepth 1 -print -quit)" ] || fail 'output directory is not empty'
for name in "$archive_name" "$manifest_name" "$checksum_name"; do gh release download "$release_tag" --pattern "$name" --dir "$output_dir"; done
archive=$output_dir/$archive_name
manifest=$output_dir/$manifest_name
checksum=$output_dir/$checksum_name
base_digest=$(node tools/admin/cloudflare/ui-release-artifact.mjs verify "$release_tag" "$revision" "$archive" "$manifest" "$checksum")
if [ -n "${GITHUB_OUTPUT:-}" ]; then
  printf 'archive=%s\nmanifest=%s\nchecksum=%s\nbase_artifact_sha256=%s\n' "$archive" "$manifest" "$checksum" "$base_digest" >>"$GITHUB_OUTPUT"
fi
