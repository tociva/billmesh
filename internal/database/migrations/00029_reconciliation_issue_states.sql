-- +goose Up
ALTER TABLE reconciliation_issues
  DROP CONSTRAINT reconciliation_issues_issue_type_check,
  ADD CONSTRAINT reconciliation_issues_issue_type_check CHECK (issue_type IN (
    'provider_authentication', 'provider_order_missing', 'provider_response_invalid',
    'orphan_order', 'captured_payment_missing', 'capture_mismatch',
    'invoice_mismatch', 'ledger_mismatch', 'refund_mismatch',
    'late_capture', 'payment_unresolved', 'provider_terminal_state'
  ));

-- +goose Down
ALTER TABLE reconciliation_issues
  DROP CONSTRAINT reconciliation_issues_issue_type_check,
  ADD CONSTRAINT reconciliation_issues_issue_type_check CHECK (issue_type IN (
    'provider_authentication', 'provider_order_missing', 'provider_response_invalid',
    'orphan_order', 'captured_payment_missing', 'capture_mismatch',
    'invoice_mismatch', 'ledger_mismatch', 'refund_mismatch'
  ));
