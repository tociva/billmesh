//go:build hosted_web_rollback_drain

package payments_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tociva/billmesh/tests/testkit"
)

func TestIssuedURLSurvivesUnifiedRuntimeRollback(t *testing.T) {
	evidence := readWebRollbackEvidence(t)
	h := testkit.NewHTTP(t)
	checkoutWeb := strings.TrimRight(os.Getenv("HOSTED_CHECKOUT_WEB_URL"), "/")
	if checkoutWeb == "" {
		t.Fatal("HOSTED_CHECKOUT_WEB_URL is required")
	}
	assertWebRollbackRelease(t, checkoutWeb, "previous", evidence.CheckoutPath, evidence.CheckoutOrigin)
	checkoutHeaders := http.Header{
		"Authorization": []string{"Checkout " + evidence.CheckoutToken},
		"Host":          []string{strings.TrimPrefix(evidence.CheckoutOrigin, "https://")},
	}
	sessionRaw := h.RequireStatusWithHeaders(t, http.StatusOK, http.MethodGet, "/v1/hosted-checkout/session", nil, "", checkoutHeaders)
	if !bytes.Contains(sessionRaw, []byte(`"state":"requires_payment"`)) {
		t.Fatalf("issued token lost its authoritative state after web rollback: %s", sessionRaw)
	}
	launchRaw := h.RequireStatusWithHeaders(t, http.StatusOK, http.MethodPost, "/v1/hosted-checkout/session/launch", map[string]any{}, "", checkoutHeaders)
	var launch struct {
		Adapter string `json:"adapter"`
		Mode    string `json:"mode"`
		Config  struct {
			OrderID string `json:"order_id"`
		} `json:"config"`
	}
	if err := json.Unmarshal(launchRaw, &launch); err != nil || launch.Adapter != "razorpay" || launch.Mode != "sdk" ||
		!strings.HasPrefix(launch.Config.OrderID, "order_") {
		t.Fatalf("issued session did not launch after web rollback: %s", launchRaw)
	}

	applicationToken := h.IssueToken(t, evidence.Organization, "daybook", []string{"billing:read", "billing:write"}, map[string]any{
		"environment": "development", "client_id": "billmesh-global-admin-test",
	})
	pollRaw := h.RequireStatus(t, http.StatusOK, http.MethodGet, "/v1/credit-pack-purchases/"+evidence.PurchaseID, nil, applicationToken)
	if !bytes.Contains(pollRaw, []byte(`"status":"requires_payment"`)) {
		t.Fatalf("consumer polling broke after hosted web rollback: %s", pollRaw)
	}

	pool, err := pgxpool.New(context.Background(), os.Getenv("BILLMESH_E2E_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var state string
	var sessions int
	if err := pool.QueryRow(context.Background(), `SELECT state,(SELECT count(*) FROM billmesh.checkout_sessions)
		FROM billmesh.checkout_sessions WHERE credit_pack_purchase_id=$1`, evidence.PurchaseID).Scan(&state, &sessions); err != nil {
		t.Fatal(err)
	}
	if state != "launched" || sessions != 1 {
		t.Fatalf("post-rollback session state=%s count=%d", state, sessions)
	}
}
