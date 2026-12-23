#!/bin/sh
set -eu

fail() { echo "Admin UI release artifact restore failed: $*" >&2; exit 1; }
[ "$#" -eq 6 ] || fail 'usage: restore-ui-release-artifact.sh TAG REVISION ARCHIVE MANIFEST CHECKSUM DIST'
release_tag=$1; revision=$2; archive=$3; manifest=$4; checksum=$5; dist=$6
root=$(CDPATH= cd -- "$(dirname "$0")/../../.." && pwd)
cd "$root"
node tools/admin/cloudflare/ui-release-artifact.mjs verify "$release_tag" "$revision" "$archive" "$manifest" "$checksum" >/dev/null
[ ! -e "$dist" ] || fail "restore destination already exists: $dist"
listing=$(mktemp "${TMPDIR:-/tmp}/billmesh-admin-artifact.XXXXXX")
types=$(mktemp "${TMPDIR:-/tmp}/billmesh-admin-artifact-types.XXXXXX")
cleanup() { rm -f "$listing" "$types"; }
trap cleanup EXIT HUP INT TERM
tar -tzf "$archive" >"$listing"
tar -tvzf "$archive" >"$types"
awk '/^\// { exit 1 } /(^|\/)\.\.($|\/)/ { exit 1 }' "$listing" || fail 'archive contains an unsafe path'
awk 'substr($1, 1, 1) != "-" && substr($1, 1, 1) != "d" { exit 1 }' "$types" || fail 'archive contains a non-file entry'
mkdir -p "$dist"
tar -xzf "$archive" -C "$dist" --no-same-owner --no-same-permissions
node tools/admin/cloudflare/ui-release-artifact.mjs verify-extracted "$release_tag" "$revision" "$dist" "$manifest"
