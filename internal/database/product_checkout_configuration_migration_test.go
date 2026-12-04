package database

import (
	"strings"
	"testing"
)

func TestProductCheckoutConfigurationMigrationContract(t *testing.T) {
	raw, err := migrationFiles.ReadFile("migrations/00031_product_checkout_configuration.sql")
	if err != nil {
		t.Fatal(err)
	}
	migration := string(raw)
	for _, required := range []string{
		"CREATE TABLE product_checkout_configurations",
		"PRIMARY KEY (product_id, environment)",
		"REFERENCES products(id) ON DELETE CASCADE",
		"jsonb_typeof(return_urls) = 'array'",
		"jsonb_array_length(return_urls) > 0",
	} {
		if !strings.Contains(migration, required) {
			t.Errorf("product checkout configuration migration is missing %q", required)
		}
	}
}
