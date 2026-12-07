//go:build emission_pause_seed

package payments_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tociva/billmesh/tests/testkit"
)

type emissionPauseCheckoutResponse struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Checkout *struct {
		URL string `json:"url"`
	} `json:"checkout"`
}

func TestSeedHostedCheckoutBeforeEmissionPause(t *testing.T) {
	h := testkit.NewHTTP(t)
	organization := testkit.Unique("emission-pause")
	token := h.IssueToken(t, organization, "daybook", []string{"billing:read", "billing:write"}, map[string]any{
		"environment": "development", "client_id": "billmesh-global-admin-test",
	})
	h.RequireStatus(t, http.StatusCreated, http.MethodPost, "/v1/accounts", map[string]any{
		"name": "Emission Pause", "external_ref": testkit.Unique("emission-pause"),
	}, token)
	packID := testkit.FixtureCreditPack(t, h, "daybook", 500, token)
	raw := h.RequireStatusWithHeaders(t, http.StatusCreated, http.MethodPost, "/v1/credit-pack-purchases", map[string]any{
		"credit_pack_id": packID,
		"success_url":    "https://app.daybook.test/billing/success",
		"cancel_url":     "https://app.daybook.test/billing/cancel",
	}, token, http.Header{"Idempotency-Key": []string{testkit.Unique("emission-pause-seed")}})
	created := testkit.Decode[emissionPauseCheckoutResponse](t, raw)
	if created.ID == "" || created.Status != "requires_payment" || created.Checkout == nil {
		t.Fatalf("seed purchase did not return hosted checkout: %s", raw)
	}
	parsed, err := url.Parse(created.Checkout.URL)
	if err != nil {
		t.Fatal(err)
	}
	checkoutToken := strings.TrimPrefix(parsed.Path, "/session/")
	if checkoutToken == "" || checkoutToken == parsed.Path {
		t.Fatal("seed checkout URL has no opaque token")
	}

	pool, err := pgxpool.New(context.Background(), os.Getenv("BILLMESH_E2E_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var state string
	var providerObjectID *string
	if err := pool.QueryRow(context.Background(), `SELECT cs.state,p.provider_object_id
		FROM billmesh.checkout_sessions cs JOIN billmesh.payments p ON p.id=cs.payment_id
		WHERE cs.credit_pack_purchase_id=$1`, created.ID).Scan(&state, &providerObjectID); err != nil {
		t.Fatal(err)
	}
	if state != "open" || providerObjectID == nil || !strings.HasPrefix(*providerObjectID, "order_") {
		t.Fatalf("seed session state=%s provider_object=%v", state, providerObjectID)
	}

	writeEmissionPauseEvidence(t, emissionPauseEvidence{
		Organization: organization, CreditPackID: packID, PurchaseID: created.ID,
		CheckoutToken: checkoutToken, CheckoutHost: parsed.Host,
	})
}

func writeEmissionPauseEvidence(t *testing.T, evidence emissionPauseEvidence) {
	t.Helper()
	path := os.Getenv("HOSTED_CHECKOUT_ROLLBACK_EVIDENCE")
	if path == "" {
		t.Fatal("HOSTED_CHECKOUT_ROLLBACK_EVIDENCE is required")
	}
	raw, err := json.Marshal(evidence)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(temporary, path); err != nil {
		t.Fatal(err)
	}
}
