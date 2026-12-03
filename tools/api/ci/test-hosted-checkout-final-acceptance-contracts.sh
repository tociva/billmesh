#!/bin/sh
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repository_root=$(CDPATH= cd -- "$script_dir/../../.." && pwd)
verifier="$script_dir/verify-hosted-checkout-final-acceptance.sh"
runbook="$repository_root/docs/runbooks/hosted-checkout-final-acceptance.md"
evidence_template="$repository_root/docs/hosted-checkout-final-acceptance-evidence.example.env"
manifest="$repository_root/tests/testdata/test-cases.md"
temporary_dir=$(mktemp -d "${TMPDIR:-/tmp}/billmesh-hosted-final-acceptance.XXXXXX")
cleanup() { rm -rf -- "$temporary_dir"; }
trap cleanup EXIT HUP INT TERM

fail() { echo "FAIL: $*" >&2; exit 1; }
pass() { echo "PASS: $*"; }
require_text() {
  file=$1
  expected=$2
  grep -Fq -- "$expected" "$file" || fail "$file does not contain: $expected"
}

for file in "$verifier" "$runbook" "$evidence_template" "$manifest"; do
  [ -f "$file" ] || fail "missing hosted checkout final-acceptance asset: $file"
done
[ -x "$verifier" ] || fail "final-acceptance verifier is not executable: $verifier"
require_text "$runbook" 'Every unresolved count must be exactly zero.'
require_text "$runbook" 'ENGINEERING_SIGNOFF_REFERENCE'
require_text "$evidence_template" 'UNRESOLVED_PROVIDER_NEUTRALITY_COUNT='
require_text "$evidence_template" 'SUPPORT_SIGNOFF_REFERENCE='
require_text "$manifest" 'TEST-022'
pass 'final-acceptance runbook, evidence template, and named scenario are present'

write_evidence() {
  output=$1
  override=${2:-}
  cat >"$output" <<EOF
AUTOMATED_QUALITY_EVIDENCE_REFERENCE=ci://hosted-checkout/quality/123
PROVIDER_NEUTRALITY_EVIDENCE_REFERENCE=review://hosted-checkout/provider-neutrality/123
SECURITY_REVIEW_EVIDENCE_REFERENCE=scan://hosted-checkout/security/123
FINANCIAL_INTEGRITY_EVIDENCE_REFERENCE=review://hosted-checkout/financial-integrity/123
RELIABILITY_EVIDENCE_REFERENCE=exercise://hosted-checkout/reliability/123
ACCESSIBILITY_EVIDENCE_REFERENCE=review://hosted-checkout/accessibility/123
UNRESOLVED_CRITICAL_COUNT=0
UNRESOLVED_HIGH_COUNT=0
UNRESOLVED_FINANCIAL_INTEGRITY_COUNT=0
UNRESOLVED_RELIABILITY_COUNT=0
UNRESOLVED_ACCESSIBILITY_COUNT=0
UNRESOLVED_PROVIDER_NEUTRALITY_COUNT=0
RELEASE_COMMIT=0123456789abcdef
REVIEWED_AT=2099-01-02T03:04:05Z
ENGINEERING_SIGNOFF_REFERENCE=approval://engineering/123
SECURITY_SIGNOFF_REFERENCE=approval://security/123
FINANCE_SIGNOFF_REFERENCE=approval://finance/123
PRODUCT_SIGNOFF_REFERENCE=approval://product/123
OPERATIONS_SIGNOFF_REFERENCE=approval://operations/123
SUPPORT_SIGNOFF_REFERENCE=approval://support/123
$override
EOF
}

expect_valid() {
  name=$1
  evidence=$2
  "$verifier" "$evidence" >"$temporary_dir/output.log" 2>&1 || {
    cat "$temporary_dir/output.log" >&2
    fail "$name unexpectedly failed"
  }
  pass "$name"
}

expect_invalid() {
  name=$1
  evidence=$2
  if "$verifier" "$evidence" >"$temporary_dir/output.log" 2>&1; then
    fail "$name unexpectedly passed"
  fi
  pass "$name"
}

complete="$temporary_dir/complete.env"
write_evidence "$complete"
expect_valid 'complete mocked hosted-checkout acceptance evidence' "$complete"

for key in \
  UNRESOLVED_CRITICAL_COUNT UNRESOLVED_HIGH_COUNT \
  UNRESOLVED_FINANCIAL_INTEGRITY_COUNT UNRESOLVED_RELIABILITY_COUNT \
  UNRESOLVED_ACCESSIBILITY_COUNT UNRESOLVED_PROVIDER_NEUTRALITY_COUNT; do
  invalid="$temporary_dir/$key.env"
  sed "s/^$key=0$/$key=1/" "$complete" >"$invalid"
  expect_invalid "$key is non-zero" "$invalid"
done

missing_signoff="$temporary_dir/missing-signoff.env"
grep -v '^FINANCE_SIGNOFF_REFERENCE=' "$complete" >"$missing_signoff"
expect_invalid 'missing finance sign-off' "$missing_signoff"

placeholder="$temporary_dir/placeholder.env"
sed 's|SECURITY_REVIEW_EVIDENCE_REFERENCE=.*|SECURITY_REVIEW_EVIDENCE_REFERENCE=pending|' "$complete" >"$placeholder"
expect_invalid 'placeholder evidence reference' "$placeholder"

malformed_reference="$temporary_dir/malformed-reference.env"
sed 's|SECURITY_REVIEW_EVIDENCE_REFERENCE=.*|SECURITY_REVIEW_EVIDENCE_REFERENCE=approved|' "$complete" >"$malformed_reference"
expect_invalid 'non-reference evidence value' "$malformed_reference"

duplicate="$temporary_dir/duplicate.env"
cp "$complete" "$duplicate"
printf '%s\n' 'RELEASE_COMMIT=abcdef0' >>"$duplicate"
expect_invalid 'duplicate evidence key' "$duplicate"

sensitive="$temporary_dir/sensitive.env"
cp "$complete" "$sensitive"
printf '%s\n' 'WEBHOOK_SECRET_REFERENCE=vault://forbidden' >>"$sensitive"
expect_invalid 'sensitive evidence key' "$sensitive"

bad_commit="$temporary_dir/bad-commit.env"
sed 's/^RELEASE_COMMIT=.*/RELEASE_COMMIT=not-a-commit/' "$complete" >"$bad_commit"
expect_invalid 'malformed release commit' "$bad_commit"

bad_time="$temporary_dir/bad-time.env"
sed 's/^REVIEWED_AT=.*/REVIEWED_AT=2099-01-02/' "$complete" >"$bad_time"
expect_invalid 'malformed review timestamp' "$bad_time"

echo 'Hosted checkout final acceptance contract tests passed.'
