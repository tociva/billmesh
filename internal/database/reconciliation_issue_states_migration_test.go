package database

import (
	"strings"
	"testing"
)

func TestReconciliationIssueStatesMigrationAddsBoundedAttentionOutcomes(t *testing.T) {
	raw, err := migrationFiles.ReadFile("migrations/00029_reconciliation_issue_states.sql")
	if err != nil {
		t.Fatal(err)
	}
	migration := string(raw)
	for _, required := range []string{"late_capture", "payment_unresolved", "provider_terminal_state"} {
		if !strings.Contains(migration, required) {
			t.Errorf("reconciliation issue migration is missing %q", required)
		}
	}
}
