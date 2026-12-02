package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestRazorpayOperationalAssetsCoverRequiredDashboardsAlertsAndRunbooks(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve source path")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(source), "..", ".."))

	dashboardRaw, err := os.ReadFile(filepath.Join(root, "deploy", "observability", "razorpay-dashboard.json"))
	if err != nil {
		t.Fatal(err)
	}
	var dashboard struct {
		Title  string `json:"title"`
		Panels []struct {
			Title string `json:"title"`
		} `json:"panels"`
	}
	if err := json.Unmarshal(dashboardRaw, &dashboard); err != nil {
		t.Fatal(err)
	}
	panelTitles := make([]string, 0, len(dashboard.Panels))
	for _, panel := range dashboard.Panels {
		panelTitles = append(panelTitles, panel.Title)
	}
	joinedPanels := strings.ToLower(strings.Join(panelTitles, " "))
	for _, required := range []string{"checkout", "webhook", "reconciliation", "unfulfilled", "refund", "subscription"} {
		if !strings.Contains(joinedPanels, required) {
			t.Fatalf("dashboard lacks %s panel: %v", required, panelTitles)
		}
	}

	alertsRaw, err := os.ReadFile(filepath.Join(root, "deploy", "observability", "razorpay-alerts.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var alerts map[string]any
	if err := yaml.Unmarshal(alertsRaw, &alerts); err != nil {
		t.Fatal(err)
	}
	alertsText := string(alertsRaw)
	for _, required := range []string{
		"BillmeshRazorpayProviderFailures", "BillmeshRazorpayInvalidSignatureSpike",
		"BillmeshRazorpayWebhookProcessingFailures", "BillmeshRazorpayWebhookAcknowledgementSlow",
		"BillmeshRazorpayReconciliationBacklog", "BillmeshRazorpayCapturedUnfulfilled", "BillmeshRazorpayLedgerMismatch",
	} {
		if !strings.Contains(alertsText, required) {
			t.Fatalf("alert %s is missing", required)
		}
	}

	operations, err := os.ReadFile(filepath.Join(root, "docs", "runbooks", "razorpay-operations.md"))
	if err != nil {
		t.Fatal(err)
	}
	operationsText := strings.ToLower(string(operations))
	for _, required := range []string{"webhook disablement", "delayed or failed delivery", "provider outage", "ambiguous order creation", "missed capture", "duplicate charge", "refund or ledger mismatch", "reconciliation failure"} {
		if !strings.Contains(operationsText, required) {
			t.Fatalf("operations runbook lacks %q", required)
		}
	}
	rotation, err := os.ReadFile(filepath.Join(root, "docs", "runbooks", "razorpay-key-rotation.md"))
	if err != nil || !strings.Contains(strings.ToLower(string(rotation)), "zero-downtime") {
		t.Fatalf("rotation runbook is incomplete: %v", err)
	}
}

func TestHostedCheckoutOperationalAssetsCoverProviderNeutralOperations(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve source path")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(source), "..", ".."))

	dashboardRaw, err := os.ReadFile(filepath.Join(root, "deploy", "observability", "hosted-checkout-dashboard.json"))
	if err != nil {
		t.Fatal(err)
	}
	var dashboard struct {
		Title  string `json:"title"`
		Panels []struct {
			Title   string `json:"title"`
			Targets []struct {
				Expression string `json:"expr"`
			} `json:"targets"`
		} `json:"panels"`
	}
	if err := json.Unmarshal(dashboardRaw, &dashboard); err != nil {
		t.Fatal(err)
	}
	var panelTitles, expressions []string
	for _, panel := range dashboard.Panels {
		panelTitles = append(panelTitles, panel.Title)
		for _, target := range panel.Targets {
			expressions = append(expressions, target.Expression)
		}
	}
	joinedPanels := strings.ToLower(strings.Join(panelTitles, " "))
	for _, required := range []string{"conversion", "provider health", "webhook delay", "webhook backlog", "processing age", "expiry", "late capture", "refund", "fulfilment"} {
		if !strings.Contains(joinedPanels, required) {
			t.Fatalf("hosted checkout dashboard lacks %q panel: %v", required, panelTitles)
		}
	}
	if strings.Contains(strings.Join(expressions, " "), "billmesh_razorpay_order_create") {
		t.Fatal("provider-neutral dashboard depends on Razorpay order creation metrics")
	}

	alertsRaw, err := os.ReadFile(filepath.Join(root, "deploy", "observability", "hosted-checkout-alerts.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var alerts map[string]any
	if err := yaml.Unmarshal(alertsRaw, &alerts); err != nil {
		t.Fatal(err)
	}
	alertsText := string(alertsRaw)
	for _, required := range []string{
		"BillmeshHostedCheckoutProviderOutage", "BillmeshHostedCheckoutSignatureFailures",
		"BillmeshHostedCheckoutWebhookBacklog", "BillmeshHostedCheckoutProcessingSLOBreach",
		"BillmeshHostedCheckoutReconciliationBacklog", "BillmeshHostedCheckoutLateCapture",
		"BillmeshHostedCheckoutRefundFailure", "BillmeshHostedCheckoutFulfilmentMismatch",
	} {
		if !strings.Contains(alertsText, required) {
			t.Fatalf("hosted checkout alert %s is missing", required)
		}
	}
	if !strings.Contains(alertsText, "runbook_url: docs/runbooks/hosted-checkout-operations.md#") {
		t.Fatal("hosted checkout alerts do not link the provider-neutral runbook")
	}

	runbookRaw, err := os.ReadFile(filepath.Join(root, "docs", "runbooks", "hosted-checkout-operations.md"))
	if err != nil {
		t.Fatal(err)
	}
	runbook := strings.ToLower(string(runbookRaw))
	for _, required := range []string{"hosted checkout incident", "provider outage", "webhook failure or backlog", "late capture", "refund failure", "token leak", "rollback", "exercise evidence"} {
		if !strings.Contains(runbook, required) {
			t.Fatalf("hosted checkout runbook lacks %q", required)
		}
	}

	ownersRaw, err := os.ReadFile(filepath.Join(root, "docs", "hosted-checkout-operations.md"))
	if err != nil {
		t.Fatal(err)
	}
	owners := strings.ToLower(string(ownersRaw))
	for _, required := range []string{"payments engineering", "finance operations", "incident response", "customer support"} {
		if !strings.Contains(owners, required) {
			t.Fatalf("hosted checkout ownership lacks %q", required)
		}
	}

	governanceRaw, err := os.ReadFile(filepath.Join(root, "docs", "hosted-checkout-data-governance.md"))
	if err != nil {
		t.Fatal(err)
	}
	governance := strings.ToLower(string(governanceRaw))
	for _, required := range []string{"checkout token hash", "branding snapshot", "raw provider webhook body", "reconciliation attempts", "admin support lookup", "legal hold", "deletion job"} {
		if !strings.Contains(governance, required) {
			t.Fatalf("hosted checkout data governance lacks %q", required)
		}
	}

	exercisePath := filepath.Join(root, "tools", "api", "ci", "run-hosted-checkout-incident-exercise.sh")
	exerciseInfo, err := os.Stat(exercisePath)
	if err != nil {
		t.Fatal(err)
	}
	if exerciseInfo.Mode().Perm()&0o111 == 0 {
		t.Fatal("hosted checkout incident exercise is not executable")
	}
	exerciseRaw, err := os.ReadFile(exercisePath)
	if err != nil {
		t.Fatal(err)
	}
	exercise := string(exerciseRaw)
	for _, required := range []string{
		"production|prod|live", "alert-exercises.tsv", "runbook-exercises.tsv", "checksums.sha256",
		"BillmeshHostedCheckoutProviderOutage", "BillmeshHostedCheckoutSignatureFailures",
		"BillmeshHostedCheckoutWebhookBacklog", "BillmeshHostedCheckoutProcessingSLOBreach",
		"BillmeshHostedCheckoutReconciliationBacklog", "BillmeshHostedCheckoutLateCapture",
		"BillmeshHostedCheckoutRefundFailure", "BillmeshHostedCheckoutFulfilmentMismatch",
		"Hosted checkout incident", "Provider outage", "Webhook failure or backlog", "Late capture",
		"Refund failure", "Token leak", "Rollback",
	} {
		if !strings.Contains(exercise, required) {
			t.Fatalf("hosted checkout incident exercise lacks %q", required)
		}
	}
	evidenceTemplate, err := os.ReadFile(filepath.Join(root, "docs", "hosted-checkout-incident-exercise-evidence.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"exercise_type: synthetic_nonproduction", "total: 8", "total: 7", "checkout_tokens_recorded: false", "raw_provider_payloads_recorded: false"} {
		if !strings.Contains(string(evidenceTemplate), required) {
			t.Fatalf("hosted checkout evidence template lacks %q", required)
		}
	}

	sloRaw, err := os.ReadFile(filepath.Join(root, "docs", "hosted-checkout-slos.md"))
	if err != nil {
		t.Fatal(err)
	}
	slos := strings.ToLower(string(sloRaw))
	for _, required := range []string{
		"hosted-page availability", "99.95%", "checkout-session creation", "99.9%",
		"webhook acknowledgement", "payment convergence", "reconciliation recovery",
		"p95 <= 1 second", "within 10 minutes", "within 15 minutes", "error budget",
		"billmesh_checkout_processing_age_seconds", "billmesh_payment_reconciliation_total",
	} {
		if !strings.Contains(slos, required) {
			t.Fatalf("hosted checkout SLO contract lacks %q", required)
		}
	}
}
