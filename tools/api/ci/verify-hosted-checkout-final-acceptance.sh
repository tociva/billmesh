#!/bin/sh
set -eu

fail() { echo "Hosted checkout final acceptance failed: $*" >&2; exit 1; }
[ "$#" -eq 1 ] || fail 'usage: verify-hosted-checkout-final-acceptance.sh EVIDENCE_ENV'
evidence=$1

for command in awk cmp grep iconv tr wc; do
  command -v "$command" >/dev/null 2>&1 || fail "missing required command: $command"
done
[ -f "$evidence" ] && [ ! -L "$evidence" ] && [ -s "$evidence" ] ||
  fail "evidence must be a non-empty regular file: $evidence"
[ "$(wc -c <"$evidence" | tr -d ' ')" -le 65536 ] || fail 'evidence exceeds 64 KiB'
LC_ALL=C tr -d '\000\015' <"$evidence" | cmp -s - "$evidence" ||
  fail 'evidence contains NUL or carriage-return bytes'
iconv -f UTF-8 -t UTF-8 "$evidence" >/dev/null 2>&1 || fail 'evidence is not valid UTF-8'

awk '
  /^[[:space:]]*($|#)/ {next}
  {
    separator=index($0,"=")
    if(separator==0){printf "invalid evidence line %d\n",NR > "/dev/stderr"; failed=1; next}
    key=substr($0,1,separator-1); value=substr($0,separator+1)
    if(key !~ /^[A-Z][A-Z0-9_]*$/){printf "invalid evidence key on line %d\n",NR > "/dev/stderr"; failed=1}
    if(seen[key]++){printf "duplicate evidence key %s\n",key > "/dev/stderr"; failed=1}
    lowered=tolower(value)
    if(length(value)==0 || lowered ~ /(^|[^a-z])(pending|replace|todo|tbd)([^a-z]|$)/){printf "incomplete evidence value for %s\n",key > "/dev/stderr"; failed=1}
    if(key ~ /(SECRET|PASSWORD|TOKEN|SIGNATURE|RAW_PAYLOAD|PAYMENT_INSTRUMENT)/){printf "forbidden sensitive evidence key %s\n",key > "/dev/stderr"; failed=1}
  }
  END {exit failed}
' "$evidence" || fail 'evidence contract failed'

value_for() {
  awk -v wanted="$1" 'index($0,"=")>0 && substr($0,1,index($0,"=")-1)==wanted {print substr($0,index($0,"=")+1); exit}' "$evidence"
}
require_evidence() {
  key=$1
  [ -n "$(value_for "$key")" ] || fail "missing evidence key: $key"
}

for key in \
  AUTOMATED_QUALITY_EVIDENCE_REFERENCE PROVIDER_NEUTRALITY_EVIDENCE_REFERENCE \
  SECURITY_REVIEW_EVIDENCE_REFERENCE FINANCIAL_INTEGRITY_EVIDENCE_REFERENCE \
  RELIABILITY_EVIDENCE_REFERENCE ACCESSIBILITY_EVIDENCE_REFERENCE \
  UNRESOLVED_CRITICAL_COUNT UNRESOLVED_HIGH_COUNT \
  UNRESOLVED_FINANCIAL_INTEGRITY_COUNT UNRESOLVED_RELIABILITY_COUNT \
  UNRESOLVED_ACCESSIBILITY_COUNT UNRESOLVED_PROVIDER_NEUTRALITY_COUNT \
  RELEASE_COMMIT REVIEWED_AT ENGINEERING_SIGNOFF_REFERENCE \
  SECURITY_SIGNOFF_REFERENCE FINANCE_SIGNOFF_REFERENCE PRODUCT_SIGNOFF_REFERENCE \
  OPERATIONS_SIGNOFF_REFERENCE SUPPORT_SIGNOFF_REFERENCE; do
  require_evidence "$key"
done

for key in \
  AUTOMATED_QUALITY_EVIDENCE_REFERENCE PROVIDER_NEUTRALITY_EVIDENCE_REFERENCE \
  SECURITY_REVIEW_EVIDENCE_REFERENCE FINANCIAL_INTEGRITY_EVIDENCE_REFERENCE \
  RELIABILITY_EVIDENCE_REFERENCE ACCESSIBILITY_EVIDENCE_REFERENCE \
  ENGINEERING_SIGNOFF_REFERENCE SECURITY_SIGNOFF_REFERENCE \
  FINANCE_SIGNOFF_REFERENCE PRODUCT_SIGNOFF_REFERENCE \
  OPERATIONS_SIGNOFF_REFERENCE SUPPORT_SIGNOFF_REFERENCE; do
  printf '%s' "$(value_for "$key")" | grep -Eq '^[a-z][a-z0-9+.-]*://[^[:space:]]+$' ||
    fail "$key must be a URI-like retained evidence reference"
done

for key in \
  UNRESOLVED_CRITICAL_COUNT UNRESOLVED_HIGH_COUNT \
  UNRESOLVED_FINANCIAL_INTEGRITY_COUNT UNRESOLVED_RELIABILITY_COUNT \
  UNRESOLVED_ACCESSIBILITY_COUNT UNRESOLVED_PROVIDER_NEUTRALITY_COUNT; do
  [ "$(value_for "$key")" = 0 ] || fail "$key must be zero"
done

printf '%s' "$(value_for RELEASE_COMMIT)" | grep -Eq '^[0-9a-f]{7,64}$' ||
  fail 'RELEASE_COMMIT must be a 7-64 character lowercase hexadecimal commit'
printf '%s' "$(value_for REVIEWED_AT)" | grep -Eq '^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$' ||
  fail 'REVIEWED_AT must be a UTC timestamp in YYYY-MM-DDTHH:MM:SSZ form'

echo 'Hosted checkout final acceptance verification passed.'
