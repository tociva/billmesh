-- +goose Up
ALTER TABLE provider_events
  ADD COLUMN provider_environment text,
  ADD COLUMN provider_merchant_account text,
  ADD COLUMN received_at timestamptz;

UPDATE provider_events pe
SET provider_environment = COALESCE(NULLIF(btrim(p.provider_environment), ''), 'legacy'),
    provider_merchant_account = COALESCE(NULLIF(btrim(p.provider_merchant_account), ''), NULLIF(btrim(pe.provider_account_id), ''), 'legacy-unscoped'),
    received_at = pe.created_at
FROM payments p
WHERE p.id = pe.billmesh_payment_id;

UPDATE provider_events
SET provider_environment = COALESCE(NULLIF(btrim(provider_environment), ''), 'legacy'),
    provider_merchant_account = COALESCE(NULLIF(btrim(provider_merchant_account), ''), NULLIF(btrim(provider_account_id), ''), 'legacy-unscoped'),
    received_at = COALESCE(received_at, created_at);

ALTER TABLE provider_events
  ALTER COLUMN provider_environment SET NOT NULL,
  ALTER COLUMN provider_merchant_account SET NOT NULL,
  ALTER COLUMN received_at SET NOT NULL,
  ALTER COLUMN received_at SET DEFAULT now(),
  ADD CONSTRAINT provider_events_environment_present
    CHECK (length(btrim(provider_environment)) BETWEEN 1 AND 64),
  ADD CONSTRAINT provider_events_merchant_present
    CHECK (length(btrim(provider_merchant_account)) BETWEEN 1 AND 255),
  DROP CONSTRAINT provider_events_provider_provider_event_id_key,
  ADD CONSTRAINT provider_events_delivery_identity_key
    UNIQUE (provider, provider_environment, provider_merchant_account, provider_event_id);

CREATE INDEX provider_events_delivery_received_idx
  ON provider_events(provider, provider_environment, provider_merchant_account, received_at DESC);

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (
    SELECT 1 FROM provider_events
    GROUP BY provider, provider_event_id HAVING count(*) > 1
  ) THEN
    RAISE EXCEPTION 'cannot roll back provider event identity migration while scoped duplicate event identities exist';
  END IF;
END
$$;
-- +goose StatementEnd

DROP INDEX provider_events_delivery_received_idx;
ALTER TABLE provider_events
  DROP CONSTRAINT provider_events_delivery_identity_key,
  ADD CONSTRAINT provider_events_provider_provider_event_id_key UNIQUE (provider, provider_event_id),
  DROP CONSTRAINT provider_events_merchant_present,
  DROP CONSTRAINT provider_events_environment_present,
  DROP COLUMN received_at,
  DROP COLUMN provider_merchant_account,
  DROP COLUMN provider_environment;
