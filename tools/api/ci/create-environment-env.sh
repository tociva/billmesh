#!/bin/sh
set -eu

fail() { echo "Billmesh environment creation failed: $*" >&2; exit 1; }
[ "$#" -ge 1 ] && [ "$#" -le 2 ] || fail 'usage: create-environment-env.sh development|production [ENV_FILE]'
environment=$1
case "$environment" in development|production) ;; *) fail 'environment must be development or production' ;; esac

script_dir=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$script_dir/../../.." && pwd)
template=$repo_root/deploy/env/$environment.env.example
env_file=${2:-$repo_root/tmp/$environment.env}
[ -f "$template" ] || fail "missing template: $template"
[ ! -L "$env_file" ] || fail "$env_file must not be a symbolic link"

if [ -e "$env_file" ]; then
  [ -f "$env_file" ] || fail "$env_file must be a regular file"
  missing_file=$(mktemp "${TMPDIR:-/tmp}/billmesh-environment-missing.XXXXXX")
  temporary=$(mktemp "${env_file}.XXXXXX")
  cleanup() { rm -f "$missing_file" "$temporary"; }
  trap cleanup EXIT HUP INT TERM
  awk '
    FNR == NR {
      if ($0 ~ /^[A-Z][A-Z0-9_]*=/) {
        key=$0; sub(/=.*/, "", key); present[key]=1
      }
      next
    }
    $0 ~ /^[A-Z][A-Z0-9_]*=/ {
      key=$0; sub(/=.*/, "", key)
      if (!(key in present)) print
    }
  ' "$env_file" "$template" >"$missing_file"
  if [ -s "$missing_file" ]; then
    cp "$env_file" "$temporary"
    printf '\n# Added from %s; review before validation.\n' "$(basename "$template")" >>"$temporary"
    while IFS= read -r missing_line || [ -n "$missing_line" ]; do
      printf '%s\n' "$missing_line" >>"$temporary"
    done <"$missing_file"
    chmod 600 "$temporary"
    mv "$temporary" "$env_file"
    temporary=
    echo "Added $(wc -l <"$missing_file" | tr -d ' ') missing keys to $environment environment: $env_file"
  else
    echo "Environment already matches the $environment template: $env_file"
  fi
  chmod 600 "$env_file"
  exit 0
fi

mkdir -p "$(dirname "$env_file")"
cp "$template" "$env_file"
chmod 600 "$env_file"
echo "Created $environment environment: $env_file"
