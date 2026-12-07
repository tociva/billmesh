//go:build emission_pause_drain

package payments_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tociva/billmesh/tests/testkit"
)

func TestEmissionPauseDrainsExistingHostedCheckout(t *testing.T) {
	evidence := readEmissionPauseEvidence(t)
	h := testkit.NewHTTP(t)
	applicationToken := h.IssueToken(t, evidence.Organization, "daybook", []string{"billing:read", "billing:write"}, map[string]any{
		"environment": "development", "client_id": "billmesh-global-admin-test",
	})
	checkoutHeaders := http.Header{
		"Authorization": []string{"Checkout " + evidence.CheckoutToken},
		"Host":          []string{evidence.CheckoutHost},
	}
	h.RequireStatusWithHeaders(t, http.StatusOK, http.MethodGet, "/v1/hosted-checkout/session", nil, "", checkoutHeaders)
	launchRaw := h.RequireStatusWithHeaders(t, http.StatusOK, http.MethodPost, "/v1/hosted-checkout/session/launch", map[string]any{}, "", checkoutHeaders)
	var launch struct {
		Adapter string `json:"adapter"`
		Mode    string `json:"mode"`
		Config  struct {
			OrderID string `json:"order_id"`
		} `json:"config"`
	}
	if err := json.Unmarshal(launchRaw, &launch); err != nil || launch.Adapter != "razorpay" || launch.Mode != "sdk" || !strings.HasPrefix(launch.Config.OrderID, "order_") {
		t.Fatalf("existing session did not launch after emission pause: %s", launchRaw)
	}

	status, blockedRaw, _ := h.JSONWithHeaders(t, http.MethodPost, "/v1/credit-pack-purchases", map[string]any{
		"credit_pack_id": evidence.CreditPackID,
		"success_url":    "https://app.daybook.test/billing/success",
		"cancel_url":     "https://app.daybook.test/billing/cancel",
	}, applicationToken, http.Header{"Idempotency-Key": []string{testkit.Unique("emission-paused")}})
	if status != http.StatusServiceUnavailable || !bytes.Contains(blockedRaw, []byte(`"code":"checkout_not_configured"`)) {
		t.Fatalf("new checkout was not blocked after emission pause: status=%d body=%s", status, blockedRaw)
	}

	pool, err := pgxpool.New(context.Background(), os.Getenv("BILLMESH_E2E_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var paymentID string
	var amount int64
	var currency string
	if err := pool.QueryRow(context.Background(), `SELECT p.id::text,p.amount_minor,p.currency
		FROM billmesh.payments p JOIN billmesh.checkout_sessions cs ON cs.payment_id=p.id
		WHERE cs.credit_pack_purchase_id=$1`, evidence.PurchaseID).Scan(&paymentID, &amount, &currency); err != nil {
		t.Fatal(err)
	}
	providerPaymentID := testkit.Unique("pay_emission_pause")
	addEmissionPauseProviderPayment(t, h, map[string]any{
		"id": providerPaymentID, "order_id": launch.Config.OrderID, "status": "captured", "amount": amount, "currency": currency,
	})
	if _, err := pool.Exec(context.Background(), `UPDATE billmesh.payments SET created_at=now()-interval '1 hour',
		last_reconciled_at=now()-interval '1 hour',reconciliation_next_attempt_at=now(),reconciliation_outcome=NULL WHERE id=$1`, paymentID); err != nil {
		t.Fatal(err)
	}
	waitForEmissionPauseState(t, func() bool {
		var paymentStatus, outcome, storedProviderPayment, purchaseStatus, sessionState string
		err := pool.QueryRow(context.Background(), `SELECT p.status,COALESCE(p.reconciliation_outcome,''),
			COALESCE(p.provider_payment_id,''),cp.status,cs.state
			FROM billmesh.payments p JOIN billmesh.checkout_sessions cs ON cs.payment_id=p.id
			JOIN billmesh.credit_pack_purchases cp ON cp.id=cs.credit_pack_purchase_id WHERE p.id=$1`, paymentID).
			Scan(&paymentStatus, &outcome, &storedProviderPayment, &purchaseStatus, &sessionState)
		return err == nil && paymentStatus == "captured" && outcome == "recovered" && storedProviderPayment == providerPaymentID &&
			purchaseStatus == "completed" && sessionState == "completed"
	})

	pollRaw := h.RequireStatus(t, http.StatusOK, http.MethodGet, "/v1/credit-pack-purchases/"+evidence.PurchaseID, nil, applicationToken)
	if !bytes.Contains(pollRaw, []byte(`"status":"completed"`)) {
		t.Fatalf("polling did not expose authoritative completion: %s", pollRaw)
	}
	lookupPath := "/v1/admin/payments/lookup?payment_id=" + url.QueryEscape(paymentID)
	lookupRaw := h.RequireStatus(t, http.StatusOK, http.MethodGet, lookupPath, nil, applicationToken)
	for _, reference := range []string{paymentID, launch.Config.OrderID, providerPaymentID} {
		if !bytes.Contains(lookupRaw, []byte(reference)) {
			t.Fatalf("support lookup lacks %s: %s", reference, lookupRaw)
		}
	}

	refundID := testkit.Unique("rfnd_emission_pause")
	refund := testkit.RazorpayRefundProcessed(testkit.Unique("evt_emission_pause_refund"), providerPaymentID, refundID, amount, currency)
	if status := h.RazorpayWebhook(t, "/v1/providers/razorpay/webhook", refund, "test-webhook-secret"); status != http.StatusNoContent {
		t.Fatalf("refund webhook returned %d after emission pause", status)
	}
	waitForEmissionPauseState(t, func() bool {
		var paymentStatus string
		var refundCount int
		return pool.QueryRow(context.Background(), `SELECT p.status,
			(SELECT count(*) FROM billmesh.refunds r WHERE r.payment_id=p.id AND r.provider_refund_id=$2)
			FROM billmesh.payments p WHERE p.id=$1`, paymentID, refundID).Scan(&paymentStatus, &refundCount) == nil &&
			paymentStatus == "refunded" && refundCount == 1
	})

	var sessions int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM billmesh.checkout_sessions`).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if sessions != 1 {
		t.Fatalf("emission pause created another session: count=%d", sessions)
	}
}

func readEmissionPauseEvidence(t *testing.T) emissionPauseEvidence {
	t.Helper()
	path := os.Getenv("HOSTED_CHECKOUT_ROLLBACK_EVIDENCE")
	if path == "" {
		t.Fatal("HOSTED_CHECKOUT_ROLLBACK_EVIDENCE is required")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var evidence emissionPauseEvidence
	if err := json.Unmarshal(raw, &evidence); err != nil {
		t.Fatal(err)
	}
	if evidence.Organization == "" || evidence.CreditPackID == "" || evidence.PurchaseID == "" || evidence.CheckoutToken == "" || evidence.CheckoutHost == "" {
		t.Fatal("emission-pause evidence is incomplete")
	}
	return evidence
}

func addEmissionPauseProviderPayment(t *testing.T, h *testkit.HTTP, payment map[string]any) {
	t.Helper()
	raw, err := json.Marshal(payment)
	if err != nil {
		t.Fatal(err)
	}
	response, err := h.Client.Post(h.MockURL+"/test/razorpay/payments", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(response.Body)
		t.Fatalf("add Razorpay payment returned %d: %s", response.StatusCode, body)
	}
}

func waitForEmissionPauseState(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("emission-pause drain condition was not reached")
}
