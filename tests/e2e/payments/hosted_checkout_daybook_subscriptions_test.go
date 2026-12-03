//go:build daybook_subscription_rollout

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

	"github.com/tociva/billmesh/tests/testkit"
)

type daybookSubscriptionCheckoutResponse struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Checkout *struct {
		Presentation string `json:"presentation"`
		URL          string `json:"url"`
	} `json:"checkout"`
}

func TestDaybookDevelopmentSubscriptionOnlyRollout(t *testing.T) {
	h := testkit.NewHTTP(t)
	org := testkit.Unique("daybook-subscription-rollout")
	// The global test profile lets this isolated gate model the development
	// application context without changing the shared production/staging
	// delegation fixtures used by the complete E2E suite.
	token := h.IssueToken(t, org, "daybook", []string{"billing:read", "billing:write"}, map[string]any{
		"environment": "development", "client_id": "billmesh-global-admin-test",
	})
	h.RequireStatus(t, http.StatusCreated, http.MethodPost, "/v1/accounts", map[string]any{
		"name": "Daybook Development Rollout", "external_ref": testkit.Unique("daybook-subscription-rollout"),
	}, token)
	planID := testkit.FixturePlan(t, h, "daybook", "paid", token)
	packID := testkit.FixtureCreditPack(t, h, "daybook", 500, token)
	successURL := "https://app.daybook.test/billing/success"
	cancelURL := "https://app.daybook.test/billing/cancel"

	raw := h.RequireStatusWithHeaders(t, http.StatusCreated, http.MethodPost, "/v1/subscription-transitions", map[string]any{
		"plan_id": planID, "success_url": successURL, "cancel_url": cancelURL,
	}, token, http.Header{"Idempotency-Key": []string{testkit.Unique("daybook-subscription-rollout")}})
	transition := testkit.Decode[daybookSubscriptionCheckoutResponse](t, raw)
	if transition.ID == "" || transition.Status != "requires_payment" || transition.Checkout == nil ||
		transition.Checkout.Presentation != "redirect" || !strings.HasPrefix(transition.Checkout.URL, "https://checkout.billme.sh/session/") {
		t.Fatalf("Daybook subscription did not enter hosted checkout: %s", raw)
	}
	launchDaybookSubscriptionCheckout(t, h, transition.Checkout.URL)

	status, purchaseRaw, _ := h.JSONWithHeaders(t, http.MethodPost, "/v1/credit-pack-purchases", map[string]any{
		"credit_pack_id": packID, "success_url": successURL, "cancel_url": cancelURL,
	}, token, http.Header{"Idempotency-Key": []string{testkit.Unique("daybook-credit-pack-blocked")}})
	if status != http.StatusServiceUnavailable || !strings.Contains(string(purchaseRaw), `"code":"checkout_not_configured"`) {
		t.Fatalf("credit-pack checkout bypassed the subscription-only cohort: status=%d body=%s", status, purchaseRaw)
	}

	assertDaybookSubscriptionOnlySession(t)
}

func launchDaybookSubscriptionCheckout(t *testing.T, h *testkit.HTTP, checkoutURL string) {
	t.Helper()
	parsed, err := url.Parse(checkoutURL)
	if err != nil {
		t.Fatal(err)
	}
	checkoutToken := strings.TrimPrefix(parsed.Path, "/session/")
	if checkoutToken == "" || checkoutToken == parsed.Path {
		t.Fatal("Daybook subscription checkout URL has no opaque token")
	}
	headers := http.Header{"Authorization": []string{"Checkout " + checkoutToken}}
	h.RequireStatusWithHeaders(t, http.StatusOK, http.MethodGet, "/v1/hosted-checkout/session", nil, "", headers)
	launchRaw := h.RequireStatusWithHeaders(t, http.StatusOK, http.MethodPost, "/v1/hosted-checkout/session/launch", map[string]any{}, "", headers)
	var launch struct {
		Adapter string `json:"adapter"`
		Mode    string `json:"mode"`
		Config  any    `json:"config"`
	}
	if err := json.Unmarshal(launchRaw, &launch); err != nil || launch.Adapter != "razorpay" || launch.Mode != "sdk" || launch.Config == nil {
		t.Fatalf("Daybook subscription did not launch the selected adapter: %s", launchRaw)
	}
}

func assertDaybookSubscriptionOnlySession(t *testing.T) {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), os.Getenv("BILLMESH_E2E_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var count int
	var application, environment, purpose, state string
	err = pool.QueryRow(context.Background(), `SELECT count(*) OVER(),application,environment,purpose,state
		FROM billmesh.checkout_sessions`).Scan(&count, &application, &environment, &purpose, &state)
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 || application != "daybook" || environment != "development" || purpose != "subscription_transition" || state != "launched" {
		t.Fatalf("unexpected subscription rollout session: count=%d app=%s environment=%s purpose=%s state=%s",
			count, application, environment, purpose, state)
	}
}
