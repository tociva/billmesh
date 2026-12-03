#!/bin/sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
deploy="$root/.github/workflows/deploy-checkout-development.yml"
rollback="$root/.github/workflows/rollback-checkout-development.yml"
docs="$root/docs/hosted-checkout-application.md"

fail() {
  echo "Hosted checkout rollback workflow contract failed: $*" >&2
  exit 1
}

for file in "$deploy" "$rollback" "$docs"; do
  test -f "$file" || fail "missing $file"
done

grep -Fq 'CHECKOUT_RELEASE_ID: ${{ github.sha }}' "$deploy" || fail 'deployment does not stamp the immutable release ID'
grep -Fq -- '--commit-hash "${GITHUB_SHA}"' "$deploy" || fail 'Pages deployment does not retain the release commit hash'
grep -Fq '.apiBaseUrl == $api and .releaseId == $release' "$deploy" || fail 'deployment does not verify its public runtime configuration'
grep -Fq 'group: deploy-checkout-development' "$rollback" || fail 'rollback does not serialize with checkout deployment'
grep -Fq '.result.environment == "production"' "$rollback" || fail 'rollback accepts a preview deployment'
grep -Fq '.result.latest_stage.status == "success"' "$rollback" || fail 'rollback accepts an unsuccessful deployment'
grep -Fq '/deployments/${DEPLOYMENT_ID}/rollback' "$rollback" || fail 'rollback does not call the Cloudflare Pages rollback endpoint'
grep -Fq '.apiBaseUrl == $api and .releaseId == $release' "$rollback" || fail 'rollback does not verify the restored release'
grep -Fq 'Billmesh API, workers, database migrations, and consumer deployments were not changed.' "$rollback" || fail 'rollback boundary is not recorded'
grep -Fq 'make test-hosted-checkout-web-rollback' "$docs" || fail 'issued-session continuity gate is not documented'

if grep -Eq 'HOSTED_CHECKOUT_(TOKEN|SECRET)|/v1/hosted-checkout/session' "$rollback"; then
  fail 'rollback workflow must not accept or transmit checkout bearer material'
fi

echo 'Hosted checkout rollback workflow contract passed.'
