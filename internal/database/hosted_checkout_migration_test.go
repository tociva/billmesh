package database

import (
	"strings"
	"testing"
)

func TestHostedCheckoutMigrationPreservesUpgradeAndRollbackEvidence(t *testing.T) {
	raw, err := migrationFiles.ReadFile("migrations/00027_hosted_checkout_sessions.sql")
	if err != nil {
		t.Fatal(err)
	}
	migration := string(raw)
	for _, required := range []string{
		"CREATE TABLE checkout_sessions",
		"CREATE TABLE credit_pack_purchases",
		"SET purpose = CASE purpose",
		"checkout_contract text NOT NULL DEFAULT 'legacy_provider'",
		"token_hash bytea NOT NULL CHECK (octet_length(token_hash) = 32)",
		"cannot roll back hosted checkout migration while checkout_sessions contains evidence",
		"cannot roll back hosted checkout migration while credit_pack_purchases contains evidence",
		"cannot roll back hosted checkout migration while hosted_v1 payments contain evidence",
	} {
		if !strings.Contains(migration, required) {
			t.Errorf("hosted checkout migration is missing %q", required)
		}
	}
}
