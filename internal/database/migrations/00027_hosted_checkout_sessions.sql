-- +goose Up
ALTER TABLE payments
  DROP CONSTRAINT payments_purpose_check,
  DROP CONSTRAINT payments_provider_environment_required;
UPDATE payments
SET purpose = CASE purpose
  WHEN 'subscription' THEN 'subscription_transition'
  WHEN 'credit_pack' THEN 'credit_pack_purchase'
  ELSE purpose
END;
ALTER TABLE payments
  ALTER COLUMN purpose SET DEFAULT 'credit_pack_purchase',
  ADD CONSTRAINT payments_purpose_check
    CHECK (purpose IN ('subscription_transition', 'credit_pack_purchase')),
  ADD COLUMN checkout_contract text NOT NULL DEFAULT 'legacy_provider',
  ADD COLUMN provider_merchant_account text NOT NULL DEFAULT 'legacy-unscoped',
  ADD COLUMN provider_object_id text;

UPDATE payments SET provider_object_id = provider_order_id WHERE provider_order_id IS NOT NULL;

ALTER TABLE payments
  ADD CONSTRAINT payments_provider_name_format
    CHECK (provider ~ '^[a-z][a-z0-9_-]{0,63}$'),
  ADD CONSTRAINT payments_checkout_contract_check
    CHECK (checkout_contract IN ('legacy_provider', 'hosted_v1')),
  ADD CONSTRAINT payments_provider_merchant_account_present
    CHECK (length(btrim(provider_merchant_account)) BETWEEN 1 AND 255),
  ADD CONSTRAINT payments_hosted_provider_pin_required
    CHECK (
      checkout_contract <> 'hosted_v1'
      OR (
        provider_environment IS NOT NULL
        AND length(btrim(provider_environment)) BETWEEN 1 AND 64
        AND provider_merchant_account <> 'legacy-unscoped'
      )
    ),
  ADD CONSTRAINT payments_hosted_identity_unique
    UNIQUE (id, account_id, provider, provider_environment, provider_merchant_account, purpose, checkout_contract);

CREATE INDEX payments_provider_object_lookup_idx
  ON payments(provider, provider_environment, provider_merchant_account, provider_object_id)
  WHERE provider_object_id IS NOT NULL;
CREATE INDEX payments_provider_payment_lookup_idx
  ON payments(provider, provider_environment, provider_merchant_account, provider_payment_id)
  WHERE provider_payment_id IS NOT NULL;

ALTER TABLE subscription_transitions
  ADD CONSTRAINT subscription_transitions_hosted_subject_unique
    UNIQUE (id, account_id, product_id);
ALTER TABLE credit_packs
  ADD CONSTRAINT credit_packs_hosted_subject_unique
    UNIQUE (id, product_id);

CREATE TABLE credit_pack_purchases (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  account_id uuid NOT NULL REFERENCES billing_accounts(id),
  product_id uuid NOT NULL REFERENCES products(id),
  credit_pack_id uuid NOT NULL,
  application text NOT NULL CHECK (application ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$'),
  environment text NOT NULL CHECK (environment ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$'),
  credits bigint NOT NULL CHECK (credits > 0),
  amount_minor bigint NOT NULL CHECK (amount_minor > 0),
  currency char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
  status text NOT NULL CHECK (status IN (
    'requires_payment', 'processing', 'completed', 'failed', 'cancelled', 'expired'
  )),
  failure_code text CHECK (failure_code IS NULL OR failure_code IN (
    'checkout_unavailable', 'checkout_expired', 'checkout_cancelled',
    'payment_failed', 'payment_processing_timeout',
    'payment_verification_failed', 'provider_unavailable',
    'provider_invalid_response'
  )),
  idempotency_key text NOT NULL CHECK (length(idempotency_key) BETWEEN 1 AND 200),
  request_hash text NOT NULL CHECK (request_hash ~ '^[0-9a-f]{64}$'),
  checkout_expires_at timestamptz NOT NULL,
  revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT credit_pack_purchases_pack_product_fk
    FOREIGN KEY (credit_pack_id, product_id) REFERENCES credit_packs(id, product_id),
  CONSTRAINT credit_pack_purchases_failure_state_check CHECK (
    (status IN ('requires_payment', 'processing', 'completed') AND failure_code IS NULL)
    OR (status IN ('failed', 'cancelled', 'expired') AND failure_code IS NOT NULL)
  ),
  CONSTRAINT credit_pack_purchases_expiry_check CHECK (checkout_expires_at > created_at),
  CONSTRAINT credit_pack_purchases_subject_unique UNIQUE (id, account_id, product_id),
  CONSTRAINT credit_pack_purchases_idempotency_unique UNIQUE (
    application, environment, account_id, product_id, idempotency_key
  )
);

CREATE INDEX credit_pack_purchases_account_product_idx
  ON credit_pack_purchases(account_id, product_id, created_at DESC);
CREATE INDEX credit_pack_purchases_state_idx
  ON credit_pack_purchases(status, updated_at, id);

CREATE TABLE checkout_sessions (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  purpose text NOT NULL CHECK (purpose IN ('subscription_transition', 'credit_pack_purchase')),
  subscription_transition_id uuid,
  credit_pack_purchase_id uuid,
  account_id uuid NOT NULL REFERENCES billing_accounts(id),
  product_id uuid NOT NULL REFERENCES products(id),
  application text NOT NULL CHECK (application ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$'),
  environment text NOT NULL CHECK (environment ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$'),
  payment_id uuid NOT NULL UNIQUE,
  amount_minor bigint NOT NULL CHECK (amount_minor > 0),
  currency char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
  state text NOT NULL CHECK (state IN (
    'open', 'launched', 'abandoned', 'processing',
    'completed', 'failed', 'cancelled', 'expired'
  )),
  failure_code text CHECK (failure_code IS NULL OR failure_code IN (
    'checkout_unavailable', 'checkout_expired', 'checkout_cancelled',
    'payment_failed', 'payment_processing_timeout',
    'payment_verification_failed', 'provider_unavailable',
    'provider_invalid_response'
  )),
  token_hash bytea NOT NULL CHECK (octet_length(token_hash) = 32),
  token_version smallint NOT NULL DEFAULT 1 CHECK (token_version > 0),
  checkout_base_url text NOT NULL CHECK (
    checkout_base_url = btrim(checkout_base_url) AND length(checkout_base_url) BETWEEN 1 AND 2048
  ),
  success_url text NOT NULL CHECK (length(success_url) BETWEEN 1 AND 2048),
  cancel_url text NOT NULL CHECK (length(cancel_url) BETWEEN 1 AND 2048),
  branding_snapshot jsonb NOT NULL DEFAULT '{}'::jsonb
    CHECK (jsonb_typeof(branding_snapshot) = 'object'),
  provider text NOT NULL,
  provider_environment text NOT NULL CHECK (length(btrim(provider_environment)) BETWEEN 1 AND 64),
  provider_merchant_account text NOT NULL CHECK (length(btrim(provider_merchant_account)) BETWEEN 1 AND 255),
  adapter_contract_version smallint NOT NULL DEFAULT 1 CHECK (adapter_contract_version > 0),
  checkout_contract text NOT NULL DEFAULT 'hosted_v1' CHECK (checkout_contract = 'hosted_v1'),
  operation text NOT NULL CHECK (operation IN ('create', 'retry')),
  idempotency_key text NOT NULL CHECK (length(idempotency_key) BETWEEN 1 AND 200),
  request_hash text NOT NULL CHECK (request_hash ~ '^[0-9a-f]{64}$'),
  expires_at timestamptz NOT NULL,
  processing_deadline_at timestamptz NOT NULL,
  schema_version smallint NOT NULL DEFAULT 1 CHECK (schema_version > 0),
  version bigint NOT NULL DEFAULT 1 CHECK (version > 0),
  launched_at timestamptz,
  completed_at timestamptz,
  cancelled_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT checkout_sessions_subject_check CHECK (
    (
      purpose = 'subscription_transition'
      AND subscription_transition_id IS NOT NULL
      AND credit_pack_purchase_id IS NULL
    ) OR (
      purpose = 'credit_pack_purchase'
      AND subscription_transition_id IS NULL
      AND credit_pack_purchase_id IS NOT NULL
    )
  ),
  CONSTRAINT checkout_sessions_failure_state_check CHECK (
    (state IN ('open', 'launched', 'abandoned', 'processing', 'completed') AND failure_code IS NULL)
    OR (state IN ('failed', 'cancelled', 'expired') AND failure_code IS NOT NULL)
  ),
  CONSTRAINT checkout_sessions_expiry_check CHECK (
    expires_at > created_at AND processing_deadline_at >= expires_at
  ),
  CONSTRAINT checkout_sessions_transition_fk
    FOREIGN KEY (subscription_transition_id, account_id, product_id)
    REFERENCES subscription_transitions(id, account_id, product_id),
  CONSTRAINT checkout_sessions_credit_purchase_fk
    FOREIGN KEY (credit_pack_purchase_id, account_id, product_id)
    REFERENCES credit_pack_purchases(id, account_id, product_id),
  CONSTRAINT checkout_sessions_payment_pin_fk
    FOREIGN KEY (
      payment_id, account_id, provider, provider_environment,
      provider_merchant_account, purpose, checkout_contract
    ) REFERENCES payments(
      id, account_id, provider, provider_environment,
      provider_merchant_account, purpose, checkout_contract
    )
);

-- +goose StatementBegin
CREATE FUNCTION validate_checkout_session_financial_snapshot()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
  subject_expiry timestamptz;
  subject_amount bigint;
  subject_currency char(3);
  payment_amount bigint;
  payment_currency char(3);
BEGIN
  IF NEW.purpose = 'subscription_transition' THEN
    SELECT checkout_expires_at, price_minor, currency
    INTO subject_expiry, subject_amount, subject_currency
    FROM subscription_transitions
    WHERE id = NEW.subscription_transition_id;
  ELSE
    SELECT checkout_expires_at, amount_minor, currency
    INTO subject_expiry, subject_amount, subject_currency
    FROM credit_pack_purchases
    WHERE id = NEW.credit_pack_purchase_id;
  END IF;

  SELECT amount_minor, currency
  INTO payment_amount, payment_currency
  FROM payments
  WHERE id = NEW.payment_id;

  IF subject_expiry IS NULL OR subject_expiry IS DISTINCT FROM NEW.expires_at THEN
    RAISE EXCEPTION 'checkout session expiry does not match payable resource';
  END IF;
  IF subject_amount IS DISTINCT FROM NEW.amount_minor
     OR subject_currency IS DISTINCT FROM NEW.currency THEN
    RAISE EXCEPTION 'checkout session amount or currency does not match payable resource';
  END IF;
  IF payment_amount IS DISTINCT FROM NEW.amount_minor
     OR payment_currency IS DISTINCT FROM NEW.currency THEN
    RAISE EXCEPTION 'checkout session amount or currency does not match payment';
  END IF;
  RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER checkout_sessions_financial_snapshot_trigger
BEFORE INSERT OR UPDATE OF subscription_transition_id, credit_pack_purchase_id,
  payment_id, amount_minor, currency, expires_at
ON checkout_sessions
FOR EACH ROW EXECUTE FUNCTION validate_checkout_session_financial_snapshot();

CREATE UNIQUE INDEX checkout_sessions_token_hash_idx ON checkout_sessions(token_hash);
CREATE UNIQUE INDEX checkout_sessions_idempotency_idx
  ON checkout_sessions(
    application, environment, account_id, product_id, purpose, operation,
    COALESCE(subscription_transition_id, credit_pack_purchase_id), idempotency_key
  );
CREATE UNIQUE INDEX checkout_sessions_active_transition_idx
  ON checkout_sessions(subscription_transition_id)
  WHERE subscription_transition_id IS NOT NULL
    AND state IN ('open', 'launched', 'abandoned', 'processing');
CREATE UNIQUE INDEX checkout_sessions_active_credit_purchase_idx
  ON checkout_sessions(credit_pack_purchase_id)
  WHERE credit_pack_purchase_id IS NOT NULL
    AND state IN ('open', 'launched', 'abandoned', 'processing');
CREATE INDEX checkout_sessions_expiry_idx
  ON checkout_sessions(expires_at, id)
  WHERE state IN ('open', 'launched', 'abandoned');
CREATE INDEX checkout_sessions_processing_deadline_idx
  ON checkout_sessions(processing_deadline_at, id)
  WHERE state = 'processing';
CREATE INDEX checkout_sessions_transition_idx
  ON checkout_sessions(subscription_transition_id, created_at DESC)
  WHERE subscription_transition_id IS NOT NULL;
CREATE INDEX checkout_sessions_credit_purchase_idx
  ON checkout_sessions(credit_pack_purchase_id, created_at DESC)
  WHERE credit_pack_purchase_id IS NOT NULL;
CREATE INDEX checkout_sessions_provider_support_idx
  ON checkout_sessions(provider, provider_environment, provider_merchant_account, payment_id);
CREATE INDEX checkout_sessions_state_metrics_idx
  ON checkout_sessions(state, updated_at, id);

ALTER TABLE reconciliation_issues
  DROP CONSTRAINT reconciliation_issues_provider_check,
  ADD COLUMN provider_merchant_account text NOT NULL DEFAULT 'legacy-unscoped',
  ADD CONSTRAINT reconciliation_issues_provider_format
    CHECK (provider ~ '^[a-z][a-z0-9_-]{0,63}$'),
  ADD CONSTRAINT reconciliation_issues_provider_environment_present
    CHECK (length(btrim(provider_environment)) BETWEEN 1 AND 64),
  ADD CONSTRAINT reconciliation_issues_provider_merchant_present
    CHECK (length(btrim(provider_merchant_account)) BETWEEN 1 AND 255);
DROP INDEX reconciliation_issues_identity_idx;
CREATE UNIQUE INDEX reconciliation_issues_identity_idx
  ON reconciliation_issues (
    provider,
    provider_environment,
    provider_merchant_account,
    issue_type,
    COALESCE(payment_id, '00000000-0000-0000-0000-000000000000'::uuid),
    COALESCE(provider_order_id, ''),
    COALESCE(provider_payment_id, ''),
    COALESCE(provider_refund_id, '')
  )
  WHERE status <> 'resolved';

ALTER TABLE provider_reconciliation_checkpoints
  DROP CONSTRAINT provider_reconciliation_checkpoints_provider_check,
  DROP CONSTRAINT provider_reconciliation_checkpoints_pkey,
  ADD COLUMN provider_merchant_account text NOT NULL DEFAULT 'legacy-unscoped',
  ADD CONSTRAINT provider_reconciliation_checkpoints_provider_format
    CHECK (provider ~ '^[a-z][a-z0-9_-]{0,63}$'),
  ADD CONSTRAINT provider_reconciliation_checkpoints_provider_environment_present
    CHECK (length(btrim(provider_environment)) BETWEEN 1 AND 64),
  ADD CONSTRAINT provider_reconciliation_checkpoints_provider_merchant_present
    CHECK (length(btrim(provider_merchant_account)) BETWEEN 1 AND 255),
  ADD PRIMARY KEY (provider, provider_environment, provider_merchant_account);

DROP INDEX payments_reconciliation_idx;
CREATE INDEX payments_reconciliation_idx
  ON payments (COALESCE(reconciliation_next_attempt_at, last_reconciled_at, created_at), id)
  WHERE provider_object_id IS NOT NULL
    AND status IN ('created', 'authorized')
    AND reconciliation_outcome IS DISTINCT FROM 'attention_required';
DROP INDEX payments_finance_reconciliation_idx;
CREATE INDEX payments_finance_reconciliation_idx
  ON payments (provider, provider_environment, provider_merchant_account,
    COALESCE(finance_reconciled_at, updated_at, created_at), id)
  WHERE status IN ('captured', 'refunded');

-- +goose Down
-- Hosted checkout rows contain security and financial correlation evidence.
-- Refuse a destructive schema rollback until operators have paused creation,
-- completed or exported every session, and removed the rows through an audited
-- procedure. Application rollback leaves this additive schema in place.
-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM checkout_sessions) THEN
    RAISE EXCEPTION 'cannot roll back hosted checkout migration while checkout_sessions contains evidence';
  END IF;
  IF EXISTS (SELECT 1 FROM credit_pack_purchases) THEN
    RAISE EXCEPTION 'cannot roll back hosted checkout migration while credit_pack_purchases contains evidence';
  END IF;
  IF EXISTS (SELECT 1 FROM payments WHERE checkout_contract = 'hosted_v1') THEN
    RAISE EXCEPTION 'cannot roll back hosted checkout migration while hosted_v1 payments contain evidence';
  END IF;
END;
$$;
-- +goose StatementEnd

DROP INDEX payments_finance_reconciliation_idx;
CREATE INDEX payments_finance_reconciliation_idx
  ON payments (COALESCE(finance_reconciled_at, updated_at, created_at), id)
  WHERE provider = 'razorpay' AND status IN ('captured', 'refunded');
DROP INDEX payments_reconciliation_idx;
CREATE INDEX payments_reconciliation_idx
  ON payments (COALESCE(reconciliation_next_attempt_at, last_reconciled_at, created_at), id)
  WHERE provider = 'razorpay' AND provider_order_id IS NOT NULL
    AND status IN ('created', 'authorized')
    AND reconciliation_outcome IS DISTINCT FROM 'attention_required';

ALTER TABLE provider_reconciliation_checkpoints
  DROP CONSTRAINT provider_reconciliation_checkpoints_pkey,
  DROP CONSTRAINT provider_reconciliation_checkpoints_provider_merchant_present,
  DROP CONSTRAINT provider_reconciliation_checkpoints_provider_environment_present,
  DROP CONSTRAINT provider_reconciliation_checkpoints_provider_format,
  DROP COLUMN provider_merchant_account,
  ADD CONSTRAINT provider_reconciliation_checkpoints_provider_check CHECK (provider = 'razorpay'),
  ADD PRIMARY KEY (provider, provider_environment);

DROP INDEX reconciliation_issues_identity_idx;
ALTER TABLE reconciliation_issues
  DROP CONSTRAINT reconciliation_issues_provider_merchant_present,
  DROP CONSTRAINT reconciliation_issues_provider_environment_present,
  DROP CONSTRAINT reconciliation_issues_provider_format,
  DROP COLUMN provider_merchant_account,
  ADD CONSTRAINT reconciliation_issues_provider_check CHECK (provider = 'razorpay');
CREATE UNIQUE INDEX reconciliation_issues_identity_idx
  ON reconciliation_issues (
    provider,
    provider_environment,
    issue_type,
    COALESCE(payment_id, '00000000-0000-0000-0000-000000000000'::uuid),
    COALESCE(provider_order_id, ''),
    COALESCE(provider_payment_id, ''),
    COALESCE(provider_refund_id, '')
  )
  WHERE status <> 'resolved';

DROP TRIGGER checkout_sessions_financial_snapshot_trigger ON checkout_sessions;
DROP FUNCTION validate_checkout_session_financial_snapshot();
DROP TABLE checkout_sessions;
DROP INDEX credit_pack_purchases_state_idx;
DROP INDEX credit_pack_purchases_account_product_idx;
DROP TABLE credit_pack_purchases;
ALTER TABLE credit_packs DROP CONSTRAINT credit_packs_hosted_subject_unique;
ALTER TABLE subscription_transitions DROP CONSTRAINT subscription_transitions_hosted_subject_unique;

DROP INDEX payments_provider_payment_lookup_idx;
DROP INDEX payments_provider_object_lookup_idx;
ALTER TABLE payments
  DROP CONSTRAINT payments_hosted_identity_unique,
  DROP CONSTRAINT payments_hosted_provider_pin_required,
  DROP CONSTRAINT payments_provider_merchant_account_present,
  DROP CONSTRAINT payments_checkout_contract_check,
  DROP CONSTRAINT payments_provider_name_format,
  DROP COLUMN provider_object_id,
  DROP COLUMN provider_merchant_account,
  DROP COLUMN checkout_contract,
  DROP CONSTRAINT payments_purpose_check;
UPDATE payments
SET purpose = CASE purpose
  WHEN 'subscription_transition' THEN 'subscription'
  WHEN 'credit_pack_purchase' THEN 'credit_pack'
  ELSE purpose
END;
ALTER TABLE payments
  ALTER COLUMN purpose SET DEFAULT 'credit_pack',
  ADD CONSTRAINT payments_purpose_check CHECK (purpose IN ('credit_pack', 'subscription')),
  ADD CONSTRAINT payments_provider_environment_required
    CHECK ((provider_receipt IS NULL) = (provider_environment IS NULL));
