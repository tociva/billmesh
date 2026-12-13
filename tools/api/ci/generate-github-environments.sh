#!/bin/sh
set -eu
script_dir=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
[ "$#" -ge 1 ] || { echo "usage: $0 development|production [ENV_FILE] [OUTPUT_DIR]" >&2; exit 2; }
environment=$1
shift
exec "$script_dir/upload-github-environment.sh" "$environment" --generate "$@"
