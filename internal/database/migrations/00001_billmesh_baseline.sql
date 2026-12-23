-- +goose Up
-- Billmesh pre-launch baseline generated from the verified final schema.
-- Historical data backfills are intentionally omitted because this baseline is
-- only valid for newly created databases.


-- Dumped from database version 17.6
-- Dumped by pg_dump version 17.6

SET statement_timeout = 0;
SET lock_timeout = 0;
SET idle_in_transaction_session_timeout = 0;
SET transaction_timeout = 0;
SET client_encoding = 'UTF8';
SET standard_conforming_strings = on;
SELECT pg_catalog.set_config('search_path', '', false);
SET check_function_bodies = false;
SET xmloption = content;
SET client_min_messages = warning;
SET row_security = off;

--
-- Name: billmesh; Type: SCHEMA; Schema: -; Owner: -
--

-- Fresh deployments may provision the application schema before migrations
-- run. Drop it only when it is empty: omitting CASCADE makes PostgreSQL refuse
-- to destroy a schema that already contains objects or data.
DROP SCHEMA IF EXISTS {{schema}};

CREATE SCHEMA {{schema}};


--
-- Name: btree_gist; Type: EXTENSION; Schema: -; Owner: -
--

CREATE EXTENSION IF NOT EXISTS btree_gist WITH SCHEMA {{schema}};


--
-- Name: pgcrypto; Type: EXTENSION; Schema: -; Owner: -
--

CREATE EXTENSION IF NOT EXISTS pgcrypto WITH SCHEMA public;


--
-- Name: payment_status; Type: TYPE; Schema: billmesh; Owner: -
--

CREATE TYPE {{schema}}.payment_status AS ENUM (
    'created',
    'authorized',
    'captured',
    'failed',
    'refunded'
);


--
-- Name: reservation_status; Type: TYPE; Schema: billmesh; Owner: -
--

CREATE TYPE {{schema}}.reservation_status AS ENUM (
    'reserved',
    'settled',
    'released',
    'expired'
);


--
-- Name: subscription_status; Type: TYPE; Schema: billmesh; Owner: -
--

CREATE TYPE {{schema}}.subscription_status AS ENUM (
    'pending',
    'active',
    'past_due',
    'cancelled',
    'expired'
);


--
-- Name: audit_delegation_client_profile(); Type: FUNCTION; Schema: billmesh; Owner: -
--

-- +goose StatementBegin
CREATE FUNCTION {{schema}}.audit_delegation_client_profile() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
  INSERT INTO delegation_client_profile_events(
    authorizer_client_id, actor_client_id, action, before_profile, after_profile, changed_by
  ) VALUES (
    CASE WHEN TG_OP = 'DELETE' THEN OLD.authorizer_client_id ELSE NEW.authorizer_client_id END,
    CASE WHEN TG_OP = 'DELETE' THEN OLD.actor_client_id ELSE NEW.actor_client_id END,
    lower(TG_OP),
    CASE WHEN TG_OP IN ('UPDATE', 'DELETE') THEN to_jsonb(OLD) END,
    CASE WHEN TG_OP IN ('INSERT', 'UPDATE') THEN to_jsonb(NEW) END,
    session_user
  );
  IF TG_OP = 'DELETE' THEN
    RETURN OLD;
  END IF;
  RETURN NEW;
END;
$$;
-- +goose StatementEnd


--
-- Name: bump_billing_state_revision(); Type: FUNCTION; Schema: billmesh; Owner: -
--

-- +goose StatementBegin
CREATE FUNCTION {{schema}}.bump_billing_state_revision() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
  resolved_account uuid;
  resolved_product uuid;
BEGIN
  resolved_account := CASE WHEN TG_OP = 'DELETE' THEN OLD.account_id ELSE NEW.account_id END;
  resolved_product := CASE WHEN TG_OP = 'DELETE' THEN OLD.product_id ELSE NEW.product_id END;
  INSERT INTO billing_state_revisions(account_id, product_id, revision, updated_at)
  VALUES(resolved_account, resolved_product, 1, now())
  ON CONFLICT(account_id, product_id)
  DO UPDATE SET revision = billing_state_revisions.revision + 1, updated_at = now();
  RETURN CASE WHEN TG_OP = 'DELETE' THEN OLD ELSE NEW END;
END;
$$;
-- +goose StatementEnd


--
-- Name: bump_catalogue_revision(); Type: FUNCTION; Schema: billmesh; Owner: -
--

-- +goose StatementBegin
CREATE FUNCTION {{schema}}.bump_catalogue_revision() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
  resolved_product uuid;
BEGIN
  IF TG_TABLE_NAME = 'products' THEN
    resolved_product := CASE WHEN TG_OP = 'DELETE' THEN OLD.id ELSE NEW.id END;
  ELSE
    resolved_product := CASE WHEN TG_OP = 'DELETE' THEN OLD.product_id ELSE NEW.product_id END;
  END IF;
  INSERT INTO catalogue_revisions(product_id, revision, updated_at)
  VALUES(resolved_product, 1, now())
  ON CONFLICT(product_id)
  DO UPDATE SET revision = catalogue_revisions.revision + 1, updated_at = now();
  RETURN CASE WHEN TG_OP = 'DELETE' THEN OLD ELSE NEW END;
END;
$$;
-- +goose StatementEnd


--
-- Name: configure_product_delegation(uuid, text, text, jsonb, boolean, bigint); Type: FUNCTION; Schema: billmesh; Owner: -
--

-- +goose StatementBegin
CREATE FUNCTION {{schema}}.configure_product_delegation(p_product_id uuid, p_environment text, p_authorizer_client_id text, p_actors jsonb, p_enabled boolean, p_expected_version bigint) RETURNS bigint
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO {{schema}}, 'pg_catalog'
    AS $_$
DECLARE
  product_slug text;
  product_active boolean;
  current_version bigint;
  saved_version bigint;
  before_configuration jsonb;
  after_configuration jsonb;
  actor_count integer;
  enabled_actor_count integer;
BEGIN
  IF p_expected_version IS NULL OR p_expected_version < 0 THEN
    RAISE EXCEPTION 'expected_version must be zero or greater' USING ERRCODE = '23514';
  END IF;
  IF p_enabled IS NULL THEN
    RAISE EXCEPTION 'enabled is required' USING ERRCODE = '23514';
  END IF;
  IF p_environment IS NULL OR btrim(p_environment) !~ '^[a-z][a-z0-9-]{0,62}$' THEN
    RAISE EXCEPTION 'invalid delegation environment' USING ERRCODE = '23514';
  END IF;
  IF p_authorizer_client_id IS NULL OR btrim(p_authorizer_client_id) = '' OR length(btrim(p_authorizer_client_id)) > 255 THEN
    RAISE EXCEPTION 'invalid authorizer client ID' USING ERRCODE = '23514';
  END IF;

  p_environment := btrim(p_environment);
  p_authorizer_client_id := btrim(p_authorizer_client_id);

  IF p_actors IS NULL OR jsonb_typeof(p_actors) <> 'array' THEN
    RAISE EXCEPTION 'actors must be an array' USING ERRCODE = '23514';
  END IF;

  SELECT count(*), count(*) FILTER (WHERE COALESCE(actor.enabled, false))
  INTO actor_count, enabled_actor_count
  FROM jsonb_to_recordset(p_actors) AS actor(client_id text, profile text, actor_type text, enabled boolean);

  IF p_enabled AND enabled_actor_count = 0 THEN
    RAISE EXCEPTION 'enabled delegation configurations require at least one enabled actor' USING ERRCODE = '23514';
  END IF;

  IF EXISTS (
    SELECT 1
    FROM jsonb_to_recordset(p_actors) AS actor(client_id text, profile text, actor_type text, enabled boolean)
    WHERE actor.client_id IS NULL OR btrim(actor.client_id) = '' OR length(btrim(actor.client_id)) > 255
       OR actor.profile IS NULL OR actor.actor_type IS NULL OR actor.enabled IS NULL
       OR btrim(actor.client_id) = p_authorizer_client_id
       OR NOT (
         (actor.profile = 'catalogue' AND actor.actor_type = 'service') OR
         (actor.profile = 'billing' AND actor.actor_type IN ('user', 'service')) OR
         (actor.profile = 'runtime' AND actor.actor_type = 'service')
       )
  ) THEN
    RAISE EXCEPTION 'invalid delegation actor binding' USING ERRCODE = '23514';
  END IF;

  IF actor_count <> (SELECT count(DISTINCT btrim(actor.client_id)) FROM jsonb_to_recordset(p_actors) AS actor(client_id text)) THEN
    RAISE EXCEPTION 'delegation actor client IDs must be unique' USING ERRCODE = '23514';
  END IF;

  SELECT slug, active INTO STRICT product_slug, product_active
  FROM products
  WHERE id = p_product_id
  FOR UPDATE;

  IF p_enabled AND NOT product_active THEN
    RAISE EXCEPTION 'archived products cannot enable delegated access' USING ERRCODE = '23514';
  END IF;

  SELECT jsonb_build_object(
    'product_id', configuration.product_id,
    'environment', configuration.environment,
    'authorizer_client_id', configuration.authorizer_client_id,
    'enabled', configuration.enabled,
    'version', configuration.version,
    'actors', COALESCE((
      SELECT jsonb_agg(jsonb_build_object(
        'client_id', actor.actor_client_id,
        'profile', actor.profile,
        'actor_type', actor.actor_type,
        'enabled', actor.enabled
      ) ORDER BY actor.actor_client_id)
      FROM product_delegation_actors actor
      WHERE actor.product_id = configuration.product_id AND actor.environment = configuration.environment
    ), '[]'::jsonb)
  ), configuration.version
  INTO before_configuration, current_version
  FROM product_delegation_configurations configuration
  WHERE configuration.product_id = p_product_id AND configuration.environment = p_environment
  FOR UPDATE;

  IF current_version IS NULL THEN
    IF p_expected_version <> 0 THEN
      RAISE EXCEPTION 'delegation configuration changed; reload and retry' USING ERRCODE = '40001';
    END IF;
    INSERT INTO product_delegation_configurations(product_id, environment, authorizer_client_id, enabled)
    VALUES (p_product_id, p_environment, p_authorizer_client_id, p_enabled)
    RETURNING version INTO saved_version;
  ELSE
    IF p_expected_version <> current_version THEN
      RAISE EXCEPTION 'delegation configuration changed; reload and retry' USING ERRCODE = '40001';
    END IF;
    UPDATE product_delegation_configurations
    SET authorizer_client_id = p_authorizer_client_id,
        enabled = p_enabled,
        version = version + 1,
        updated_at = now()
    WHERE product_id = p_product_id AND environment = p_environment
    RETURNING version INTO saved_version;
  END IF;

  DELETE FROM product_delegation_actors
  WHERE product_id = p_product_id AND environment = p_environment;

  INSERT INTO product_delegation_actors(product_id, environment, actor_client_id, profile, actor_type, enabled)
  SELECT p_product_id, p_environment, btrim(actor.client_id), actor.profile, actor.actor_type, actor.enabled
  FROM jsonb_to_recordset(p_actors) AS actor(client_id text, profile text, actor_type text, enabled boolean);

  DELETE FROM delegation_client_profiles
  WHERE application = product_slug
    AND environment = p_environment
    AND client_type IN ('catalogue', 'billing', 'runtime');

  INSERT INTO delegation_client_profiles(
    authorizer_client_id, actor_client_id, scope, client_type, actor_type,
    application, environment, context_profile_version, enabled
  )
  SELECT
    p_authorizer_client_id,
    actor.actor_client_id,
    CASE actor.profile
      WHEN 'catalogue' THEN 'billmesh.catalogue'
      WHEN 'billing' THEN 'billmesh.billing'
      WHEN 'runtime' THEN 'billmesh.runtime'
    END,
    actor.profile,
    actor.actor_type,
    product_slug,
    p_environment,
    1,
    p_enabled AND actor.enabled
  FROM product_delegation_actors actor
  WHERE actor.product_id = p_product_id AND actor.environment = p_environment;

  SELECT jsonb_build_object(
    'product_id', configuration.product_id,
    'environment', configuration.environment,
    'authorizer_client_id', configuration.authorizer_client_id,
    'enabled', configuration.enabled,
    'version', configuration.version,
    'actors', COALESCE((
      SELECT jsonb_agg(jsonb_build_object(
        'client_id', actor.actor_client_id,
        'profile', actor.profile,
        'actor_type', actor.actor_type,
        'enabled', actor.enabled
      ) ORDER BY actor.actor_client_id)
      FROM product_delegation_actors actor
      WHERE actor.product_id = configuration.product_id AND actor.environment = configuration.environment
    ), '[]'::jsonb)
  ) INTO after_configuration
  FROM product_delegation_configurations configuration
  WHERE configuration.product_id = p_product_id AND configuration.environment = p_environment;

  INSERT INTO product_delegation_configuration_events(
    product_id, environment, action, before_configuration, after_configuration, changed_by
  ) VALUES (p_product_id, p_environment, 'configure', before_configuration, after_configuration, session_user);

  RETURN saved_version;
END;
$_$;
-- +goose StatementEnd


--
-- Name: disable_product_delegation(uuid); Type: FUNCTION; Schema: billmesh; Owner: -
--

-- +goose StatementBegin
CREATE FUNCTION {{schema}}.disable_product_delegation(p_product_id uuid) RETURNS void
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO {{schema}}, 'pg_catalog'
    AS $$
DECLARE
  product_slug text;
  configuration record;
  before_configuration jsonb;
  after_configuration jsonb;
BEGIN
  SELECT slug INTO STRICT product_slug FROM products WHERE id = p_product_id FOR UPDATE;

  FOR configuration IN
    SELECT product_id, environment, authorizer_client_id, enabled, version
    FROM product_delegation_configurations
    WHERE product_id = p_product_id AND enabled
    FOR UPDATE
  LOOP
    SELECT jsonb_build_object(
      'product_id', configuration.product_id,
      'environment', configuration.environment,
      'authorizer_client_id', configuration.authorizer_client_id,
      'enabled', configuration.enabled,
      'version', configuration.version,
      'actors', COALESCE((
        SELECT jsonb_agg(jsonb_build_object(
          'client_id', actor.actor_client_id,
          'profile', actor.profile,
          'actor_type', actor.actor_type,
          'enabled', actor.enabled
        ) ORDER BY actor.actor_client_id)
        FROM product_delegation_actors actor
        WHERE actor.product_id = configuration.product_id AND actor.environment = configuration.environment
      ), '[]'::jsonb)
    ) INTO before_configuration;

    UPDATE product_delegation_configurations
    SET enabled = false, version = version + 1, updated_at = now()
    WHERE product_id = configuration.product_id AND environment = configuration.environment
    RETURNING jsonb_build_object(
      'product_id', product_id,
      'environment', environment,
      'authorizer_client_id', authorizer_client_id,
      'enabled', enabled,
      'version', version,
      'actors', before_configuration->'actors'
    ) INTO after_configuration;

    INSERT INTO product_delegation_configuration_events(
      product_id, environment, action, before_configuration, after_configuration, changed_by
    ) VALUES (
      configuration.product_id, configuration.environment, 'disable', before_configuration, after_configuration, session_user
    );
  END LOOP;

  UPDATE delegation_client_profiles
  SET enabled = false
  WHERE application = product_slug AND client_type IN ('catalogue', 'billing', 'runtime') AND enabled;
END;
$$;
-- +goose StatementEnd


--
-- Name: maintain_delegation_client_profile_revision(); Type: FUNCTION; Schema: billmesh; Owner: -
--

-- +goose StatementBegin
CREATE FUNCTION {{schema}}.maintain_delegation_client_profile_revision() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
  IF NEW IS DISTINCT FROM OLD THEN
    NEW.revision = OLD.revision + 1;
    NEW.updated_at = now();
  END IF;
  RETURN NEW;
END;
$$;
-- +goose StatementEnd


--
-- Name: prevent_audit_log_mutation(); Type: FUNCTION; Schema: billmesh; Owner: -
--

-- +goose StatementBegin
CREATE FUNCTION {{schema}}.prevent_audit_log_mutation() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
  RAISE EXCEPTION 'audit log is append-only';
END;
$$;
-- +goose StatementEnd


--
-- Name: prevent_credit_ledger_mutation(); Type: FUNCTION; Schema: billmesh; Owner: -
--

-- +goose StatementBegin
CREATE FUNCTION {{schema}}.prevent_credit_ledger_mutation() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
  RAISE EXCEPTION 'credit ledger is append-only';
END;
$$;
-- +goose StatementEnd


--
-- Name: prevent_finalized_invoice_mutation(); Type: FUNCTION; Schema: billmesh; Owner: -
--

-- +goose StatementBegin
CREATE FUNCTION {{schema}}.prevent_finalized_invoice_mutation() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
  IF OLD.finalized_at IS NOT NULL THEN
    RAISE EXCEPTION 'finalized invoices are immutable';
  END IF;
  RETURN NEW;
END;
$$;
-- +goose StatementEnd


--
-- Name: validate_checkout_session_financial_snapshot(); Type: FUNCTION; Schema: billmesh; Owner: -
--

-- +goose StatementBegin
CREATE FUNCTION {{schema}}.validate_checkout_session_financial_snapshot() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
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


SET default_table_access_method = heap;

--
-- Name: account_links; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.account_links (
    account_id uuid NOT NULL,
    application text NOT NULL,
    organization_id text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    environment text DEFAULT 'production'::text NOT NULL
);


--
-- Name: account_ownership_transfers; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.account_ownership_transfers (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid NOT NULL,
    product_id uuid NOT NULL,
    current_customer_id uuid NOT NULL,
    proposed_customer_id uuid NOT NULL,
    status text NOT NULL,
    decision_code text NOT NULL,
    required_action text NOT NULL,
    idempotency_key text NOT NULL,
    request_hash text NOT NULL,
    base_revision bigint NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    confirmed_at timestamp with time zone,
    cancelled_at timestamp with time zone,
    created_by text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT account_ownership_transfers_base_revision_check CHECK ((base_revision > 0)),
    CONSTRAINT account_ownership_transfers_required_action_check CHECK ((required_action = ANY (ARRAY['none'::text, 'paid_transition'::text, 'reject'::text]))),
    CONSTRAINT account_ownership_transfers_status_check CHECK ((status = ANY (ARRAY['authorized'::text, 'requires_paid_transition'::text, 'ineligible'::text, 'confirmed'::text, 'cancelled'::text, 'expired'::text])))
);


--
-- Name: application_installations; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.application_installations (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid NOT NULL,
    application text NOT NULL,
    organization_id text NOT NULL,
    active boolean DEFAULT true NOT NULL,
    active_execution_id text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: audit_log; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.audit_log (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    actor_subject text NOT NULL,
    actor_type text NOT NULL,
    action text NOT NULL,
    resource_type text NOT NULL,
    resource_id text NOT NULL,
    reason text,
    request_id text,
    before_state jsonb,
    after_state jsonb,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    account_id uuid,
    CONSTRAINT audit_log_actor_type_check CHECK ((actor_type = ANY (ARRAY['user'::text, 'service'::text, 'system'::text])))
);


--
-- Name: billing_account_ownership_history; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.billing_account_ownership_history (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid NOT NULL,
    product_id uuid NOT NULL,
    previous_customer_id uuid NOT NULL,
    new_customer_id uuid NOT NULL,
    transfer_id uuid NOT NULL,
    actor_subject text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: billing_accounts; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.billing_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    name text NOT NULL,
    external_ref text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    customer_id uuid
);


--
-- Name: billing_customers; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.billing_customers (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    issuer text NOT NULL,
    external_subject text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    authorizer_client_id text DEFAULT ''::text NOT NULL
);


--
-- Name: billing_state_revisions; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.billing_state_revisions (
    account_id uuid NOT NULL,
    product_id uuid NOT NULL,
    revision bigint DEFAULT 1 NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT billing_state_revisions_revision_check CHECK ((revision > 0))
);


--
-- Name: browser_login_transactions; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.browser_login_transactions (
    id_digest bytea NOT NULL,
    payload bytea NOT NULL,
    expires_at timestamp with time zone NOT NULL
);


--
-- Name: browser_logout_transactions; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.browser_logout_transactions (
    id_digest bytea NOT NULL,
    payload bytea NOT NULL,
    expires_at timestamp with time zone NOT NULL
);


--
-- Name: browser_sessions; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.browser_sessions (
    id_digest bytea NOT NULL,
    payload bytea NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    last_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    idle_expires_at timestamp with time zone NOT NULL,
    absolute_expires_at timestamp with time zone NOT NULL,
    refresh_lock_owner text,
    refresh_lock_until timestamp with time zone,
    CONSTRAINT browser_sessions_check CHECK ((idle_expires_at <= absolute_expires_at))
);


--
-- Name: catalogue_revisions; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.catalogue_revisions (
    product_id uuid NOT NULL,
    revision bigint DEFAULT 1 NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT catalogue_revisions_revision_check CHECK ((revision > 0))
);


--
-- Name: checkout_sessions; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.checkout_sessions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    purpose text NOT NULL,
    subscription_transition_id uuid,
    credit_pack_purchase_id uuid,
    account_id uuid NOT NULL,
    product_id uuid NOT NULL,
    application text NOT NULL,
    environment text NOT NULL,
    payment_id uuid NOT NULL,
    amount_minor bigint NOT NULL,
    currency character(3) NOT NULL,
    state text NOT NULL,
    failure_code text,
    token_hash bytea NOT NULL,
    token_version smallint DEFAULT 1 NOT NULL,
    checkout_base_url text NOT NULL,
    success_url text NOT NULL,
    cancel_url text NOT NULL,
    branding_snapshot jsonb DEFAULT '{}'::jsonb NOT NULL,
    provider text NOT NULL,
    provider_environment text NOT NULL,
    provider_merchant_account text NOT NULL,
    adapter_contract_version smallint DEFAULT 1 NOT NULL,
    checkout_contract text DEFAULT 'hosted_v1'::text NOT NULL,
    operation text NOT NULL,
    idempotency_key text NOT NULL,
    request_hash text NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    processing_deadline_at timestamp with time zone NOT NULL,
    schema_version smallint DEFAULT 1 NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    launched_at timestamp with time zone,
    completed_at timestamp with time zone,
    cancelled_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT checkout_sessions_adapter_contract_version_check CHECK ((adapter_contract_version > 0)),
    CONSTRAINT checkout_sessions_amount_minor_check CHECK ((amount_minor > 0)),
    CONSTRAINT checkout_sessions_application_check CHECK ((application ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$'::text)),
    CONSTRAINT checkout_sessions_branding_snapshot_check CHECK ((jsonb_typeof(branding_snapshot) = 'object'::text)),
    CONSTRAINT checkout_sessions_cancel_url_check CHECK (((length(cancel_url) >= 1) AND (length(cancel_url) <= 2048))),
    CONSTRAINT checkout_sessions_checkout_base_url_check CHECK (((checkout_base_url = btrim(checkout_base_url)) AND ((length(checkout_base_url) >= 1) AND (length(checkout_base_url) <= 2048)))),
    CONSTRAINT checkout_sessions_checkout_contract_check CHECK ((checkout_contract = 'hosted_v1'::text)),
    CONSTRAINT checkout_sessions_currency_check CHECK ((currency ~ '^[A-Z]{3}$'::text)),
    CONSTRAINT checkout_sessions_environment_check CHECK ((environment ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$'::text)),
    CONSTRAINT checkout_sessions_expiry_check CHECK (((expires_at > created_at) AND (processing_deadline_at >= expires_at))),
    CONSTRAINT checkout_sessions_failure_code_check CHECK (((failure_code IS NULL) OR (failure_code = ANY (ARRAY['checkout_unavailable'::text, 'checkout_expired'::text, 'checkout_cancelled'::text, 'payment_failed'::text, 'payment_processing_timeout'::text, 'payment_verification_failed'::text, 'provider_unavailable'::text, 'provider_invalid_response'::text])))),
    CONSTRAINT checkout_sessions_failure_state_check CHECK ((((state = ANY (ARRAY['open'::text, 'launched'::text, 'abandoned'::text, 'processing'::text, 'completed'::text])) AND (failure_code IS NULL)) OR ((state = ANY (ARRAY['failed'::text, 'cancelled'::text, 'expired'::text])) AND (failure_code IS NOT NULL)))),
    CONSTRAINT checkout_sessions_idempotency_key_check CHECK (((length(idempotency_key) >= 1) AND (length(idempotency_key) <= 200))),
    CONSTRAINT checkout_sessions_operation_check CHECK ((operation = ANY (ARRAY['create'::text, 'retry'::text]))),
    CONSTRAINT checkout_sessions_provider_environment_check CHECK (((length(btrim(provider_environment)) >= 1) AND (length(btrim(provider_environment)) <= 64))),
    CONSTRAINT checkout_sessions_provider_merchant_account_check CHECK (((length(btrim(provider_merchant_account)) >= 1) AND (length(btrim(provider_merchant_account)) <= 255))),
    CONSTRAINT checkout_sessions_purpose_check CHECK ((purpose = ANY (ARRAY['subscription_transition'::text, 'credit_pack_purchase'::text]))),
    CONSTRAINT checkout_sessions_request_hash_check CHECK ((request_hash ~ '^[0-9a-f]{64}$'::text)),
    CONSTRAINT checkout_sessions_schema_version_check CHECK ((schema_version > 0)),
    CONSTRAINT checkout_sessions_state_check CHECK ((state = ANY (ARRAY['open'::text, 'launched'::text, 'abandoned'::text, 'processing'::text, 'completed'::text, 'failed'::text, 'cancelled'::text, 'expired'::text]))),
    CONSTRAINT checkout_sessions_subject_check CHECK ((((purpose = 'subscription_transition'::text) AND (subscription_transition_id IS NOT NULL) AND (credit_pack_purchase_id IS NULL)) OR ((purpose = 'credit_pack_purchase'::text) AND (subscription_transition_id IS NULL) AND (credit_pack_purchase_id IS NOT NULL)))),
    CONSTRAINT checkout_sessions_success_url_check CHECK (((length(success_url) >= 1) AND (length(success_url) <= 2048))),
    CONSTRAINT checkout_sessions_token_hash_check CHECK ((octet_length(token_hash) = 32)),
    CONSTRAINT checkout_sessions_token_version_check CHECK ((token_version > 0)),
    CONSTRAINT checkout_sessions_version_check CHECK ((version > 0))
);


--
-- Name: credit_grants; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.credit_grants (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    wallet_id uuid NOT NULL,
    source text NOT NULL,
    operation_ref text NOT NULL,
    amount bigint NOT NULL,
    remaining bigint NOT NULL,
    expires_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT credit_grants_amount_check CHECK ((amount > 0)),
    CONSTRAINT credit_grants_check CHECK (((remaining >= 0) AND (remaining <= amount)))
);


--
-- Name: credit_ledger; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.credit_ledger (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    wallet_id uuid NOT NULL,
    grant_id uuid,
    reservation_id uuid,
    operation_ref text NOT NULL,
    kind text NOT NULL,
    available_delta bigint NOT NULL,
    reserved_delta bigint NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT credit_ledger_kind_check CHECK ((kind = ANY (ARRAY['grant'::text, 'reserve'::text, 'settle'::text, 'release'::text, 'expire'::text, 'refund'::text])))
);


--
-- Name: credit_notes; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.credit_notes (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    invoice_id uuid NOT NULL,
    refund_id uuid NOT NULL,
    credit_note_number text NOT NULL,
    currency character(3) NOT NULL,
    amount_minor bigint NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT credit_notes_amount_minor_check CHECK ((amount_minor > 0))
);


--
-- Name: credit_pack_purchases; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.credit_pack_purchases (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid NOT NULL,
    product_id uuid NOT NULL,
    credit_pack_id uuid NOT NULL,
    application text NOT NULL,
    environment text NOT NULL,
    credits bigint NOT NULL,
    amount_minor bigint NOT NULL,
    currency character(3) NOT NULL,
    status text NOT NULL,
    failure_code text,
    idempotency_key text NOT NULL,
    request_hash text NOT NULL,
    checkout_expires_at timestamp with time zone NOT NULL,
    revision bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT credit_pack_purchases_amount_minor_check CHECK ((amount_minor > 0)),
    CONSTRAINT credit_pack_purchases_application_check CHECK ((application ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$'::text)),
    CONSTRAINT credit_pack_purchases_credits_check CHECK ((credits > 0)),
    CONSTRAINT credit_pack_purchases_currency_check CHECK ((currency ~ '^[A-Z]{3}$'::text)),
    CONSTRAINT credit_pack_purchases_environment_check CHECK ((environment ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$'::text)),
    CONSTRAINT credit_pack_purchases_expiry_check CHECK ((checkout_expires_at > created_at)),
    CONSTRAINT credit_pack_purchases_failure_code_check CHECK (((failure_code IS NULL) OR (failure_code = ANY (ARRAY['checkout_unavailable'::text, 'checkout_expired'::text, 'checkout_cancelled'::text, 'payment_failed'::text, 'payment_processing_timeout'::text, 'payment_verification_failed'::text, 'provider_unavailable'::text, 'provider_invalid_response'::text])))),
    CONSTRAINT credit_pack_purchases_failure_state_check CHECK ((((status = ANY (ARRAY['requires_payment'::text, 'processing'::text, 'completed'::text])) AND (failure_code IS NULL)) OR ((status = ANY (ARRAY['failed'::text, 'cancelled'::text, 'expired'::text])) AND (failure_code IS NOT NULL)))),
    CONSTRAINT credit_pack_purchases_idempotency_key_check CHECK (((length(idempotency_key) >= 1) AND (length(idempotency_key) <= 200))),
    CONSTRAINT credit_pack_purchases_request_hash_check CHECK ((request_hash ~ '^[0-9a-f]{64}$'::text)),
    CONSTRAINT credit_pack_purchases_revision_check CHECK ((revision > 0)),
    CONSTRAINT credit_pack_purchases_status_check CHECK ((status = ANY (ARRAY['requires_payment'::text, 'processing'::text, 'completed'::text, 'failed'::text, 'cancelled'::text, 'expired'::text])))
);


--
-- Name: credit_packs; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.credit_packs (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    product_id uuid NOT NULL,
    slug text NOT NULL,
    name text NOT NULL,
    credits bigint NOT NULL,
    price_minor bigint NOT NULL,
    currency character(3) NOT NULL,
    validity_days integer,
    active boolean DEFAULT true NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT credit_packs_credits_check CHECK ((credits > 0)),
    CONSTRAINT credit_packs_price_minor_check CHECK ((price_minor >= 0)),
    CONSTRAINT credit_packs_validity_days_check CHECK (((validity_days IS NULL) OR (validity_days > 0))),
    CONSTRAINT credit_packs_version_check CHECK ((version > 0))
);


--
-- Name: delegation_client_profile_events; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.delegation_client_profile_events (
    id bigint NOT NULL,
    authorizer_client_id text NOT NULL,
    actor_client_id text NOT NULL,
    action text NOT NULL,
    before_profile jsonb,
    after_profile jsonb,
    changed_by text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT delegation_client_profile_events_action_check CHECK ((action = ANY (ARRAY['insert'::text, 'update'::text, 'delete'::text])))
);


--
-- Name: delegation_client_profile_events_id_seq; Type: SEQUENCE; Schema: billmesh; Owner: -
--

ALTER TABLE {{schema}}.delegation_client_profile_events ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME {{schema}}.delegation_client_profile_events_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: delegation_client_profiles; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.delegation_client_profiles (
    authorizer_client_id text NOT NULL,
    actor_client_id text NOT NULL,
    scope text NOT NULL,
    client_type text NOT NULL,
    actor_type text NOT NULL,
    application text NOT NULL,
    environment text NOT NULL,
    context_profile_version integer DEFAULT 1 NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    revision bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT delegation_client_profiles_actor_client_id_check CHECK (((actor_client_id = btrim(actor_client_id)) AND (actor_client_id <> ''::text) AND (length(actor_client_id) <= 255))),
    CONSTRAINT delegation_client_profiles_application_check CHECK (((application = btrim(application)) AND (application <> ''::text) AND (length(application) <= 255))),
    CONSTRAINT delegation_client_profiles_authorizer_client_id_check CHECK (((authorizer_client_id = btrim(authorizer_client_id)) AND (authorizer_client_id <> ''::text) AND (length(authorizer_client_id) <= 255))),
    CONSTRAINT delegation_client_profiles_check CHECK ((((client_type = 'catalogue'::text) AND (scope = 'billmesh.catalogue'::text) AND (actor_type = 'service'::text)) OR ((client_type = 'billing'::text) AND (scope = 'billmesh.billing'::text) AND (actor_type = ANY (ARRAY['user'::text, 'service'::text]))) OR ((client_type = 'runtime'::text) AND (scope = 'billmesh.runtime'::text) AND (actor_type = 'service'::text)) OR ((client_type = 'admin'::text) AND (scope = 'billmesh.admin'::text) AND (actor_type = ANY (ARRAY['user'::text, 'service'::text]))))),
    CONSTRAINT delegation_client_profiles_check1 CHECK ((((application = '*'::text) AND (environment = '*'::text) AND (client_type = 'admin'::text)) OR ((application <> '*'::text) AND (environment <> '*'::text)))),
    CONSTRAINT delegation_client_profiles_context_profile_version_check CHECK ((context_profile_version = 1)),
    CONSTRAINT delegation_client_profiles_environment_check CHECK (((environment = btrim(environment)) AND (environment <> ''::text) AND (length(environment) <= 255))),
    CONSTRAINT delegation_client_profiles_revision_check CHECK ((revision > 0))
);


--
-- Name: invoice_lines; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.invoice_lines (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    invoice_id uuid NOT NULL,
    description text NOT NULL,
    quantity bigint NOT NULL,
    unit_price_minor bigint NOT NULL,
    amount_minor bigint NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT invoice_lines_amount_minor_check CHECK ((amount_minor >= 0)),
    CONSTRAINT invoice_lines_check CHECK ((amount_minor = (quantity * unit_price_minor))),
    CONSTRAINT invoice_lines_quantity_check CHECK ((quantity > 0)),
    CONSTRAINT invoice_lines_unit_price_minor_check CHECK ((unit_price_minor >= 0))
);


--
-- Name: invoices; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.invoices (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid NOT NULL,
    subscription_id uuid,
    payment_id uuid,
    billing_operation_ref text NOT NULL,
    invoice_number text NOT NULL,
    status text NOT NULL,
    currency character(3) NOT NULL,
    subtotal_minor bigint NOT NULL,
    tax_minor bigint DEFAULT 0 NOT NULL,
    total_minor bigint NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    finalized_at timestamp with time zone,
    paid_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT invoices_check CHECK ((total_minor = (subtotal_minor + tax_minor))),
    CONSTRAINT invoices_check1 CHECK (((status = 'draft'::text) OR (finalized_at IS NOT NULL))),
    CONSTRAINT invoices_status_check CHECK ((status = ANY (ARRAY['draft'::text, 'open'::text, 'paid'::text, 'void'::text, 'refunded'::text]))),
    CONSTRAINT invoices_subtotal_minor_check CHECK ((subtotal_minor >= 0)),
    CONSTRAINT invoices_tax_minor_check CHECK ((tax_minor >= 0)),
    CONSTRAINT invoices_total_minor_check CHECK ((total_minor >= 0))
);


--
-- Name: outbox_events; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.outbox_events (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    aggregate_type text NOT NULL,
    aggregate_id uuid NOT NULL,
    event_type text NOT NULL,
    sequence bigint NOT NULL,
    payload jsonb NOT NULL,
    published_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    account_id uuid,
    product_id uuid,
    billing_revision bigint,
    schema_version text DEFAULT '1'::text NOT NULL
);


--
-- Name: outbox_events_sequence_seq; Type: SEQUENCE; Schema: billmesh; Owner: -
--

ALTER TABLE {{schema}}.outbox_events ALTER COLUMN sequence ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME {{schema}}.outbox_events_sequence_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: payments; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.payments (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid NOT NULL,
    provider text NOT NULL,
    provider_payment_id text,
    status {{schema}}.payment_status NOT NULL,
    amount_minor bigint NOT NULL,
    currency character(3) NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    credit_pack_id uuid,
    credits bigint,
    operation_ref text,
    failure_reason text,
    purpose text DEFAULT 'credit_pack_purchase'::text NOT NULL,
    transition_id uuid,
    checkout_expires_at timestamp with time zone,
    last_reconciled_at timestamp with time zone,
    provider_idempotency_reference text,
    provider_environment text,
    reconciliation_attempts integer DEFAULT 0 NOT NULL,
    reconciliation_outcome text,
    reconciliation_next_attempt_at timestamp with time zone,
    reconciliation_error_code text,
    reconciliation_provider_payment_id text,
    finance_reconciled_at timestamp with time zone,
    finance_reconciliation_outcome text,
    request_id text,
    checkout_contract text DEFAULT 'hosted_v1'::text NOT NULL,
    provider_merchant_account text NOT NULL,
    provider_object_id text,
    CONSTRAINT payments_amount_minor_check CHECK ((amount_minor >= 0)),
    CONSTRAINT payments_checkout_contract_check CHECK ((checkout_contract = 'hosted_v1'::text)),
    CONSTRAINT payments_credits_check CHECK (((credits IS NULL) OR (credits > 0))),
    CONSTRAINT payments_hosted_provider_pin_required CHECK (((provider_environment IS NOT NULL) AND ((length(btrim(provider_environment)) >= 1) AND (length(btrim(provider_environment)) <= 64)) AND ((length(btrim(provider_merchant_account)) >= 1) AND (length(btrim(provider_merchant_account)) <= 255)))),
    CONSTRAINT payments_provider_idempotency_reference_format CHECK (((provider_idempotency_reference IS NULL) OR (((length(provider_idempotency_reference) >= 1) AND (length(provider_idempotency_reference) <= 255)) AND (provider_idempotency_reference ~ '^[ -~]+$'::text)))),
    CONSTRAINT payments_provider_merchant_account_present CHECK (((length(btrim(provider_merchant_account)) >= 1) AND (length(btrim(provider_merchant_account)) <= 255))),
    CONSTRAINT payments_provider_name_format CHECK ((provider ~ '^[a-z][a-z0-9_-]{0,63}$'::text)),
    CONSTRAINT payments_purpose_check CHECK ((purpose = ANY (ARRAY['subscription_transition'::text, 'credit_pack_purchase'::text]))),
    CONSTRAINT payments_reconciliation_attempts_check CHECK ((reconciliation_attempts >= 0)),
    CONSTRAINT payments_request_id_format CHECK (((request_id IS NULL) OR (request_id ~ '^[A-Za-z0-9._:-]{1,128}$'::text)))
);


--
-- Name: plans; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.plans (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    product_id uuid NOT NULL,
    slug text NOT NULL,
    name text NOT NULL,
    price_minor bigint NOT NULL,
    currency character(3) NOT NULL,
    included_credits bigint NOT NULL,
    entitlements jsonb DEFAULT '{}'::jsonb NOT NULL,
    active boolean DEFAULT true NOT NULL,
    billing_interval text DEFAULT 'monthly'::text NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    billing_model text DEFAULT 'paid'::text NOT NULL,
    selectable boolean DEFAULT true NOT NULL,
    default_for_product boolean DEFAULT false NOT NULL,
    checkout_enabled boolean DEFAULT true NOT NULL,
    effective_from timestamp with time zone DEFAULT now() NOT NULL,
    effective_to timestamp with time zone,
    plan_family_id text NOT NULL,
    CONSTRAINT plans_billing_interval_check CHECK ((billing_interval = ANY (ARRAY['monthly'::text, 'annual'::text]))),
    CONSTRAINT plans_billing_model_check CHECK ((billing_model = ANY (ARRAY['free'::text, 'paid'::text]))),
    CONSTRAINT plans_included_credits_check CHECK ((included_credits >= 0)),
    CONSTRAINT plans_plan_family_id_format_check CHECK ((((char_length(plan_family_id) >= 2) AND (char_length(plan_family_id) <= 63)) AND (plan_family_id ~ '^[a-z][a-z0-9]*(-[a-z0-9]+)*$'::text))),
    CONSTRAINT plans_price_minor_check CHECK ((price_minor >= 0)),
    CONSTRAINT plans_version_check CHECK ((version > 0))
);


--
-- Name: product_checkout_configurations; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.product_checkout_configurations (
    product_id uuid NOT NULL,
    environment text NOT NULL,
    base_url text NOT NULL,
    return_urls jsonb NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT product_checkout_configurations_base_url_check CHECK (((base_url = btrim(base_url)) AND ((length(base_url) >= 1) AND (length(base_url) <= 2048)))),
    CONSTRAINT product_checkout_configurations_environment_check CHECK (((environment = btrim(environment)) AND (environment ~ '^[a-z][a-z0-9-]{0,62}$'::text))),
    CONSTRAINT product_checkout_configurations_return_urls_check CHECK (((jsonb_typeof(return_urls) = 'array'::text) AND (jsonb_array_length(return_urls) > 0))),
    CONSTRAINT product_checkout_configurations_version_check CHECK ((version > 0))
);


--
-- Name: product_delegation_actors; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.product_delegation_actors (
    product_id uuid NOT NULL,
    environment text NOT NULL,
    actor_client_id text NOT NULL,
    profile text NOT NULL,
    actor_type text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT product_delegation_actors_actor_client_id_check CHECK (((actor_client_id = btrim(actor_client_id)) AND (actor_client_id <> ''::text) AND (length(actor_client_id) <= 255))),
    CONSTRAINT product_delegation_actors_check CHECK ((((profile = 'catalogue'::text) AND (actor_type = 'service'::text)) OR ((profile = 'billing'::text) AND (actor_type = ANY (ARRAY['user'::text, 'service'::text]))) OR ((profile = 'runtime'::text) AND (actor_type = 'service'::text))))
);


--
-- Name: product_delegation_configuration_events; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.product_delegation_configuration_events (
    id bigint NOT NULL,
    product_id uuid NOT NULL,
    environment text NOT NULL,
    action text NOT NULL,
    before_configuration jsonb,
    after_configuration jsonb NOT NULL,
    changed_by text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT product_delegation_configuration_events_action_check CHECK ((action = ANY (ARRAY['configure'::text, 'disable'::text])))
);


--
-- Name: product_delegation_configuration_events_id_seq; Type: SEQUENCE; Schema: billmesh; Owner: -
--

ALTER TABLE {{schema}}.product_delegation_configuration_events ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME {{schema}}.product_delegation_configuration_events_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: product_delegation_configurations; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.product_delegation_configurations (
    product_id uuid NOT NULL,
    environment text NOT NULL,
    authorizer_client_id text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT product_delegation_configurations_authorizer_client_id_check CHECK (((authorizer_client_id = btrim(authorizer_client_id)) AND (authorizer_client_id <> ''::text) AND (length(authorizer_client_id) <= 255))),
    CONSTRAINT product_delegation_configurations_environment_check CHECK (((environment = btrim(environment)) AND (environment ~ '^[a-z][a-z0-9-]{0,62}$'::text))),
    CONSTRAINT product_delegation_configurations_version_check CHECK ((version > 0))
);


--
-- Name: products; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.products (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    slug text NOT NULL,
    name text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    active boolean DEFAULT true NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    entitlement_schema jsonb DEFAULT '{"fields": []}'::jsonb NOT NULL,
    entitlement_schema_version bigint DEFAULT 1 NOT NULL,
    billing_policy jsonb DEFAULT '{"checkout": {"confirmation": "webhook", "presentation": "modal", "recurring_mandate": false, "allowed_redirect_origins": []}, "customer": {"scope": "identity", "free_allowance": 1, "ownership_change": "retain", "ownership_transfer": "unsupported", "ineligible_owner_action": "require_paid_checkout"}, "catalogue": {"access": "application_token", "trial_days": 0, "trial_enabled": false, "trial_conversion": "expire", "presentation_fields": ["description", "price", "entitlements", "availability"], "required_before_account": false}, "lifecycle": {"dunning": "grace_period", "renewal": "manual", "downgrade": "period_end", "expiration": "cancel", "over_limit": "block_new", "free_to_paid": "immediate_after_capture", "paid_to_paid": "checkout", "reactivation": "new_transition", "grace_period_days": 3, "refund_entitlements": "revoke", "cancellation_default": "period_end", "allow_immediate_cancel": true, "chargeback_entitlements": "revoke", "immediate_cancel_refund": "none", "allow_cancellation_withdraw": false}, "onboarding": {"initial_plan": "explicit_transition", "ineligible_action": "require_paid_checkout", "deletion_retention": "retain", "allow_without_subscription": true}, "projection": {"fresh_seconds": 300, "refresh_seconds": 60, "degraded_seconds": 0, "fail_closed_operations": ["subscription_change", "credit_purchase", "limit_increase"], "reconciliation_seconds": 300}, "schema_version": 1}'::jsonb NOT NULL,
    billing_policy_version bigint DEFAULT 1 NOT NULL,
    checkout_branding jsonb DEFAULT '{}'::jsonb NOT NULL,
    CONSTRAINT products_billing_policy_object CHECK ((jsonb_typeof(billing_policy) = 'object'::text)),
    CONSTRAINT products_billing_policy_version_check CHECK ((billing_policy_version > 0)),
    CONSTRAINT products_entitlement_schema_object CHECK ((jsonb_typeof(entitlement_schema) = 'object'::text)),
    CONSTRAINT products_entitlement_schema_version_check CHECK ((entitlement_schema_version > 0)),
    CONSTRAINT products_checkout_branding_object CHECK ((jsonb_typeof(checkout_branding) = 'object'::text)),
    CONSTRAINT products_version_check CHECK ((version > 0))
);


--
-- Name: provider_events; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.provider_events (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    provider text NOT NULL,
    provider_event_id text NOT NULL,
    event_type text NOT NULL,
    payload jsonb NOT NULL,
    processed_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    raw_payload bytea,
    payload_sha256 text,
    provider_account_id text,
    billmesh_payment_id uuid,
    request_id text,
    provider_object_id text,
    provider_payment_id text,
    provider_refund_id text,
    provider_environment text NOT NULL,
    provider_merchant_account text NOT NULL,
    received_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT provider_events_environment_present CHECK (((length(btrim(provider_environment)) >= 1) AND (length(btrim(provider_environment)) <= 64))),
    CONSTRAINT provider_events_merchant_present CHECK (((length(btrim(provider_merchant_account)) >= 1) AND (length(btrim(provider_merchant_account)) <= 255))),
    CONSTRAINT provider_events_payload_sha256_format CHECK (((payload_sha256 IS NULL) OR (payload_sha256 ~ '^[0-9a-f]{64}$'::text))),
    CONSTRAINT provider_events_request_id_format CHECK (((request_id IS NULL) OR (request_id ~ '^[A-Za-z0-9._:-]{1,128}$'::text)))
);


--
-- Name: provider_reconciliation_checkpoints; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.provider_reconciliation_checkpoints (
    provider text NOT NULL,
    provider_environment text NOT NULL,
    last_inventory_at timestamp with time zone,
    last_inventory_outcome text,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    provider_merchant_account text NOT NULL,
    CONSTRAINT provider_reconciliation_checkpoints_provider_environment_presen CHECK (((length(btrim(provider_environment)) >= 1) AND (length(btrim(provider_environment)) <= 64))),
    CONSTRAINT provider_reconciliation_checkpoints_provider_format CHECK ((provider ~ '^[a-z][a-z0-9_-]{0,63}$'::text)),
    CONSTRAINT provider_reconciliation_checkpoints_provider_merchant_present CHECK (((length(btrim(provider_merchant_account)) >= 1) AND (length(btrim(provider_merchant_account)) <= 255)))
);


--
-- Name: reconciliation_attempts; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.reconciliation_attempts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    payment_id uuid NOT NULL,
    outcome text NOT NULL,
    error_code text,
    provider_object_id text,
    provider_payment_id text,
    attempted_at timestamp with time zone DEFAULT now() NOT NULL,
    completed_at timestamp with time zone,
    CONSTRAINT reconciliation_attempts_outcome_check CHECK ((outcome = ANY (ARRAY['in_progress'::text, 'no_capture'::text, 'recovered'::text, 'already_fulfilled'::text, 'retry_scheduled'::text, 'attention_required'::text, 'finance_matched'::text, 'finance_mismatch'::text])))
);


--
-- Name: reconciliation_issues; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.reconciliation_issues (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    provider text NOT NULL,
    provider_environment text NOT NULL,
    account_id uuid,
    payment_id uuid,
    issue_type text NOT NULL,
    status text DEFAULT 'open'::text NOT NULL,
    provider_object_id text,
    provider_payment_id text,
    provider_refund_id text,
    summary text NOT NULL,
    details jsonb DEFAULT '{}'::jsonb NOT NULL,
    first_detected_at timestamp with time zone DEFAULT now() NOT NULL,
    last_detected_at timestamp with time zone DEFAULT now() NOT NULL,
    acknowledged_at timestamp with time zone,
    resolved_at timestamp with time zone,
    resolution_note text,
    version integer DEFAULT 1 NOT NULL,
    provider_merchant_account text NOT NULL,
    CONSTRAINT reconciliation_issues_issue_type_check CHECK ((issue_type = ANY (ARRAY['provider_authentication'::text, 'provider_object_missing'::text, 'provider_response_invalid'::text, 'orphan_object'::text, 'captured_payment_missing'::text, 'capture_mismatch'::text, 'invoice_mismatch'::text, 'ledger_mismatch'::text, 'refund_mismatch'::text, 'late_capture'::text, 'payment_unresolved'::text, 'provider_terminal_state'::text]))),
    CONSTRAINT reconciliation_issues_provider_environment_present CHECK (((length(btrim(provider_environment)) >= 1) AND (length(btrim(provider_environment)) <= 64))),
    CONSTRAINT reconciliation_issues_provider_format CHECK ((provider ~ '^[a-z][a-z0-9_-]{0,63}$'::text)),
    CONSTRAINT reconciliation_issues_provider_merchant_present CHECK (((length(btrim(provider_merchant_account)) >= 1) AND (length(btrim(provider_merchant_account)) <= 255))),
    CONSTRAINT reconciliation_issues_status_check CHECK ((status = ANY (ARRAY['open'::text, 'acknowledged'::text, 'resolved'::text]))),
    CONSTRAINT reconciliation_issues_summary_check CHECK (((length(summary) >= 1) AND (length(summary) <= 500))),
    CONSTRAINT reconciliation_issues_version_check CHECK ((version > 0))
);


--
-- Name: refunds; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.refunds (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    payment_id uuid NOT NULL,
    provider_refund_id text NOT NULL,
    amount_minor bigint NOT NULL,
    credits_reversed bigint NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT refunds_amount_minor_check CHECK ((amount_minor > 0)),
    CONSTRAINT refunds_credits_reversed_check CHECK ((credits_reversed >= 0))
);


--
-- Name: reservation_allocations; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.reservation_allocations (
    reservation_id uuid NOT NULL,
    grant_id uuid NOT NULL,
    amount bigint NOT NULL,
    CONSTRAINT reservation_allocations_amount_check CHECK ((amount > 0))
);


--
-- Name: reservations; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.reservations (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    wallet_id uuid NOT NULL,
    execution_id text NOT NULL,
    operation_seq integer NOT NULL,
    requested bigint NOT NULL,
    settled bigint,
    status {{schema}}.reservation_status DEFAULT 'reserved'::{{schema}}.reservation_status NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT reservations_operation_seq_check CHECK ((operation_seq >= 0)),
    CONSTRAINT reservations_requested_check CHECK ((requested > 0)),
    CONSTRAINT reservations_settled_check CHECK ((settled >= 0))
);


--
-- Name: subscription_history; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.subscription_history (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    subscription_id uuid NOT NULL,
    status {{schema}}.subscription_status NOT NULL,
    plan_id uuid NOT NULL,
    effective_at timestamp with time zone DEFAULT now() NOT NULL,
    operation_ref text NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL
);


--
-- Name: subscription_transitions; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.subscription_transitions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid NOT NULL,
    product_id uuid NOT NULL,
    subscription_id uuid,
    target_plan_id uuid NOT NULL,
    target_plan_version bigint NOT NULL,
    target_plan_name text NOT NULL,
    target_plan_description text DEFAULT ''::text NOT NULL,
    billing_model text NOT NULL,
    price_minor bigint NOT NULL,
    currency character(3) NOT NULL,
    billing_interval text NOT NULL,
    included_credits bigint NOT NULL,
    entitlements jsonb DEFAULT '{}'::jsonb NOT NULL,
    operation text NOT NULL,
    effective text DEFAULT 'immediate'::text NOT NULL,
    status text NOT NULL,
    idempotency_key text NOT NULL,
    request_hash text NOT NULL,
    checkout_expires_at timestamp with time zone,
    effective_at timestamp with time zone,
    failure_code text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    billing_policy jsonb DEFAULT '{}'::jsonb NOT NULL,
    billing_policy_version bigint DEFAULT 1 NOT NULL,
    success_url text,
    cancel_url text,
    entitlement_schema_version bigint DEFAULT 1 NOT NULL,
    entitlement_schema jsonb DEFAULT '{"fields": []}'::jsonb NOT NULL,
    target_plan_family_id text NOT NULL,
    CONSTRAINT subscription_transitions_billing_interval_check CHECK ((billing_interval = ANY (ARRAY['monthly'::text, 'annual'::text]))),
    CONSTRAINT subscription_transitions_billing_model_check CHECK ((billing_model = ANY (ARRAY['free'::text, 'paid'::text]))),
    CONSTRAINT subscription_transitions_billing_policy_version_check CHECK ((billing_policy_version > 0)),
    CONSTRAINT subscription_transitions_effective_check CHECK ((effective = ANY (ARRAY['immediate'::text, 'period_end'::text]))),
    CONSTRAINT subscription_transitions_entitlement_schema_check CHECK ((jsonb_typeof(entitlement_schema) = 'object'::text)),
    CONSTRAINT subscription_transitions_entitlement_schema_version_check CHECK ((entitlement_schema_version > 0)),
    CONSTRAINT subscription_transitions_included_credits_check CHECK ((included_credits >= 0)),
    CONSTRAINT subscription_transitions_operation_check CHECK ((operation = ANY (ARRAY['activate'::text, 'upgrade'::text, 'downgrade'::text, 'change'::text, 'reactivate'::text, 'renew'::text]))),
    CONSTRAINT subscription_transitions_price_minor_check CHECK ((price_minor >= 0)),
    CONSTRAINT subscription_transitions_status_check CHECK ((status = ANY (ARRAY['requires_payment'::text, 'processing'::text, 'completed'::text, 'failed'::text, 'expired'::text, 'cancelled'::text]))),
    CONSTRAINT subscription_transitions_target_plan_version_check CHECK ((target_plan_version > 0)),
    CONSTRAINT transitions_billing_policy_object CHECK ((jsonb_typeof(billing_policy) = 'object'::text))
);


--
-- Name: subscriptions; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.subscriptions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid NOT NULL,
    plan_id uuid NOT NULL,
    status {{schema}}.subscription_status NOT NULL,
    current_period_start timestamp with time zone,
    current_period_end timestamp with time zone,
    cancel_at_period_end boolean DEFAULT false NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    price_minor bigint DEFAULT 0 NOT NULL,
    currency character(3) DEFAULT 'INR'::bpchar NOT NULL,
    billing_interval text DEFAULT 'monthly'::text NOT NULL,
    grace_period_end timestamp with time zone,
    cancelled_at timestamp with time zone,
    product_id uuid NOT NULL,
    included_credits bigint DEFAULT 0 NOT NULL,
    entitlements jsonb DEFAULT '{}'::jsonb NOT NULL,
    plan_version bigint DEFAULT 1 NOT NULL,
    plan_name text DEFAULT ''::text NOT NULL,
    plan_description text DEFAULT ''::text NOT NULL,
    billing_model text DEFAULT 'paid'::text NOT NULL,
    billing_policy jsonb DEFAULT '{}'::jsonb NOT NULL,
    billing_policy_version bigint DEFAULT 1 NOT NULL,
    entitlement_schema_version bigint DEFAULT 1 NOT NULL,
    entitlement_schema jsonb DEFAULT '{"fields": []}'::jsonb NOT NULL,
    plan_family_id text NOT NULL,
    CONSTRAINT subscriptions_billing_interval_check CHECK ((billing_interval = ANY (ARRAY['monthly'::text, 'annual'::text]))),
    CONSTRAINT subscriptions_billing_model_check CHECK ((billing_model = ANY (ARRAY['free'::text, 'paid'::text]))),
    CONSTRAINT subscriptions_billing_policy_object CHECK ((jsonb_typeof(billing_policy) = 'object'::text)),
    CONSTRAINT subscriptions_billing_policy_version_check CHECK ((billing_policy_version > 0)),
    CONSTRAINT subscriptions_entitlement_schema_check CHECK ((jsonb_typeof(entitlement_schema) = 'object'::text)),
    CONSTRAINT subscriptions_entitlement_schema_version_check CHECK ((entitlement_schema_version > 0)),
    CONSTRAINT subscriptions_included_credits_check CHECK ((included_credits >= 0)),
    CONSTRAINT subscriptions_price_minor_check CHECK ((price_minor >= 0))
);


--
-- Name: threshold_notifications; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.threshold_notifications (
    wallet_id uuid NOT NULL,
    period_key text NOT NULL,
    threshold integer NOT NULL,
    event_id uuid NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT threshold_notifications_threshold_check CHECK (((threshold > 0) AND (threshold <= 100)))
);


--
-- Name: usage_events; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.usage_events (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    wallet_id uuid NOT NULL,
    reservation_id uuid,
    external_id text NOT NULL,
    units bigint NOT NULL,
    occurred_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    meter text DEFAULT 'workflow.execution'::text NOT NULL,
    quantity bigint DEFAULT 0 NOT NULL,
    application text DEFAULT ''::text NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    CONSTRAINT usage_events_quantity_check CHECK ((quantity >= 0)),
    CONSTRAINT usage_events_units_check CHECK ((units >= 0))
);


--
-- Name: wallets; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.wallets (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid NOT NULL,
    product_id uuid NOT NULL,
    available bigint DEFAULT 0 NOT NULL,
    reserved bigint DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT wallets_available_check CHECK ((available >= 0)),
    CONSTRAINT wallets_reserved_check CHECK ((reserved >= 0))
);


--
-- Name: webhook_deliveries; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.webhook_deliveries (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    event_id uuid NOT NULL,
    target_url text NOT NULL,
    status text DEFAULT 'pending'::text NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    next_attempt_at timestamp with time zone DEFAULT now() NOT NULL,
    last_error text,
    delivered_at timestamp with time zone,
    endpoint_id uuid,
    CONSTRAINT webhook_deliveries_status_check CHECK ((status = ANY (ARRAY['pending'::text, 'delivered'::text, 'failed'::text])))
);


--
-- Name: webhook_endpoints; Type: TABLE; Schema: billmesh; Owner: -
--

CREATE TABLE {{schema}}.webhook_endpoints (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid NOT NULL,
    application text NOT NULL,
    target_url text NOT NULL,
    secret text NOT NULL,
    active boolean DEFAULT true NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    api_version text DEFAULT '1'::text NOT NULL,
    event_types text[] DEFAULT '{}'::text[] NOT NULL,
    previous_secret text,
    previous_secret_expires_at timestamp with time zone,
    CONSTRAINT webhook_endpoints_public_api_version CHECK ((api_version = '2'::text))
);


--
-- Name: account_links account_links_account_id_application_organization_id_enviro_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.account_links
    ADD CONSTRAINT account_links_account_id_application_organization_id_enviro_key UNIQUE (account_id, application, organization_id, environment);


--
-- Name: account_links account_links_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.account_links
    ADD CONSTRAINT account_links_pkey PRIMARY KEY (application, organization_id, environment);


--
-- Name: account_ownership_transfers account_ownership_transfers_account_id_product_id_idempoten_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.account_ownership_transfers
    ADD CONSTRAINT account_ownership_transfers_account_id_product_id_idempoten_key UNIQUE (account_id, product_id, idempotency_key);


--
-- Name: account_ownership_transfers account_ownership_transfers_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.account_ownership_transfers
    ADD CONSTRAINT account_ownership_transfers_pkey PRIMARY KEY (id);


--
-- Name: application_installations application_installations_account_id_application_organizati_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.application_installations
    ADD CONSTRAINT application_installations_account_id_application_organizati_key UNIQUE (account_id, application, organization_id);


--
-- Name: application_installations application_installations_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.application_installations
    ADD CONSTRAINT application_installations_pkey PRIMARY KEY (id);


--
-- Name: audit_log audit_log_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.audit_log
    ADD CONSTRAINT audit_log_pkey PRIMARY KEY (id);


--
-- Name: billing_account_ownership_history billing_account_ownership_history_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.billing_account_ownership_history
    ADD CONSTRAINT billing_account_ownership_history_pkey PRIMARY KEY (id);


--
-- Name: billing_account_ownership_history billing_account_ownership_history_transfer_id_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.billing_account_ownership_history
    ADD CONSTRAINT billing_account_ownership_history_transfer_id_key UNIQUE (transfer_id);


--
-- Name: billing_accounts billing_accounts_external_ref_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.billing_accounts
    ADD CONSTRAINT billing_accounts_external_ref_key UNIQUE (external_ref);


--
-- Name: billing_accounts billing_accounts_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.billing_accounts
    ADD CONSTRAINT billing_accounts_pkey PRIMARY KEY (id);


--
-- Name: billing_customers billing_customers_authority_subject_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.billing_customers
    ADD CONSTRAINT billing_customers_authority_subject_key UNIQUE (issuer, authorizer_client_id, external_subject);


--
-- Name: billing_customers billing_customers_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.billing_customers
    ADD CONSTRAINT billing_customers_pkey PRIMARY KEY (id);


--
-- Name: billing_state_revisions billing_state_revisions_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.billing_state_revisions
    ADD CONSTRAINT billing_state_revisions_pkey PRIMARY KEY (account_id, product_id);


--
-- Name: browser_login_transactions browser_login_transactions_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.browser_login_transactions
    ADD CONSTRAINT browser_login_transactions_pkey PRIMARY KEY (id_digest);


--
-- Name: browser_logout_transactions browser_logout_transactions_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.browser_logout_transactions
    ADD CONSTRAINT browser_logout_transactions_pkey PRIMARY KEY (id_digest);


--
-- Name: browser_sessions browser_sessions_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.browser_sessions
    ADD CONSTRAINT browser_sessions_pkey PRIMARY KEY (id_digest);


--
-- Name: catalogue_revisions catalogue_revisions_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.catalogue_revisions
    ADD CONSTRAINT catalogue_revisions_pkey PRIMARY KEY (product_id);


--
-- Name: checkout_sessions checkout_sessions_payment_id_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.checkout_sessions
    ADD CONSTRAINT checkout_sessions_payment_id_key UNIQUE (payment_id);


--
-- Name: checkout_sessions checkout_sessions_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.checkout_sessions
    ADD CONSTRAINT checkout_sessions_pkey PRIMARY KEY (id);


--
-- Name: credit_grants credit_grants_operation_ref_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_grants
    ADD CONSTRAINT credit_grants_operation_ref_key UNIQUE (operation_ref);


--
-- Name: credit_grants credit_grants_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_grants
    ADD CONSTRAINT credit_grants_pkey PRIMARY KEY (id);


--
-- Name: credit_ledger credit_ledger_operation_ref_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_ledger
    ADD CONSTRAINT credit_ledger_operation_ref_key UNIQUE (operation_ref);


--
-- Name: credit_ledger credit_ledger_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_ledger
    ADD CONSTRAINT credit_ledger_pkey PRIMARY KEY (id);


--
-- Name: credit_notes credit_notes_credit_note_number_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_notes
    ADD CONSTRAINT credit_notes_credit_note_number_key UNIQUE (credit_note_number);


--
-- Name: credit_notes credit_notes_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_notes
    ADD CONSTRAINT credit_notes_pkey PRIMARY KEY (id);


--
-- Name: credit_notes credit_notes_refund_id_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_notes
    ADD CONSTRAINT credit_notes_refund_id_key UNIQUE (refund_id);


--
-- Name: credit_pack_purchases credit_pack_purchases_idempotency_unique; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_pack_purchases
    ADD CONSTRAINT credit_pack_purchases_idempotency_unique UNIQUE (application, environment, account_id, product_id, idempotency_key);


--
-- Name: credit_pack_purchases credit_pack_purchases_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_pack_purchases
    ADD CONSTRAINT credit_pack_purchases_pkey PRIMARY KEY (id);


--
-- Name: credit_pack_purchases credit_pack_purchases_subject_unique; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_pack_purchases
    ADD CONSTRAINT credit_pack_purchases_subject_unique UNIQUE (id, account_id, product_id);


--
-- Name: credit_packs credit_packs_hosted_subject_unique; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_packs
    ADD CONSTRAINT credit_packs_hosted_subject_unique UNIQUE (id, product_id);


--
-- Name: credit_packs credit_packs_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_packs
    ADD CONSTRAINT credit_packs_pkey PRIMARY KEY (id);


--
-- Name: credit_packs credit_packs_product_id_slug_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_packs
    ADD CONSTRAINT credit_packs_product_id_slug_key UNIQUE (product_id, slug);


--
-- Name: delegation_client_profile_events delegation_client_profile_events_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.delegation_client_profile_events
    ADD CONSTRAINT delegation_client_profile_events_pkey PRIMARY KEY (id);


--
-- Name: delegation_client_profiles delegation_client_profiles_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.delegation_client_profiles
    ADD CONSTRAINT delegation_client_profiles_pkey PRIMARY KEY (authorizer_client_id, actor_client_id);


--
-- Name: invoice_lines invoice_lines_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.invoice_lines
    ADD CONSTRAINT invoice_lines_pkey PRIMARY KEY (id);


--
-- Name: invoices invoices_billing_operation_ref_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.invoices
    ADD CONSTRAINT invoices_billing_operation_ref_key UNIQUE (billing_operation_ref);


--
-- Name: invoices invoices_invoice_number_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.invoices
    ADD CONSTRAINT invoices_invoice_number_key UNIQUE (invoice_number);


--
-- Name: invoices invoices_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.invoices
    ADD CONSTRAINT invoices_pkey PRIMARY KEY (id);


--
-- Name: outbox_events outbox_events_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.outbox_events
    ADD CONSTRAINT outbox_events_pkey PRIMARY KEY (id);


--
-- Name: payments payments_hosted_identity_unique; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.payments
    ADD CONSTRAINT payments_hosted_identity_unique UNIQUE (id, account_id, provider, provider_environment, provider_merchant_account, purpose, checkout_contract);


--
-- Name: payments payments_operation_ref_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.payments
    ADD CONSTRAINT payments_operation_ref_key UNIQUE (operation_ref);


--
-- Name: payments payments_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.payments
    ADD CONSTRAINT payments_pkey PRIMARY KEY (id);


--
-- Name: payments payments_provider_provider_payment_id_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.payments
    ADD CONSTRAINT payments_provider_provider_payment_id_key UNIQUE (provider, provider_payment_id);


--
-- Name: plans plans_family_interval_effective_excl; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.plans
    ADD CONSTRAINT plans_family_interval_effective_excl EXCLUDE USING gist (product_id WITH =, plan_family_id WITH =, billing_interval WITH =, tstzrange(effective_from, effective_to, '[)'::text) WITH &&) WHERE ((active AND selectable));


--
-- Name: plans plans_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.plans
    ADD CONSTRAINT plans_pkey PRIMARY KEY (id);


--
-- Name: plans plans_product_id_slug_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.plans
    ADD CONSTRAINT plans_product_id_slug_key UNIQUE (product_id, slug);


--
-- Name: product_checkout_configurations product_checkout_configurations_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.product_checkout_configurations
    ADD CONSTRAINT product_checkout_configurations_pkey PRIMARY KEY (product_id, environment);


--
-- Name: product_delegation_actors product_delegation_actors_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.product_delegation_actors
    ADD CONSTRAINT product_delegation_actors_pkey PRIMARY KEY (product_id, environment, actor_client_id);


--
-- Name: product_delegation_configuration_events product_delegation_configuration_events_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.product_delegation_configuration_events
    ADD CONSTRAINT product_delegation_configuration_events_pkey PRIMARY KEY (id);


--
-- Name: product_delegation_configurations product_delegation_configurations_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.product_delegation_configurations
    ADD CONSTRAINT product_delegation_configurations_pkey PRIMARY KEY (product_id, environment);


--
-- Name: products products_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.products
    ADD CONSTRAINT products_pkey PRIMARY KEY (id);


--
-- Name: products products_slug_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.products
    ADD CONSTRAINT products_slug_key UNIQUE (slug);


--
-- Name: provider_events provider_events_delivery_identity_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.provider_events
    ADD CONSTRAINT provider_events_delivery_identity_key UNIQUE (provider, provider_environment, provider_merchant_account, provider_event_id);


--
-- Name: provider_events provider_events_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.provider_events
    ADD CONSTRAINT provider_events_pkey PRIMARY KEY (id);


--
-- Name: provider_reconciliation_checkpoints provider_reconciliation_checkpoints_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.provider_reconciliation_checkpoints
    ADD CONSTRAINT provider_reconciliation_checkpoints_pkey PRIMARY KEY (provider, provider_environment, provider_merchant_account);


--
-- Name: reconciliation_attempts reconciliation_attempts_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.reconciliation_attempts
    ADD CONSTRAINT reconciliation_attempts_pkey PRIMARY KEY (id);


--
-- Name: reconciliation_issues reconciliation_issues_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.reconciliation_issues
    ADD CONSTRAINT reconciliation_issues_pkey PRIMARY KEY (id);


--
-- Name: refunds refunds_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.refunds
    ADD CONSTRAINT refunds_pkey PRIMARY KEY (id);


--
-- Name: refunds refunds_provider_refund_id_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.refunds
    ADD CONSTRAINT refunds_provider_refund_id_key UNIQUE (provider_refund_id);


--
-- Name: reservation_allocations reservation_allocations_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.reservation_allocations
    ADD CONSTRAINT reservation_allocations_pkey PRIMARY KEY (reservation_id, grant_id);


--
-- Name: reservations reservations_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.reservations
    ADD CONSTRAINT reservations_pkey PRIMARY KEY (id);


--
-- Name: reservations reservations_wallet_id_execution_id_operation_seq_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.reservations
    ADD CONSTRAINT reservations_wallet_id_execution_id_operation_seq_key UNIQUE (wallet_id, execution_id, operation_seq);


--
-- Name: subscription_history subscription_history_operation_ref_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.subscription_history
    ADD CONSTRAINT subscription_history_operation_ref_key UNIQUE (operation_ref);


--
-- Name: subscription_history subscription_history_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.subscription_history
    ADD CONSTRAINT subscription_history_pkey PRIMARY KEY (id);


--
-- Name: subscription_transitions subscription_transitions_account_id_product_id_idempotency__key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.subscription_transitions
    ADD CONSTRAINT subscription_transitions_account_id_product_id_idempotency__key UNIQUE (account_id, product_id, idempotency_key);


--
-- Name: subscription_transitions subscription_transitions_hosted_subject_unique; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.subscription_transitions
    ADD CONSTRAINT subscription_transitions_hosted_subject_unique UNIQUE (id, account_id, product_id);


--
-- Name: subscription_transitions subscription_transitions_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.subscription_transitions
    ADD CONSTRAINT subscription_transitions_pkey PRIMARY KEY (id);


--
-- Name: subscriptions subscriptions_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.subscriptions
    ADD CONSTRAINT subscriptions_pkey PRIMARY KEY (id);


--
-- Name: threshold_notifications threshold_notifications_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.threshold_notifications
    ADD CONSTRAINT threshold_notifications_pkey PRIMARY KEY (wallet_id, period_key, threshold);


--
-- Name: usage_events usage_events_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.usage_events
    ADD CONSTRAINT usage_events_pkey PRIMARY KEY (id);


--
-- Name: usage_events usage_events_wallet_external_id_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.usage_events
    ADD CONSTRAINT usage_events_wallet_external_id_key UNIQUE (wallet_id, external_id);


--
-- Name: wallets wallets_account_id_product_id_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.wallets
    ADD CONSTRAINT wallets_account_id_product_id_key UNIQUE (account_id, product_id);


--
-- Name: wallets wallets_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.wallets
    ADD CONSTRAINT wallets_pkey PRIMARY KEY (id);


--
-- Name: webhook_deliveries webhook_deliveries_event_id_target_url_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.webhook_deliveries
    ADD CONSTRAINT webhook_deliveries_event_id_target_url_key UNIQUE (event_id, target_url);


--
-- Name: webhook_deliveries webhook_deliveries_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.webhook_deliveries
    ADD CONSTRAINT webhook_deliveries_pkey PRIMARY KEY (id);


--
-- Name: webhook_endpoints webhook_endpoints_account_id_application_key; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.webhook_endpoints
    ADD CONSTRAINT webhook_endpoints_account_id_application_key UNIQUE (account_id, application);


--
-- Name: webhook_endpoints webhook_endpoints_pkey; Type: CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.webhook_endpoints
    ADD CONSTRAINT webhook_endpoints_pkey PRIMARY KEY (id);


--
-- Name: account_ownership_transfers_one_open_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE UNIQUE INDEX account_ownership_transfers_one_open_idx ON {{schema}}.account_ownership_transfers USING btree (account_id, product_id) WHERE (status = ANY (ARRAY['authorized'::text, 'requires_paid_transition'::text]));


--
-- Name: audit_log_actor_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX audit_log_actor_idx ON {{schema}}.audit_log USING btree (actor_subject, created_at DESC);


--
-- Name: audit_log_resource_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX audit_log_resource_idx ON {{schema}}.audit_log USING btree (resource_type, resource_id, created_at DESC);


--
-- Name: billing_accounts_customer_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX billing_accounts_customer_idx ON {{schema}}.billing_accounts USING btree (customer_id);


--
-- Name: browser_login_transactions_expiry_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX browser_login_transactions_expiry_idx ON {{schema}}.browser_login_transactions USING btree (expires_at);


--
-- Name: browser_logout_transactions_expiry_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX browser_logout_transactions_expiry_idx ON {{schema}}.browser_logout_transactions USING btree (expires_at);


--
-- Name: browser_sessions_expiry_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX browser_sessions_expiry_idx ON {{schema}}.browser_sessions USING btree (absolute_expires_at, idle_expires_at);


--
-- Name: checkout_sessions_active_credit_purchase_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE UNIQUE INDEX checkout_sessions_active_credit_purchase_idx ON {{schema}}.checkout_sessions USING btree (credit_pack_purchase_id) WHERE ((credit_pack_purchase_id IS NOT NULL) AND (state = ANY (ARRAY['open'::text, 'launched'::text, 'abandoned'::text, 'processing'::text])));


--
-- Name: checkout_sessions_active_transition_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE UNIQUE INDEX checkout_sessions_active_transition_idx ON {{schema}}.checkout_sessions USING btree (subscription_transition_id) WHERE ((subscription_transition_id IS NOT NULL) AND (state = ANY (ARRAY['open'::text, 'launched'::text, 'abandoned'::text, 'processing'::text])));


--
-- Name: checkout_sessions_credit_purchase_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX checkout_sessions_credit_purchase_idx ON {{schema}}.checkout_sessions USING btree (credit_pack_purchase_id, created_at DESC) WHERE (credit_pack_purchase_id IS NOT NULL);


--
-- Name: checkout_sessions_expiry_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX checkout_sessions_expiry_idx ON {{schema}}.checkout_sessions USING btree (expires_at, id) WHERE (state = ANY (ARRAY['open'::text, 'launched'::text, 'abandoned'::text]));


--
-- Name: checkout_sessions_idempotency_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE UNIQUE INDEX checkout_sessions_idempotency_idx ON {{schema}}.checkout_sessions USING btree (application, environment, account_id, product_id, purpose, operation, COALESCE(subscription_transition_id, credit_pack_purchase_id), idempotency_key);


--
-- Name: checkout_sessions_processing_deadline_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX checkout_sessions_processing_deadline_idx ON {{schema}}.checkout_sessions USING btree (processing_deadline_at, id) WHERE (state = 'processing'::text);


--
-- Name: checkout_sessions_provider_support_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX checkout_sessions_provider_support_idx ON {{schema}}.checkout_sessions USING btree (provider, provider_environment, provider_merchant_account, payment_id);


--
-- Name: checkout_sessions_state_metrics_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX checkout_sessions_state_metrics_idx ON {{schema}}.checkout_sessions USING btree (state, updated_at, id);


--
-- Name: checkout_sessions_token_hash_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE UNIQUE INDEX checkout_sessions_token_hash_idx ON {{schema}}.checkout_sessions USING btree (token_hash);


--
-- Name: checkout_sessions_transition_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX checkout_sessions_transition_idx ON {{schema}}.checkout_sessions USING btree (subscription_transition_id, created_at DESC) WHERE (subscription_transition_id IS NOT NULL);


--
-- Name: credit_pack_purchases_account_product_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX credit_pack_purchases_account_product_idx ON {{schema}}.credit_pack_purchases USING btree (account_id, product_id, created_at DESC);


--
-- Name: credit_pack_purchases_state_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX credit_pack_purchases_state_idx ON {{schema}}.credit_pack_purchases USING btree (status, updated_at, id);


--
-- Name: delegation_client_profiles_enabled_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX delegation_client_profiles_enabled_idx ON {{schema}}.delegation_client_profiles USING btree (authorizer_client_id, actor_client_id) WHERE enabled;


--
-- Name: outbox_sequence_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX outbox_sequence_idx ON {{schema}}.outbox_events USING btree (sequence);


--
-- Name: payments_finance_reconciliation_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX payments_finance_reconciliation_idx ON {{schema}}.payments USING btree (provider, provider_environment, provider_merchant_account, COALESCE(finance_reconciled_at, updated_at, created_at), id) WHERE (status = ANY (ARRAY['captured'::{{schema}}.payment_status, 'refunded'::{{schema}}.payment_status]));


--
-- Name: payments_provider_idempotency_reference_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE UNIQUE INDEX payments_provider_idempotency_reference_idx ON {{schema}}.payments USING btree (provider, provider_environment, provider_merchant_account, provider_idempotency_reference) WHERE (provider_idempotency_reference IS NOT NULL);


--
-- Name: payments_provider_object_identity_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE UNIQUE INDEX payments_provider_object_identity_idx ON {{schema}}.payments USING btree (provider, provider_environment, provider_merchant_account, provider_object_id) WHERE (provider_object_id IS NOT NULL);


--
-- Name: payments_provider_object_lookup_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX payments_provider_object_lookup_idx ON {{schema}}.payments USING btree (provider, provider_environment, provider_merchant_account, provider_object_id) WHERE (provider_object_id IS NOT NULL);


--
-- Name: payments_provider_payment_lookup_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX payments_provider_payment_lookup_idx ON {{schema}}.payments USING btree (provider, provider_environment, provider_merchant_account, provider_payment_id) WHERE (provider_payment_id IS NOT NULL);


--
-- Name: payments_reconciliation_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX payments_reconciliation_idx ON {{schema}}.payments USING btree (COALESCE(reconciliation_next_attempt_at, last_reconciled_at, created_at), id) WHERE ((provider_object_id IS NOT NULL) AND (status = ANY (ARRAY['created'::{{schema}}.payment_status, 'authorized'::{{schema}}.payment_status])) AND (reconciliation_outcome IS DISTINCT FROM 'attention_required'::text));


--
-- Name: payments_request_id_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX payments_request_id_idx ON {{schema}}.payments USING btree (request_id) WHERE (request_id IS NOT NULL);


--
-- Name: payments_transition_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE UNIQUE INDEX payments_transition_idx ON {{schema}}.payments USING btree (transition_id) WHERE (transition_id IS NOT NULL);


--
-- Name: plans_catalogue_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX plans_catalogue_idx ON {{schema}}.plans USING btree (product_id, active, selectable, effective_from, effective_to);


--
-- Name: plans_one_default_per_product_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE UNIQUE INDEX plans_one_default_per_product_idx ON {{schema}}.plans USING btree (product_id) WHERE (default_for_product AND active);


--
-- Name: plans_product_active_price_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX plans_product_active_price_idx ON {{schema}}.plans USING btree (product_id, active, price_minor, slug);


--
-- Name: product_delegation_actors_client_environment_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE UNIQUE INDEX product_delegation_actors_client_environment_idx ON {{schema}}.product_delegation_actors USING btree (actor_client_id, environment);


--
-- Name: product_delegation_configurations_authorizer_environment_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE UNIQUE INDEX product_delegation_configurations_authorizer_environment_idx ON {{schema}}.product_delegation_configurations USING btree (authorizer_client_id, environment);


--
-- Name: products_active_slug_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX products_active_slug_idx ON {{schema}}.products USING btree (active, slug);


--
-- Name: provider_events_billmesh_payment_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX provider_events_billmesh_payment_idx ON {{schema}}.provider_events USING btree (billmesh_payment_id) WHERE (billmesh_payment_id IS NOT NULL);


--
-- Name: provider_events_delivery_received_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX provider_events_delivery_received_idx ON {{schema}}.provider_events USING btree (provider, provider_environment, provider_merchant_account, received_at DESC);


--
-- Name: provider_events_object_ref_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX provider_events_object_ref_idx ON {{schema}}.provider_events USING btree (provider, provider_environment, provider_merchant_account, provider_object_id) WHERE (provider_object_id IS NOT NULL);


--
-- Name: provider_events_payment_ref_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX provider_events_payment_ref_idx ON {{schema}}.provider_events USING btree (provider, provider_payment_id) WHERE (provider_payment_id IS NOT NULL);


--
-- Name: provider_events_refund_ref_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX provider_events_refund_ref_idx ON {{schema}}.provider_events USING btree (provider, provider_refund_id) WHERE (provider_refund_id IS NOT NULL);


--
-- Name: provider_events_request_id_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX provider_events_request_id_idx ON {{schema}}.provider_events USING btree (request_id) WHERE (request_id IS NOT NULL);


--
-- Name: reconciliation_attempts_payment_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX reconciliation_attempts_payment_idx ON {{schema}}.reconciliation_attempts USING btree (payment_id, attempted_at DESC);


--
-- Name: reconciliation_issues_identity_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE UNIQUE INDEX reconciliation_issues_identity_idx ON {{schema}}.reconciliation_issues USING btree (provider, provider_environment, provider_merchant_account, issue_type, COALESCE(payment_id, '00000000-0000-0000-0000-000000000000'::uuid), COALESCE(provider_object_id, ''::text), COALESCE(provider_payment_id, ''::text), COALESCE(provider_refund_id, ''::text)) WHERE (status <> 'resolved'::text);


--
-- Name: reconciliation_issues_status_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX reconciliation_issues_status_idx ON {{schema}}.reconciliation_issues USING btree (status, last_detected_at DESC, id);


--
-- Name: subscription_transitions_current_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX subscription_transitions_current_idx ON {{schema}}.subscription_transitions USING btree (account_id, product_id, created_at DESC);


--
-- Name: subscription_transitions_one_pending_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE UNIQUE INDEX subscription_transitions_one_pending_idx ON {{schema}}.subscription_transitions USING btree (account_id, product_id) WHERE (status = ANY (ARRAY['requires_payment'::text, 'processing'::text]));


--
-- Name: subscriptions_account_status_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX subscriptions_account_status_idx ON {{schema}}.subscriptions USING btree (account_id, status);


--
-- Name: subscriptions_one_current_product_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE UNIQUE INDEX subscriptions_one_current_product_idx ON {{schema}}.subscriptions USING btree (account_id, product_id) WHERE (status = ANY (ARRAY['pending'::{{schema}}.subscription_status, 'active'::{{schema}}.subscription_status, 'past_due'::{{schema}}.subscription_status]));


--
-- Name: usage_events_filter_idx; Type: INDEX; Schema: billmesh; Owner: -
--

CREATE INDEX usage_events_filter_idx ON {{schema}}.usage_events USING btree (wallet_id, meter, occurred_at);


--
-- Name: audit_log audit_log_prevent_update_delete; Type: TRIGGER; Schema: billmesh; Owner: -
--

CREATE TRIGGER audit_log_prevent_update_delete BEFORE DELETE OR UPDATE ON {{schema}}.audit_log FOR EACH ROW EXECUTE FUNCTION {{schema}}.prevent_audit_log_mutation();


--
-- Name: checkout_sessions checkout_sessions_financial_snapshot_trigger; Type: TRIGGER; Schema: billmesh; Owner: -
--

CREATE TRIGGER checkout_sessions_financial_snapshot_trigger BEFORE INSERT OR UPDATE OF subscription_transition_id, credit_pack_purchase_id, payment_id, amount_minor, currency, expires_at ON {{schema}}.checkout_sessions FOR EACH ROW EXECUTE FUNCTION {{schema}}.validate_checkout_session_financial_snapshot();


--
-- Name: credit_ledger credit_ledger_prevent_update_delete; Type: TRIGGER; Schema: billmesh; Owner: -
--

CREATE TRIGGER credit_ledger_prevent_update_delete BEFORE DELETE OR UPDATE ON {{schema}}.credit_ledger FOR EACH ROW EXECUTE FUNCTION {{schema}}.prevent_credit_ledger_mutation();


--
-- Name: credit_packs credit_packs_bump_catalogue_revision; Type: TRIGGER; Schema: billmesh; Owner: -
--

CREATE TRIGGER credit_packs_bump_catalogue_revision AFTER INSERT OR DELETE OR UPDATE ON {{schema}}.credit_packs FOR EACH ROW EXECUTE FUNCTION {{schema}}.bump_catalogue_revision();


--
-- Name: delegation_client_profiles delegation_client_profile_audit; Type: TRIGGER; Schema: billmesh; Owner: -
--

CREATE TRIGGER delegation_client_profile_audit AFTER INSERT OR DELETE OR UPDATE ON {{schema}}.delegation_client_profiles FOR EACH ROW EXECUTE FUNCTION {{schema}}.audit_delegation_client_profile();


--
-- Name: delegation_client_profiles delegation_client_profile_revision; Type: TRIGGER; Schema: billmesh; Owner: -
--

CREATE TRIGGER delegation_client_profile_revision BEFORE UPDATE ON {{schema}}.delegation_client_profiles FOR EACH ROW EXECUTE FUNCTION {{schema}}.maintain_delegation_client_profile_revision();


--
-- Name: invoices invoices_prevent_finalized_update; Type: TRIGGER; Schema: billmesh; Owner: -
--

CREATE TRIGGER invoices_prevent_finalized_update BEFORE DELETE OR UPDATE ON {{schema}}.invoices FOR EACH ROW EXECUTE FUNCTION {{schema}}.prevent_finalized_invoice_mutation();


--
-- Name: plans plans_bump_catalogue_revision; Type: TRIGGER; Schema: billmesh; Owner: -
--

CREATE TRIGGER plans_bump_catalogue_revision AFTER INSERT OR DELETE OR UPDATE ON {{schema}}.plans FOR EACH ROW EXECUTE FUNCTION {{schema}}.bump_catalogue_revision();


--
-- Name: products products_bump_catalogue_revision; Type: TRIGGER; Schema: billmesh; Owner: -
--

CREATE TRIGGER products_bump_catalogue_revision AFTER INSERT OR UPDATE ON {{schema}}.products FOR EACH ROW EXECUTE FUNCTION {{schema}}.bump_catalogue_revision();


--
-- Name: subscriptions subscriptions_bump_billing_revision; Type: TRIGGER; Schema: billmesh; Owner: -
--

CREATE TRIGGER subscriptions_bump_billing_revision AFTER INSERT OR DELETE OR UPDATE ON {{schema}}.subscriptions FOR EACH ROW EXECUTE FUNCTION {{schema}}.bump_billing_state_revision();


--
-- Name: subscription_transitions transitions_bump_billing_revision; Type: TRIGGER; Schema: billmesh; Owner: -
--

CREATE TRIGGER transitions_bump_billing_revision AFTER INSERT OR DELETE OR UPDATE ON {{schema}}.subscription_transitions FOR EACH ROW EXECUTE FUNCTION {{schema}}.bump_billing_state_revision();


--
-- Name: wallets wallets_bump_billing_revision; Type: TRIGGER; Schema: billmesh; Owner: -
--

CREATE TRIGGER wallets_bump_billing_revision AFTER INSERT OR DELETE OR UPDATE ON {{schema}}.wallets FOR EACH ROW EXECUTE FUNCTION {{schema}}.bump_billing_state_revision();


--
-- Name: account_links account_links_account_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.account_links
    ADD CONSTRAINT account_links_account_id_fkey FOREIGN KEY (account_id) REFERENCES {{schema}}.billing_accounts(id) ON DELETE CASCADE;


--
-- Name: account_ownership_transfers account_ownership_transfers_account_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.account_ownership_transfers
    ADD CONSTRAINT account_ownership_transfers_account_id_fkey FOREIGN KEY (account_id) REFERENCES {{schema}}.billing_accounts(id) ON DELETE CASCADE;


--
-- Name: account_ownership_transfers account_ownership_transfers_current_customer_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.account_ownership_transfers
    ADD CONSTRAINT account_ownership_transfers_current_customer_id_fkey FOREIGN KEY (current_customer_id) REFERENCES {{schema}}.billing_customers(id);


--
-- Name: account_ownership_transfers account_ownership_transfers_product_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.account_ownership_transfers
    ADD CONSTRAINT account_ownership_transfers_product_id_fkey FOREIGN KEY (product_id) REFERENCES {{schema}}.products(id) ON DELETE CASCADE;


--
-- Name: account_ownership_transfers account_ownership_transfers_proposed_customer_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.account_ownership_transfers
    ADD CONSTRAINT account_ownership_transfers_proposed_customer_id_fkey FOREIGN KEY (proposed_customer_id) REFERENCES {{schema}}.billing_customers(id);


--
-- Name: application_installations application_installations_account_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.application_installations
    ADD CONSTRAINT application_installations_account_id_fkey FOREIGN KEY (account_id) REFERENCES {{schema}}.billing_accounts(id) ON DELETE CASCADE;


--
-- Name: audit_log audit_log_account_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.audit_log
    ADD CONSTRAINT audit_log_account_id_fkey FOREIGN KEY (account_id) REFERENCES {{schema}}.billing_accounts(id);


--
-- Name: billing_account_ownership_history billing_account_ownership_history_account_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.billing_account_ownership_history
    ADD CONSTRAINT billing_account_ownership_history_account_id_fkey FOREIGN KEY (account_id) REFERENCES {{schema}}.billing_accounts(id) ON DELETE CASCADE;


--
-- Name: billing_account_ownership_history billing_account_ownership_history_new_customer_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.billing_account_ownership_history
    ADD CONSTRAINT billing_account_ownership_history_new_customer_id_fkey FOREIGN KEY (new_customer_id) REFERENCES {{schema}}.billing_customers(id);


--
-- Name: billing_account_ownership_history billing_account_ownership_history_previous_customer_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.billing_account_ownership_history
    ADD CONSTRAINT billing_account_ownership_history_previous_customer_id_fkey FOREIGN KEY (previous_customer_id) REFERENCES {{schema}}.billing_customers(id);


--
-- Name: billing_account_ownership_history billing_account_ownership_history_product_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.billing_account_ownership_history
    ADD CONSTRAINT billing_account_ownership_history_product_id_fkey FOREIGN KEY (product_id) REFERENCES {{schema}}.products(id) ON DELETE CASCADE;


--
-- Name: billing_account_ownership_history billing_account_ownership_history_transfer_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.billing_account_ownership_history
    ADD CONSTRAINT billing_account_ownership_history_transfer_id_fkey FOREIGN KEY (transfer_id) REFERENCES {{schema}}.account_ownership_transfers(id);


--
-- Name: billing_accounts billing_accounts_customer_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.billing_accounts
    ADD CONSTRAINT billing_accounts_customer_id_fkey FOREIGN KEY (customer_id) REFERENCES {{schema}}.billing_customers(id);


--
-- Name: billing_state_revisions billing_state_revisions_account_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.billing_state_revisions
    ADD CONSTRAINT billing_state_revisions_account_id_fkey FOREIGN KEY (account_id) REFERENCES {{schema}}.billing_accounts(id) ON DELETE CASCADE;


--
-- Name: billing_state_revisions billing_state_revisions_product_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.billing_state_revisions
    ADD CONSTRAINT billing_state_revisions_product_id_fkey FOREIGN KEY (product_id) REFERENCES {{schema}}.products(id) ON DELETE CASCADE;


--
-- Name: catalogue_revisions catalogue_revisions_product_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.catalogue_revisions
    ADD CONSTRAINT catalogue_revisions_product_id_fkey FOREIGN KEY (product_id) REFERENCES {{schema}}.products(id) ON DELETE CASCADE;


--
-- Name: checkout_sessions checkout_sessions_account_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.checkout_sessions
    ADD CONSTRAINT checkout_sessions_account_id_fkey FOREIGN KEY (account_id) REFERENCES {{schema}}.billing_accounts(id);


--
-- Name: checkout_sessions checkout_sessions_credit_purchase_fk; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.checkout_sessions
    ADD CONSTRAINT checkout_sessions_credit_purchase_fk FOREIGN KEY (credit_pack_purchase_id, account_id, product_id) REFERENCES {{schema}}.credit_pack_purchases(id, account_id, product_id);


--
-- Name: checkout_sessions checkout_sessions_payment_pin_fk; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.checkout_sessions
    ADD CONSTRAINT checkout_sessions_payment_pin_fk FOREIGN KEY (payment_id, account_id, provider, provider_environment, provider_merchant_account, purpose, checkout_contract) REFERENCES {{schema}}.payments(id, account_id, provider, provider_environment, provider_merchant_account, purpose, checkout_contract);


--
-- Name: checkout_sessions checkout_sessions_product_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.checkout_sessions
    ADD CONSTRAINT checkout_sessions_product_id_fkey FOREIGN KEY (product_id) REFERENCES {{schema}}.products(id);


--
-- Name: checkout_sessions checkout_sessions_transition_fk; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.checkout_sessions
    ADD CONSTRAINT checkout_sessions_transition_fk FOREIGN KEY (subscription_transition_id, account_id, product_id) REFERENCES {{schema}}.subscription_transitions(id, account_id, product_id);


--
-- Name: credit_grants credit_grants_wallet_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_grants
    ADD CONSTRAINT credit_grants_wallet_id_fkey FOREIGN KEY (wallet_id) REFERENCES {{schema}}.wallets(id);


--
-- Name: credit_ledger credit_ledger_grant_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_ledger
    ADD CONSTRAINT credit_ledger_grant_id_fkey FOREIGN KEY (grant_id) REFERENCES {{schema}}.credit_grants(id);


--
-- Name: credit_ledger credit_ledger_reservation_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_ledger
    ADD CONSTRAINT credit_ledger_reservation_id_fkey FOREIGN KEY (reservation_id) REFERENCES {{schema}}.reservations(id);


--
-- Name: credit_ledger credit_ledger_wallet_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_ledger
    ADD CONSTRAINT credit_ledger_wallet_id_fkey FOREIGN KEY (wallet_id) REFERENCES {{schema}}.wallets(id);


--
-- Name: credit_notes credit_notes_invoice_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_notes
    ADD CONSTRAINT credit_notes_invoice_id_fkey FOREIGN KEY (invoice_id) REFERENCES {{schema}}.invoices(id);


--
-- Name: credit_notes credit_notes_refund_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_notes
    ADD CONSTRAINT credit_notes_refund_id_fkey FOREIGN KEY (refund_id) REFERENCES {{schema}}.refunds(id);


--
-- Name: credit_pack_purchases credit_pack_purchases_account_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_pack_purchases
    ADD CONSTRAINT credit_pack_purchases_account_id_fkey FOREIGN KEY (account_id) REFERENCES {{schema}}.billing_accounts(id);


--
-- Name: credit_pack_purchases credit_pack_purchases_pack_product_fk; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_pack_purchases
    ADD CONSTRAINT credit_pack_purchases_pack_product_fk FOREIGN KEY (credit_pack_id, product_id) REFERENCES {{schema}}.credit_packs(id, product_id);


--
-- Name: credit_pack_purchases credit_pack_purchases_product_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_pack_purchases
    ADD CONSTRAINT credit_pack_purchases_product_id_fkey FOREIGN KEY (product_id) REFERENCES {{schema}}.products(id);


--
-- Name: credit_packs credit_packs_product_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.credit_packs
    ADD CONSTRAINT credit_packs_product_id_fkey FOREIGN KEY (product_id) REFERENCES {{schema}}.products(id);


--
-- Name: invoice_lines invoice_lines_invoice_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.invoice_lines
    ADD CONSTRAINT invoice_lines_invoice_id_fkey FOREIGN KEY (invoice_id) REFERENCES {{schema}}.invoices(id) ON DELETE RESTRICT;


--
-- Name: invoices invoices_account_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.invoices
    ADD CONSTRAINT invoices_account_id_fkey FOREIGN KEY (account_id) REFERENCES {{schema}}.billing_accounts(id);


--
-- Name: invoices invoices_payment_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.invoices
    ADD CONSTRAINT invoices_payment_id_fkey FOREIGN KEY (payment_id) REFERENCES {{schema}}.payments(id);


--
-- Name: invoices invoices_subscription_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.invoices
    ADD CONSTRAINT invoices_subscription_id_fkey FOREIGN KEY (subscription_id) REFERENCES {{schema}}.subscriptions(id);


--
-- Name: outbox_events outbox_events_account_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.outbox_events
    ADD CONSTRAINT outbox_events_account_id_fkey FOREIGN KEY (account_id) REFERENCES {{schema}}.billing_accounts(id);


--
-- Name: outbox_events outbox_events_product_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.outbox_events
    ADD CONSTRAINT outbox_events_product_id_fkey FOREIGN KEY (product_id) REFERENCES {{schema}}.products(id);


--
-- Name: payments payments_account_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.payments
    ADD CONSTRAINT payments_account_id_fkey FOREIGN KEY (account_id) REFERENCES {{schema}}.billing_accounts(id);


--
-- Name: payments payments_credit_pack_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.payments
    ADD CONSTRAINT payments_credit_pack_id_fkey FOREIGN KEY (credit_pack_id) REFERENCES {{schema}}.credit_packs(id);


--
-- Name: payments payments_transition_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.payments
    ADD CONSTRAINT payments_transition_id_fkey FOREIGN KEY (transition_id) REFERENCES {{schema}}.subscription_transitions(id);


--
-- Name: plans plans_product_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.plans
    ADD CONSTRAINT plans_product_id_fkey FOREIGN KEY (product_id) REFERENCES {{schema}}.products(id);


--
-- Name: product_checkout_configurations product_checkout_configurations_product_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.product_checkout_configurations
    ADD CONSTRAINT product_checkout_configurations_product_id_fkey FOREIGN KEY (product_id) REFERENCES {{schema}}.products(id) ON DELETE CASCADE;


--
-- Name: product_delegation_actors product_delegation_actors_product_id_environment_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.product_delegation_actors
    ADD CONSTRAINT product_delegation_actors_product_id_environment_fkey FOREIGN KEY (product_id, environment) REFERENCES {{schema}}.product_delegation_configurations(product_id, environment) ON DELETE CASCADE;


--
-- Name: product_delegation_configurations product_delegation_configurations_product_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.product_delegation_configurations
    ADD CONSTRAINT product_delegation_configurations_product_id_fkey FOREIGN KEY (product_id) REFERENCES {{schema}}.products(id) ON DELETE CASCADE;


--
-- Name: provider_events provider_events_billmesh_payment_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.provider_events
    ADD CONSTRAINT provider_events_billmesh_payment_id_fkey FOREIGN KEY (billmesh_payment_id) REFERENCES {{schema}}.payments(id);


--
-- Name: reconciliation_attempts reconciliation_attempts_payment_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.reconciliation_attempts
    ADD CONSTRAINT reconciliation_attempts_payment_id_fkey FOREIGN KEY (payment_id) REFERENCES {{schema}}.payments(id);


--
-- Name: reconciliation_issues reconciliation_issues_account_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.reconciliation_issues
    ADD CONSTRAINT reconciliation_issues_account_id_fkey FOREIGN KEY (account_id) REFERENCES {{schema}}.billing_accounts(id);


--
-- Name: reconciliation_issues reconciliation_issues_payment_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.reconciliation_issues
    ADD CONSTRAINT reconciliation_issues_payment_id_fkey FOREIGN KEY (payment_id) REFERENCES {{schema}}.payments(id);


--
-- Name: refunds refunds_payment_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.refunds
    ADD CONSTRAINT refunds_payment_id_fkey FOREIGN KEY (payment_id) REFERENCES {{schema}}.payments(id);


--
-- Name: reservation_allocations reservation_allocations_grant_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.reservation_allocations
    ADD CONSTRAINT reservation_allocations_grant_id_fkey FOREIGN KEY (grant_id) REFERENCES {{schema}}.credit_grants(id);


--
-- Name: reservation_allocations reservation_allocations_reservation_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.reservation_allocations
    ADD CONSTRAINT reservation_allocations_reservation_id_fkey FOREIGN KEY (reservation_id) REFERENCES {{schema}}.reservations(id);


--
-- Name: reservations reservations_wallet_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.reservations
    ADD CONSTRAINT reservations_wallet_id_fkey FOREIGN KEY (wallet_id) REFERENCES {{schema}}.wallets(id);


--
-- Name: subscription_history subscription_history_plan_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.subscription_history
    ADD CONSTRAINT subscription_history_plan_id_fkey FOREIGN KEY (plan_id) REFERENCES {{schema}}.plans(id);


--
-- Name: subscription_history subscription_history_subscription_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.subscription_history
    ADD CONSTRAINT subscription_history_subscription_id_fkey FOREIGN KEY (subscription_id) REFERENCES {{schema}}.subscriptions(id);


--
-- Name: subscription_transitions subscription_transitions_account_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.subscription_transitions
    ADD CONSTRAINT subscription_transitions_account_id_fkey FOREIGN KEY (account_id) REFERENCES {{schema}}.billing_accounts(id);


--
-- Name: subscription_transitions subscription_transitions_product_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.subscription_transitions
    ADD CONSTRAINT subscription_transitions_product_id_fkey FOREIGN KEY (product_id) REFERENCES {{schema}}.products(id);


--
-- Name: subscription_transitions subscription_transitions_subscription_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.subscription_transitions
    ADD CONSTRAINT subscription_transitions_subscription_id_fkey FOREIGN KEY (subscription_id) REFERENCES {{schema}}.subscriptions(id);


--
-- Name: subscription_transitions subscription_transitions_target_plan_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.subscription_transitions
    ADD CONSTRAINT subscription_transitions_target_plan_id_fkey FOREIGN KEY (target_plan_id) REFERENCES {{schema}}.plans(id);


--
-- Name: subscriptions subscriptions_account_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.subscriptions
    ADD CONSTRAINT subscriptions_account_id_fkey FOREIGN KEY (account_id) REFERENCES {{schema}}.billing_accounts(id);


--
-- Name: subscriptions subscriptions_plan_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.subscriptions
    ADD CONSTRAINT subscriptions_plan_id_fkey FOREIGN KEY (plan_id) REFERENCES {{schema}}.plans(id);


--
-- Name: subscriptions subscriptions_product_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.subscriptions
    ADD CONSTRAINT subscriptions_product_id_fkey FOREIGN KEY (product_id) REFERENCES {{schema}}.products(id);


--
-- Name: threshold_notifications threshold_notifications_event_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.threshold_notifications
    ADD CONSTRAINT threshold_notifications_event_id_fkey FOREIGN KEY (event_id) REFERENCES {{schema}}.outbox_events(id);


--
-- Name: threshold_notifications threshold_notifications_wallet_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.threshold_notifications
    ADD CONSTRAINT threshold_notifications_wallet_id_fkey FOREIGN KEY (wallet_id) REFERENCES {{schema}}.wallets(id) ON DELETE CASCADE;


--
-- Name: usage_events usage_events_reservation_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.usage_events
    ADD CONSTRAINT usage_events_reservation_id_fkey FOREIGN KEY (reservation_id) REFERENCES {{schema}}.reservations(id);


--
-- Name: usage_events usage_events_wallet_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.usage_events
    ADD CONSTRAINT usage_events_wallet_id_fkey FOREIGN KEY (wallet_id) REFERENCES {{schema}}.wallets(id);


--
-- Name: wallets wallets_account_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.wallets
    ADD CONSTRAINT wallets_account_id_fkey FOREIGN KEY (account_id) REFERENCES {{schema}}.billing_accounts(id);


--
-- Name: wallets wallets_product_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.wallets
    ADD CONSTRAINT wallets_product_id_fkey FOREIGN KEY (product_id) REFERENCES {{schema}}.products(id);


--
-- Name: webhook_deliveries webhook_deliveries_endpoint_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.webhook_deliveries
    ADD CONSTRAINT webhook_deliveries_endpoint_id_fkey FOREIGN KEY (endpoint_id) REFERENCES {{schema}}.webhook_endpoints(id);


--
-- Name: webhook_deliveries webhook_deliveries_event_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.webhook_deliveries
    ADD CONSTRAINT webhook_deliveries_event_id_fkey FOREIGN KEY (event_id) REFERENCES {{schema}}.outbox_events(id);


--
-- Name: webhook_endpoints webhook_endpoints_account_id_fkey; Type: FK CONSTRAINT; Schema: billmesh; Owner: -
--

ALTER TABLE ONLY {{schema}}.webhook_endpoints
    ADD CONSTRAINT webhook_endpoints_account_id_fkey FOREIGN KEY (account_id) REFERENCES {{schema}}.billing_accounts(id) ON DELETE CASCADE;


--
-- PostgreSQL database dump complete
--

-- +goose Down
DROP SCHEMA IF EXISTS {{schema}} CASCADE;

