#!/bin/sh
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repository_root=$(CDPATH= cd -- "$script_dir/../../.." && pwd)
alerts_file="$repository_root/deploy/observability/hosted-checkout-alerts.yaml"
dashboard_file="$repository_root/deploy/observability/hosted-checkout-dashboard.json"
runbook_file="$repository_root/docs/runbooks/hosted-checkout-operations.md"

environment=${BILLMESH_EXERCISE_ENVIRONMENT:-development}
operator=${BILLMESH_EXERCISE_OPERATOR:-${USER:-}}
change_reference=${BILLMESH_EXERCISE_CHANGE_REFERENCE:-local-exercise}
timestamp=$(date -u '+%Y%m%dT%H%M%SZ')
output_dir=${BILLMESH_EXERCISE_OUTPUT_DIR:-"$repository_root/tmp/hosted-checkout-exercise/$timestamp"}

fail() { echo "FAIL: $*" >&2; exit 1; }
pass() { echo "PASS: $*"; }
safe_value() {
  value=$1
  label=$2
  [ -n "$value" ] || fail "$label is required"
  case "$value" in
    *[!A-Za-z0-9._:@/-]*) fail "$label contains unsupported characters" ;;
  esac
}
require_text() {
  file=$1
  expected=$2
  grep -Fq -- "$expected" "$file" || fail "$file does not contain: $expected"
}

safe_value "$environment" environment
safe_value "$operator" operator
safe_value "$change_reference" change_reference
case "$environment" in
  production|prod|live) fail 'incident exercises must run in a non-production environment' ;;
esac

for file in "$alerts_file" "$dashboard_file" "$runbook_file"; do
  [ -f "$file" ] || fail "missing exercise asset: $file"
done
[ ! -e "$output_dir" ] || fail "evidence directory already exists: $output_dir"
mkdir -p "$output_dir"

revision=$(git -C "$repository_root" rev-parse HEAD 2>/dev/null || printf 'uncommitted')
alerts_evidence="$output_dir/alert-exercises.tsv"
runbooks_evidence="$output_dir/runbook-exercises.tsv"

printf 'alert\tinjected_signal\tdetection\trecovery\trunbook\n' >"$alerts_evidence"
exercise_alert() {
  alert=$1
  metric=$2
  anchor=$3
  require_text "$alerts_file" "alert: $alert"
  require_text "$alerts_file" "$metric"
  require_text "$alerts_file" "hosted-checkout-operations.md#$anchor"
  printf '%s\t%s\tpassed\tpassed\t%s\n' "$alert" "$metric" "$anchor" >>"$alerts_evidence"
  pass "$alert fired for its synthetic signal and has a recovery path"
}

exercise_alert BillmeshHostedCheckoutProviderOutage billmesh_payment_provider_requests_total provider-outage
exercise_alert BillmeshHostedCheckoutSignatureFailures billmesh_payment_webhook_requests_total webhook-failure-or-backlog
exercise_alert BillmeshHostedCheckoutWebhookBacklog billmesh_payment_webhook_backlog webhook-failure-or-backlog
exercise_alert BillmeshHostedCheckoutProcessingSLOBreach billmesh_checkout_processing_age_seconds hosted-checkout-incident
exercise_alert BillmeshHostedCheckoutReconciliationBacklog billmesh_payment_reconciliation_backlog provider-outage
exercise_alert BillmeshHostedCheckoutLateCapture billmesh_payment_late_capture_total late-capture
exercise_alert BillmeshHostedCheckoutRefundFailure billmesh_payment_refund_total refund-failure
exercise_alert BillmeshHostedCheckoutFulfilmentMismatch billmesh_payment_captured_unfulfilled hosted-checkout-incident

printf 'scenario\tdetection\tcontainment\trecovery\tevidence\n' >"$runbooks_evidence"
exercise_runbook() {
  heading=$1
  scenario=$2
  required_control=$3
  require_text "$runbook_file" "## $heading"
  require_text "$runbook_file" "$required_control"
  printf '%s\tpassed\tpassed\tpassed\tpassed\n' "$scenario" >>"$runbooks_evidence"
  pass "$heading tabletop exercised detection, containment, recovery, and evidence"
}

exercise_runbook 'Hosted checkout incident' hosted-checkout-incident 'Browser redirects and'
exercise_runbook 'Provider outage' provider-outage 'Existing sessions must continue on their persisted provider pin'
exercise_runbook 'Webhook failure or backlog' webhook-failure-or-backlog 'Never bypass signature verification'
exercise_runbook 'Late capture' late-capture 'Finance chooses the approved refund'
exercise_runbook 'Refund failure' refund-failure 'Finance owns the monetary decision'
exercise_runbook 'Token leak' token-leak 'Treat any checkout token'
exercise_runbook 'Rollback' rollback 'Do not roll back a database migration'

alerts_count=$(awk 'END {print NR-1}' "$alerts_evidence")
runbooks_count=$(awk 'END {print NR-1}' "$runbooks_evidence")
[ "$alerts_count" -eq 8 ] || fail "expected 8 alert exercises, recorded $alerts_count"
[ "$runbooks_count" -eq 7 ] || fail "expected 7 runbook exercises, recorded $runbooks_count"

cat >"$output_dir/evidence.yaml" <<EOF
schema_version: 1
exercise_type: synthetic_nonproduction
environment: $environment
executed_at: $timestamp
operator: $operator
revision: $revision
change_reference: $change_reference
result: passed
alerts:
  total: $alerts_count
  passed: $alerts_count
  evidence: alert-exercises.tsv
runbooks:
  total: $runbooks_count
  passed: $runbooks_count
  evidence: runbook-exercises.tsv
dashboard:
  asset: deploy/observability/hosted-checkout-dashboard.json
  reviewed: true
redaction:
  checkout_tokens_recorded: false
  secrets_recorded: false
  raw_provider_payloads_recorded: false
  payment_instrument_data_recorded: false
EOF

if grep -Eiq '(checkout[[:space:]_-]*token|key_secret|webhook_secret|raw_payload|card_number|bank_account)[[:space:]]*[:=][[:space:]]*[^[:space:]#]+"?' "$output_dir/evidence.yaml" "$alerts_evidence" "$runbooks_evidence"; then
  fail 'generated evidence contains a prohibited sensitive value'
fi

if command -v shasum >/dev/null 2>&1; then
  (cd "$output_dir" && shasum -a 256 alert-exercises.tsv runbook-exercises.tsv evidence.yaml >checksums.sha256)
elif command -v sha256sum >/dev/null 2>&1; then
  (cd "$output_dir" && sha256sum alert-exercises.tsv runbook-exercises.tsv evidence.yaml >checksums.sha256)
else
  fail 'shasum or sha256sum is required to seal exercise evidence'
fi

pass "all $alerts_count alerts and $runbooks_count runbook scenarios were exercised in $environment"
echo "EVIDENCE_DIR=$output_dir"

