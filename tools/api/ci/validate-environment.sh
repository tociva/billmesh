#!/bin/sh
set -eu

[ "$#" -ge 1 ] && [ "$#" -le 2 ] || { echo "usage: $0 development|production [ENV_FILE]" >&2; exit 2; }
environment=$1
env_file=${2:-tmp/$environment.env}
script_dir=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
temporary_dir=$(mktemp -d "${TMPDIR:-/tmp}/billmesh-environment-validation.XXXXXX")
cleanup() { rm -rf "$temporary_dir"; }
trap cleanup EXIT HUP INT TERM
"$script_dir/upload-github-environment.sh" "$environment" --check "$env_file" "$temporary_dir/generated"
