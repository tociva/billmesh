package database

import (
	"strings"
	"testing"
)

func TestBaselineMigrationDefinesFinalDatabaseContract(t *testing.T) {
	raw, err := migrationFiles.ReadFile("migrations/00001_billmesh_baseline.sql")
	if err != nil {
		t.Fatal(err)
	}
	baseline := string(raw)
	for _, required := range []string{
		"CREATE SCHEMA billmesh",
		"CREATE EXTENSION IF NOT EXISTS btree_gist WITH SCHEMA billmesh",
		"CREATE EXTENSION IF NOT EXISTS pgcrypto WITH SCHEMA public",
		"CREATE TABLE billmesh.checkout_sessions",
		"CREATE TABLE billmesh.credit_pack_purchases",
		"CREATE TABLE billmesh.product_checkout_configurations",
		"CONSTRAINT checkout_sessions_token_hash_check CHECK ((octet_length(token_hash) = 32))",
		"CONSTRAINT payments_checkout_contract_check CHECK ((checkout_contract = 'hosted_v1'::text))",
		"ADD CONSTRAINT provider_events_delivery_identity_key UNIQUE (provider, provider_environment, provider_merchant_account, provider_event_id)",
		"'late_capture'::text, 'payment_unresolved'::text, 'provider_terminal_state'::text",
		"ADD CONSTRAINT product_checkout_configurations_pkey PRIMARY KEY (product_id, environment)",
		"ADD CONSTRAINT product_checkout_configurations_product_id_fkey FOREIGN KEY (product_id) REFERENCES billmesh.products(id) ON DELETE CASCADE",
		"jsonb_array_length(return_urls) > 0",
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
}
