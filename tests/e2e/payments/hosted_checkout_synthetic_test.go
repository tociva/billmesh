//go:build synthetic

package payments_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tociva/billmesh/internal/products"
	"github.com/tociva/billmesh/tests/testkit"
)

type syntheticCheckoutResponse struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Checkout *struct {
		Presentation string `json:"presentation"`
		URL          string `json:"url"`
	} `json:"checkout"`
}

func TestInternalSyntheticHostedCheckoutRollout(t *testing.T) {
	h := testkit.NewHTTP(t)
	admin := h.IssueToken(t, testkit.Unique("synthetic-admin"), "daybook", testkit.AllPermissions(), nil)
	policy := products.DefaultBillingPolicy()
	policy.Checkout.Presentation = "redirect"
	policy.Checkout.AllowedRedirectOrigins = []string{"https://synthetic.billme.sh"}
	productRaw := h.RequireStatus(t, http.StatusCreated, http.MethodPost, "/v1/admin/products", map[string]any{
		"slug": "billmesh-synthetic", "name": "Billmesh Synthetic", "description": "Internal hosted checkout canary",
		"billing_policy": policy,
	}, admin)
	product := testkit.Decode[struct {
		ID                       string `json:"id"`
		EntitlementSchemaVersion int64  `json:"entitlement_schema_version"`
	}](t, productRaw)
	planRaw := h.RequireStatus(t, http.StatusCreated, http.MethodPost, "/v1/admin/products/"+product.ID+"/plans", map[string]any{
		"slug": "synthetic-paid", "name": "Synthetic Paid", "price_minor": 100,
		"currency": "INR", "included_credits": 10, "billing_interval": "monthly", "billing_model": "paid",
		"entitlements": map[string]any{}, "entitlement_schema_version": product.EntitlementSchemaVersion,
	}, admin)
	planID := testkit.Decode[struct {
		ID string `json:"id"`
	}](t, planRaw).ID
	packRaw := h.RequireStatus(t, http.StatusCreated, http.MethodPost, "/v1/admin/credit-packs", map[string]any{
		"product_id": product.ID, "slug": "synthetic-pack", "name": "Synthetic Pack",
		"credits": 20, "price_minor": 200, "currency": "INR", "validity_days": 30,
	}, admin)
	packID := testkit.Decode[struct {
		ID string `json:"id"`
	}](t, packRaw).ID

	org := testkit.Unique("synthetic-rollout")
	token := h.IssueToken(t, org, "billmesh-synthetic", []string{"billing:read", "billing:write"}, map[string]any{"environment": "development"})
	h.RequireStatus(t, http.StatusCreated, http.MethodPost, "/v1/accounts", map[string]any{
		"name": "Synthetic Rollout", "external_ref": testkit.Unique("synthetic-rollout"),
	}, token)
	successURL := "https://synthetic.billme.sh/checkout/success"
	cancelURL := "https://synthetic.billme.sh/checkout/cancel"
	h.RequireStatus(t, http.StatusOK, http.MethodPut, "/v1/admin/products/"+product.ID+"/checkout-configurations/development", map[string]any{
		"environment": "development", "base_url": "https://checkout.billme.sh",
		"return_urls": []string{successURL, cancelURL},
	}, admin)

	transitionRaw := h.RequireStatusWithHeaders(t, http.StatusCreated, http.MethodPost, "/v1/subscription-transitions", map[string]any{
		"plan_id": planID, "success_url": successURL, "cancel_url": cancelURL,
	}, token, http.Header{"Idempotency-Key": []string{testkit.Unique("synthetic-subscription")}})
	transition := testkit.Decode[syntheticCheckoutResponse](t, transitionRaw)
	assertSyntheticCheckout(t, h, "subscription transition", transition)

	purchaseRaw := h.RequireStatusWithHeaders(t, http.StatusCreated, http.MethodPost, "/v1/credit-pack-purchases", map[string]any{
		"credit_pack_id": packID, "success_url": successURL, "cancel_url": cancelURL,
	}, token, http.Header{"Idempotency-Key": []string{testkit.Unique("synthetic-credit-pack")}})
	purchase := testkit.Decode[syntheticCheckoutResponse](t, purchaseRaw)
	assertSyntheticCheckout(t, h, "credit-pack purchase", purchase)

	assertOnlySyntheticSessions(t, 2)
	assertOrdinaryApplicationExcluded(t, h)
	assertOnlySyntheticSessions(t, 2)
}

func assertSyntheticCheckout(t *testing.T, h *testkit.HTTP, purpose string, response syntheticCheckoutResponse) {
	t.Helper()
	if response.ID == "" || response.Status != "requires_payment" || response.Checkout == nil ||
		response.Checkout.Presentation != "redirect" || !strings.HasPrefix(response.Checkout.URL, "https://checkout.billme.sh/session/") {
		t.Fatalf("%s did not return provider-neutral hosted checkout: %+v", purpose, response)
	}
	parsed, err := url.Parse(response.Checkout.URL)
	if err != nil {
		t.Fatal(err)
	}
	checkoutToken := strings.TrimPrefix(parsed.Path, "/session/")
	if checkoutToken == "" || checkoutToken == parsed.Path {
		t.Fatalf("%s checkout URL has no opaque token", purpose)
	}
	headers := testkit.HostedCheckoutHeaders(t, response.Checkout.URL)
	h.RequireStatusWithHeaders(t, http.StatusOK, http.MethodGet, "/v1/hosted-checkout/session", nil, "", headers)
	launchRaw := h.RequireStatusWithHeaders(t, http.StatusOK, http.MethodPost, "/v1/hosted-checkout/session/launch", map[string]any{}, "", headers)
	var launch struct {
		Adapter string `json:"adapter"`
		Mode    string `json:"mode"`
		Config  any    `json:"config"`
	}
	if err := json.Unmarshal(launchRaw, &launch); err != nil || launch.Adapter != "razorpay" || launch.Mode != "sdk" || launch.Config == nil {
		t.Fatalf("%s did not launch the selected adapter: %s", purpose, launchRaw)
	}
}

func assertOrdinaryApplicationExcluded(t *testing.T, h *testkit.HTTP) {
	t.Helper()
	org := testkit.Unique("ordinary-excluded")
	token := h.IssueToken(t, org, "daybook", []string{"billing:read", "billing:write"}, map[string]any{"environment": "staging"})
	h.RequireStatus(t, http.StatusCreated, http.MethodPost, "/v1/accounts", map[string]any{
		"name": "Ordinary Excluded", "external_ref": testkit.Unique("ordinary-excluded"),
	}, token)
	packID := testkit.FixtureCreditPack(t, h, "daybook", 500, token)
	status, raw, _ := h.JSONWithHeaders(t, http.MethodPost, "/v1/credit-pack-purchases", map[string]any{
		"credit_pack_id": packID,
		"success_url":    "https://app.daybook.test/billing/success",
		"cancel_url":     "https://app.daybook.test/billing/cancel",
	}, token, http.Header{"Idempotency-Key": []string{testkit.Unique("ordinary-excluded")}})
	if status != http.StatusServiceUnavailable || !strings.Contains(string(raw), `"code":"checkout_not_configured"`) {
		t.Fatalf("ordinary application bypassed the synthetic cohort: status=%d body=%s", status, raw)
	}
}

func assertOnlySyntheticSessions(t *testing.T, want int) {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), os.Getenv("BILLMESH_E2E_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	rows, err := pool.Query(context.Background(), `SELECT application,environment,purpose,state FROM billmesh.checkout_sessions ORDER BY purpose`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	count := 0
	purposes := map[string]bool{}
	for rows.Next() {
		var application, environment, purpose, state string
		if err := rows.Scan(&application, &environment, &purpose, &state); err != nil {
			t.Fatal(err)
		}
		if application != "billmesh-synthetic" || environment != "development" || state != "launched" {
			t.Fatalf("unexpected rollout session: app=%s environment=%s purpose=%s state=%s", application, environment, purpose, state)
		}
		purposes[purpose] = true
		count++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if count != want || !purposes["subscription_transition"] || !purposes["credit_pack_purchase"] {
		t.Fatalf("synthetic sessions=%d purposes=%v, want both paid purposes", count, purposes)
	}
}
