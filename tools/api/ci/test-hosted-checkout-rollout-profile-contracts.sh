#!/bin/sh
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
installer="$script_dir/install-hosted-checkout-rollout-profile.sh"
temporary_dir=$(mktemp -d "${TMPDIR:-/tmp}/billmesh-rollout-profile-test.XXXXXX")
cleanup() { rm -rf -- "$temporary_dir"; }
trap cleanup EXIT HUP INT TERM
fail() { echo "FAIL: $*" >&2; exit 1; }

environment="$temporary_dir/development.env"
cat >"$environment" <<'EOF'
DATABASE_URL=postgres://preserved-secret
RAZORPAY_KEY_ID=rzp_test_preserved
RAZORPAY_KEY_SECRET=preserved-provider-secret
RAZORPAY_WEBHOOK_SECRET=preserved-webhook-secret
HOSTED_CHECKOUT_TOKEN_KEY=preserved-token-key
EOF
chmod 600 "$environment"

"$installer" 00-dormant "$environment" >/dev/null
"$installer" --check 00-dormant "$environment" >/dev/null
grep -Fqx 'DATABASE_URL=postgres://preserved-secret' "$environment" || fail 'unrelated secret changed'
grep -Fqx 'RAZORPAY_KEY_SECRET=preserved-provider-secret' "$environment" || fail 'provider secret changed'
grep -Fqx 'HOSTED_CHECKOUT_TOKEN_KEY=preserved-token-key' "$environment" || fail 'hosted token key changed'
grep -Fqx 'BILLMESH_ENVIRONMENT=development' "$environment" || fail 'development environment prerequisite missing'
grep -Fqx 'HOSTED_CHECKOUT_RESPONSE_EMISSION_ENABLED=false' "$environment" || fail 'dormant emission flag missing'
grep -Fqx 'HOSTED_CHECKOUT_ROLLOUT_COHORTS=[]' "$environment" || fail 'dormant cohort is not empty'
[ "$(stat -c '%a' "$environment" 2>/dev/null || stat -f '%Lp' "$environment")" = 600 ] || fail 'environment permissions are not 600'
echo 'PASS: dormant profile preserves secrets and installs fail-closed values'

before=$(cksum "$environment")
"$installer" 00-dormant "$environment" >/dev/null
after=$(cksum "$environment")
[ "$before" = "$after" ] || fail 'reapplying a profile changed the environment'
echo 'PASS: profile installation is idempotent'

"$installer" 10-internal-synthetic "$environment" >/dev/null
"$installer" --check 10-internal-synthetic "$environment" >/dev/null
grep -Fqx 'HOSTED_CHECKOUT_RESPONSE_EMISSION_ENABLED=true' "$environment" || fail 'synthetic emission flag missing'
grep -Fq '"application":"billmesh-synthetic"' "$environment" || fail 'synthetic cohort missing'
grep -Fqx 'DATABASE_URL=postgres://preserved-secret' "$environment" || fail 'profile promotion changed unrelated values'
echo 'PASS: ordered promotion changes only rollout values'

duplicate="$temporary_dir/duplicate.env"
cp "$environment" "$duplicate"
printf '%s\n' 'HOSTED_CHECKOUT_ENABLED=false' >>"$duplicate"
if "$installer" 00-dormant "$duplicate" >"$temporary_dir/output.log" 2>&1; then
  fail 'duplicate target keys were accepted'
fi
echo 'PASS: duplicate target keys fail closed'

if "$installer" unknown "$environment" >"$temporary_dir/output.log" 2>&1; then
  fail 'unknown rollout profile was accepted'
fi
echo 'PASS: unknown profiles fail closed'

echo 'Hosted checkout rollout profile contract tests passed.'
