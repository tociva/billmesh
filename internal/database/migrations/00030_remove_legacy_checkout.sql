-- +goose Up
-- Billmesh is pre-launch: hosted checkout is the only checkout contract. Refuse
-- to reinterpret legacy rows so operators must explicitly recreate or migrate
-- development databases before applying this destructive schema cleanup.
-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM payments WHERE checkout_contract <> 'hosted_v1') THEN
    RAISE EXCEPTION 'legacy checkout payments must be removed before applying hosted-only schema';
  END IF;
END;
$$;
-- +goose StatementEnd

UPDATE products
SET billing_policy = jsonb_set(
  jsonb_set(billing_policy, '{checkout,presentation}', '"redirect"'::jsonb, true),
  '{checkout,confirmation}', '"webhook"'::jsonb, true
);

ALTER TABLE checkout_sessions
  DROP CONSTRAINT checkout_sessions_payment_pin_fk;
ALTER TABLE payments
  DROP CONSTRAINT payments_hosted_identity_unique,
  DROP CONSTRAINT payments_hosted_provider_pin_required,
  DROP CONSTRAINT payments_checkout_contract_check,
  DROP CONSTRAINT payments_provider_provider_order_id_key,
  DROP CONSTRAINT payments_provider_receipt_format,
  DROP CONSTRAINT payments_checkout_confirmation_hash_format,
  DROP CONSTRAINT payments_checkout_confirmation_pair;

DROP INDEX payments_provider_receipt_idx;
DROP INDEX provider_events_order_ref_idx;
DROP INDEX reconciliation_issues_identity_idx;

ALTER TABLE payments
  RENAME COLUMN provider_receipt TO provider_idempotency_reference;
ALTER TABLE payments
  DROP COLUMN provider_order_id,
  DROP COLUMN checkout_confirmation_hash,
  DROP COLUMN checkout_confirmed_at,
  ALTER COLUMN checkout_contract SET DEFAULT 'hosted_v1',
  ALTER COLUMN provider_merchant_account DROP DEFAULT,
  ADD CONSTRAINT payments_checkout_contract_check CHECK (checkout_contract = 'hosted_v1'),
  ADD CONSTRAINT payments_hosted_provider_pin_required CHECK (
    provider_environment IS NOT NULL
    AND length(btrim(provider_environment)) BETWEEN 1 AND 64
    AND length(btrim(provider_merchant_account)) BETWEEN 1 AND 255
  ),
  ADD CONSTRAINT payments_provider_idempotency_reference_format CHECK (
    provider_idempotency_reference IS NULL OR (
      length(provider_idempotency_reference) BETWEEN 1 AND 255
      AND provider_idempotency_reference ~ '^[ -~]+$'
    )
  ),
  ADD CONSTRAINT payments_hosted_identity_unique
    UNIQUE (id, account_id, provider, provider_environment, provider_merchant_account, purpose, checkout_contract);

CREATE UNIQUE INDEX payments_provider_idempotency_reference_idx
  ON payments(provider, provider_environment, provider_merchant_account, provider_idempotency_reference)
  WHERE provider_idempotency_reference IS NOT NULL;
CREATE UNIQUE INDEX payments_provider_object_identity_idx
  ON payments(provider, provider_environment, provider_merchant_account, provider_object_id)
  WHERE provider_object_id IS NOT NULL;

ALTER TABLE checkout_sessions
  ADD CONSTRAINT checkout_sessions_payment_pin_fk
    FOREIGN KEY (
      payment_id, account_id, provider, provider_environment,
      provider_merchant_account, purpose, checkout_contract
    ) REFERENCES payments(
      id, account_id, provider, provider_environment,
      provider_merchant_account, purpose, checkout_contract
    );

ALTER TABLE reconciliation_attempts
  RENAME COLUMN provider_order_id TO provider_object_id;
ALTER TABLE reconciliation_issues
  RENAME COLUMN provider_order_id TO provider_object_id;
ALTER TABLE reconciliation_issues
  ALTER COLUMN provider_merchant_account DROP DEFAULT,
  DROP CONSTRAINT reconciliation_issues_issue_type_check,
  ADD CONSTRAINT reconciliation_issues_issue_type_check CHECK (issue_type IN (
    'provider_authentication', 'provider_object_missing', 'provider_response_invalid',
    'orphan_object', 'captured_payment_missing', 'capture_mismatch',
    'invoice_mismatch', 'ledger_mismatch', 'refund_mismatch',
    'late_capture', 'payment_unresolved', 'provider_terminal_state'
  ));
CREATE UNIQUE INDEX reconciliation_issues_identity_idx
  ON reconciliation_issues (
    provider,
    provider_environment,
    provider_merchant_account,
    issue_type,
    COALESCE(payment_id, '00000000-0000-0000-0000-000000000000'::uuid),
    COALESCE(provider_object_id, ''),
    COALESCE(provider_payment_id, ''),
    COALESCE(provider_refund_id, '')
  )
  WHERE status <> 'resolved';

ALTER TABLE provider_events
  RENAME COLUMN provider_order_id TO provider_object_id;
CREATE INDEX provider_events_object_ref_idx
  ON provider_events(provider, provider_environment, provider_merchant_account, provider_object_id)
  WHERE provider_object_id IS NOT NULL;

ALTER TABLE provider_reconciliation_checkpoints
  ALTER COLUMN provider_merchant_account DROP DEFAULT;

-- +goose Down
-- Legacy browser checkout, confirmation, and unscoped provider identities were
-- intentionally deleted. Restoring them would recreate an unsupported public
-- contract, so rollback requires restoring an earlier database snapshot.
-- +goose StatementBegin
DO $$
BEGIN
  RAISE EXCEPTION 'hosted-only checkout schema is irreversible; restore a pre-migration database snapshot instead';
END;
$$;
-- +goose StatementEnd
