package database

import (
	"strings"
	"testing"
)

func TestLegacyCheckoutRemovalMigrationLeavesHostedOnlyProviderNeutralSchema(t *testing.T) {
	raw, err := migrationFiles.ReadFile("migrations/00030_remove_legacy_checkout.sql")
	if err != nil {
		t.Fatal(err)
	}
	migration := string(raw)
	for _, required := range []string{
		"DROP COLUMN provider_order_id",
		"DROP COLUMN checkout_confirmation_hash",
		"RENAME COLUMN provider_receipt TO provider_idempotency_reference",
		"RENAME COLUMN provider_order_id TO provider_object_id",
		"CHECK (checkout_contract = 'hosted_v1')",
		"legacy checkout payments must be removed before applying hosted-only schema",
	} {
		if !strings.Contains(migration, required) {
			t.Errorf("legacy checkout removal migration is missing %q", required)
		}
	}
}
