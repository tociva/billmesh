#!/bin/sh
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
smoke_test="$script_dir/smoke-test-api-image.sh"

fail() { echo "FAIL: $*" >&2; exit 1; }
pass() { echo "PASS: $*"; }
require_text() {
  expected=$1
  grep -Fq -- "$expected" "$smoke_test" || fail "$smoke_test does not contain: $expected"
}

for expected in \
  '--env DATABASE_SCHEMA=billmesh' \
  '--env BILLMESH_ENVIRONMENT=test' \
  '--env RAZORPAY_BASE_URL=https://provider.invalid' \
  '--env RAZORPAY_KEY_ID=rzp_test_billmesh' \
  '--env RAZORPAY_KEY_SECRET=smoke-provider-secret' \
  '--env RAZORPAY_WEBHOOK_SECRET=smoke-webhook-secret'; do
  require_text "$expected"
done

if grep -Fq -- 'RAZORPAY_BASE_URL=https://api.razorpay.com' "$smoke_test"; then
  fail 'published-image smoke test must not call the real Razorpay API'
fi
pass 'smoke runtime uses complete deterministic Razorpay test configuration'

for expected in \
  'compose up -d --build postgres mock-external' \
  '--env SSL_CERT_FILE=/certs/ca.crt' \
  '--env DELEGATION_ISSUER=https://mock-external:8090/auth/v1/delegation' \
  '--env DELEGATION_DISCOVERY_URL=https://mock-external:8090/.well-known/idnest-delegation-configuration' \
  '--volume "${repo_root}/deploy/test-certs/ca.crt:/certs/ca.crt:ro"'; do
  require_text "$expected"
done

if grep -Fq -- 'identity.invalid' "$smoke_test"; then
  fail 'published-image smoke test must use the healthy mock identity service'
fi
pass 'smoke runtime waits for and trusts the mock identity service'

require_text 'if ! port=$(docker port "$container" 8080/tcp'
require_text 'container_diagnostics'
require_text 'docker inspect --format'
require_text 'docker logs "$container"'
pass 'container startup failures preserve state and application logs'

echo 'API image smoke-test contract tests passed.'
