#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 1 || -z "$1" || "$1" =~ [[:space:]] ]]; then
  echo 'usage: smoke-test-api-image.sh IMAGE_REFERENCE' >&2
  exit 2
fi

image_ref=$1
script_dir="$(CDPATH= cd "$(dirname "$0")" && pwd)"
repo_root="$(CDPATH= cd "${script_dir}/../../.." && pwd)"
compose_file="${repo_root}/deploy/compose.test.yml"
project="billmesh-smoke-${GITHUB_RUN_ID:-$$}"
container="billmesh-api-smoke-${GITHUB_RUN_ID:-$$}"
platform=${API_IMAGE_SMOKE_PLATFORM:-}
platform_args=()
[[ -z "$platform" ]] || platform_args=(--platform "$platform")

compose() { docker compose --project-name "$project" --file "$compose_file" "$@"; }
cleanup() {
  docker rm --force "$container" >/dev/null 2>&1 || true
  compose down -v --remove-orphans >/dev/null 2>&1 || true
}
container_diagnostics() {
  docker inspect --format 'state={{.State.Status}} exit_code={{.State.ExitCode}} error={{json .State.Error}}' "$container" >&2 || true
  docker logs "$container" >&2 || true
}
trap cleanup EXIT
cleanup
compose up -d --build postgres mock-external

for service in postgres mock-external; do
  deadline=$((SECONDS + 90))
  until [[ "$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$(compose ps -q "$service")" 2>/dev/null || true)" == healthy ]]; do
    ((SECONDS < deadline)) || { compose logs "$service" >&2; exit 1; }
    sleep 2
  done
done

owner_url='postgres://billmesh:testpassword@postgres:5432/billmesh_e2e?sslmode=disable&search_path=billmesh'
runtime_env=(
  --env "DATABASE_URL=${owner_url}"
  --env DATABASE_SCHEMA=billmesh
  --env BILLMESH_ENVIRONMENT=test
  --env RAZORPAY_BASE_URL=https://provider.invalid
  --env RAZORPAY_KEY_ID=rzp_test_billmesh
  --env RAZORPAY_KEY_SECRET=smoke-provider-secret
  --env RAZORPAY_WEBHOOK_SECRET=smoke-webhook-secret
  --env SSL_CERT_FILE=/certs/ca.crt
  --env DELEGATION_ISSUER=https://mock-external:8090/auth/v1/delegation
  --env DELEGATION_DISCOVERY_URL=https://mock-external:8090/.well-known/idnest-delegation-configuration
  --env DELEGATION_AUDIENCE=https://api.invalid
  --env CONSOLE_APP_ORIGIN=https://console.invalid
  --env ADMIN_APP_ORIGIN=https://admin.invalid
  --env BFF_CONSOLE_ISSUER=https://mock-external:8090
  --env BFF_CONSOLE_CLIENT_ID=billmesh-console-test
  --env BFF_CONSOLE_CLIENT_SECRET=test-secret
  --env BFF_CONSOLE_AUDIENCE=billmesh-test
  --env BFF_CONSOLE_REDIRECT_URI=https://api.invalid/api/v1/auth/console/callback
  --env BFF_CONSOLE_POST_LOGOUT_REDIRECT_URI=https://api.invalid/api/v1/auth/console/logout/callback
  --env BFF_CONSOLE_STANDALONE_LOGOUT_URI=https://mock-external:8090/oauth/logout
  --env BFF_ADMIN_ISSUER=https://mock-external:8090
  --env BFF_ADMIN_CLIENT_ID=billmesh-admin-test
  --env BFF_ADMIN_CLIENT_SECRET=test-secret
  --env BFF_ADMIN_AUDIENCE=billmesh-test
  --env BFF_ADMIN_REDIRECT_URI=https://api.invalid/api/v1/auth/admin/callback
  --env BFF_ADMIN_POST_LOGOUT_REDIRECT_URI=https://api.invalid/api/v1/auth/admin/logout/callback
  --env BFF_ADMIN_STANDALONE_LOGOUT_URI=https://mock-external:8090/oauth/logout
  --env BFF_SESSION_ENCRYPTION_KEYS=v1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA
)

docker run --rm "${platform_args[@]}" --network "${project}_default" --env "DATABASE_URL=${owner_url}" --env DATABASE_SCHEMA=billmesh "$image_ref" migrate up
docker run -d "${platform_args[@]}" --name "$container" --network "${project}_default" --publish 127.0.0.1::8080 --read-only --tmpfs /tmp:rw,noexec,nosuid,size=64m --cap-drop ALL --security-opt no-new-privileges:true --volume "${repo_root}/deploy/test-certs/ca.crt:/certs/ca.crt:ro" "${runtime_env[@]}" "$image_ref" api >/dev/null

if ! port=$(docker port "$container" 8080/tcp | awk -F: 'END {print $NF}'); then
  echo 'API container failed before its HTTP port could be resolved.' >&2
  container_diagnostics
  exit 1
fi
[[ "$port" =~ ^[0-9]+$ ]] || { echo "Invalid published API port: ${port:-<empty>}" >&2; container_diagnostics; exit 1; }
deadline=$((SECONDS + 120))
until curl --fail --silent --noproxy '*' "http://127.0.0.1:${port}/readyz" >/dev/null; do
  [[ "$(docker inspect --format '{{.State.Running}}' "$container" 2>/dev/null || true)" == true ]] || { docker logs "$container" >&2; exit 1; }
  ((SECONDS < deadline)) || { docker logs "$container" >&2; exit 1; }
  sleep 2
done
curl --fail --silent --noproxy '*' "http://127.0.0.1:${port}/healthz" >/dev/null
echo "Image smoke test passed: $image_ref"
