package database

import (
	"io/fs"
	"strings"
	"testing"
)

func TestBaselineMigrationDefinesFinalDatabaseContract(t *testing.T) {
	sub, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := fs.ReadFile(schemaMigrationFS{FS: sub, quotedSchema: quoteSchema("configured_test_schema")}, "00001_billmesh_baseline.sql")
	if err != nil {
		t.Fatal(err)
	}
	baseline := string(raw)
	for _, required := range []string{
		`DROP SCHEMA IF EXISTS "configured_test_schema";`,
		`CREATE SCHEMA "configured_test_schema"`,
		`CREATE EXTENSION IF NOT EXISTS btree_gist WITH SCHEMA "configured_test_schema"`,
		"CREATE EXTENSION IF NOT EXISTS pgcrypto WITH SCHEMA public",
		`CREATE TABLE "configured_test_schema".checkout_sessions`,
		`CREATE TABLE "configured_test_schema".credit_pack_purchases`,
		`CREATE TABLE "configured_test_schema".product_checkout_configurations`,
		`SET search_path TO "configured_test_schema", 'pg_catalog'`,
		"CONSTRAINT checkout_sessions_token_hash_check CHECK ((octet_length(token_hash) = 32))",
		"CONSTRAINT payments_checkout_contract_check CHECK ((checkout_contract = 'hosted_v1'::text))",
		"ADD CONSTRAINT provider_events_delivery_identity_key UNIQUE (provider, provider_environment, provider_merchant_account, provider_event_id)",
		"'late_capture'::text, 'payment_unresolved'::text, 'provider_terminal_state'::text",
		"ADD CONSTRAINT product_checkout_configurations_pkey PRIMARY KEY (product_id, environment)",
		`ADD CONSTRAINT product_checkout_configurations_product_id_fkey FOREIGN KEY (product_id) REFERENCES "configured_test_schema".products(id) ON DELETE CASCADE`,
		"jsonb_array_length(return_urls) > 0",
		`DROP SCHEMA IF EXISTS "configured_test_schema" CASCADE`,
	} {
		if !strings.Contains(baseline, required) {
			t.Errorf("baseline migration is missing %q", required)
		}
	}
	for _, legacy := range []string{
		"provider_order_id",
		"provider_receipt",
		"checkout_confirmation_hash",
		"checkout_confirmed_at",
		"legacy_provider",
	} {
		if strings.Contains(baseline, legacy) {
			t.Errorf("baseline migration retains legacy checkout identifier %q", legacy)
		}
	}
	if strings.Contains(baseline, schemaPlaceholder) {
		t.Error("baseline migration contains an unresolved schema placeholder")
	}
	up, _, found := strings.Cut(baseline, "-- +goose Down")
	if !found {
		t.Fatal("baseline migration is missing the goose Down section")
	}
	if strings.Contains(up, `DROP SCHEMA IF EXISTS "configured_test_schema" CASCADE`) {
		t.Error("baseline migration must not destructively replace a non-empty application schema")
	}
}

func TestBaselineMigrationDoesNotHardcodeApplicationSchema(t *testing.T) {
	raw, err := migrationFiles.ReadFile("migrations/00001_billmesh_baseline.sql")
	if err != nil {
		t.Fatal(err)
	}
	baseline := string(raw)
	for _, hardcoded := range []string{
		"CREATE SCHEMA billmesh",
		"WITH SCHEMA billmesh",
		"CREATE TYPE billmesh.",
		"CREATE FUNCTION billmesh.",
		"CREATE TABLE billmesh.",
		"ALTER TABLE billmesh.",
		"REFERENCES billmesh.",
		" ON billmesh.",
		"FUNCTION billmesh.",
		"SET search_path TO 'billmesh'",
		"DROP SCHEMA IF EXISTS billmesh",
	} {
		if strings.Contains(baseline, hardcoded) {
			t.Errorf("baseline migration hardcodes the application schema in %q", hardcoded)
		}
	}
	if !strings.Contains(baseline, "'billmesh.billing'") {
		t.Error("schema rendering must not alter Billmesh authorization scopes")
	}
}
