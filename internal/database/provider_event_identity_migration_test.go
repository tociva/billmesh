package database

import (
	"strings"
	"testing"
)

func TestProviderEventIdentityMigrationScopesDurableDeduplication(t *testing.T) {
	raw, err := migrationFiles.ReadFile("migrations/00028_provider_event_identity.sql")
	if err != nil {
		t.Fatal(err)
	}
	migration := string(raw)
	for _, required := range []string{
		"provider_environment text",
		"provider_merchant_account text",
		"received_at timestamptz",
		"UNIQUE (provider, provider_environment, provider_merchant_account, provider_event_id)",
		"cannot roll back provider event identity migration while scoped duplicate event identities exist",
	} {
		if !strings.Contains(migration, required) {
			t.Errorf("provider event identity migration is missing %q", required)
		}
	}
}
