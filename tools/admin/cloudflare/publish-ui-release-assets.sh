#!/bin/sh
set -eu

fail() { echo "Admin UI release asset publication failed: $*" >&2; exit 1; }
[ "$#" -eq 3 ] || fail 'usage: publish-ui-release-assets.sh TAG REVISION ASSET_DIR'
release_tag=$1; revision=$2; asset_dir=$3
[ -n "${GH_TOKEN:-}" ] || fail 'GH_TOKEN is not configured'
archive_name=$release_tag-base-dist.tar.gz
manifest_name=$release_tag-build-manifest.json
checksum_name=$archive_name.sha256
archive=$asset_dir/$archive_name
manifest=$asset_dir/$manifest_name
checksum=$asset_dir/$checksum_name
for path in "$archive" "$manifest" "$checksum"; do [ -f "$path" ] || fail "asset is missing: $path"; done
local_digest=$(node tools/admin/cloudflare/ui-release-artifact.mjs verify "$release_tag" "$revision" "$archive" "$manifest" "$checksum")
names=$(gh release view "$release_tag" --json assets --jq '.assets[].name')
present=0
for name in "$archive_name" "$manifest_name" "$checksum_name"; do printf '%s\n' "$names" | grep -Fx "$name" >/dev/null && present=$((present + 1)) || true; done
if [ "$present" -eq 0 ]; then
  gh release upload "$release_tag" "$archive" "$manifest" "$checksum"
elif [ "$present" -eq 3 ]; then
  temporary=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/billmesh-admin-release-assets.XXXXXX")
  cleanup() { rm -f "$temporary/$archive_name" "$temporary/$manifest_name" "$temporary/$checksum_name"; rmdir "$temporary" 2>/dev/null || true; }
  trap cleanup EXIT HUP INT TERM
  for name in "$archive_name" "$manifest_name" "$checksum_name"; do gh release download "$release_tag" --pattern "$name" --dir "$temporary"; done
  published_digest=$(node tools/admin/cloudflare/ui-release-artifact.mjs verify "$release_tag" "$revision" "$temporary/$archive_name" "$temporary/$manifest_name" "$temporary/$checksum_name")
  [ "$published_digest" = "$local_digest" ] || fail 'published artifact has a different base SHA-256'
else
  fail "GitHub Release contains only $present of the 3 required artifact assets"
fi
if [ -n "${GITHUB_OUTPUT:-}" ]; then printf 'base_artifact_sha256=%s\n' "$local_digest" >>"$GITHUB_OUTPUT"; fi
