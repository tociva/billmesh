//go:build daybook_all_paid_rollout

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

type allPaidCheckoutResponse struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Checkout *struct {
		Presentation string `json:"presentation"`
		URL          string `json:"url"`
	} `json:"checkout"`
}

func TestDaybookDevelopmentAllPaidRollout(t *testing.T) {
	h := testkit.NewHTTP(t)
	org := testkit.Unique("daybook-all-paid")
	token := h.IssueToken(t, org, "daybook", []string{"billing:read", "billing:write"}, map[string]any{
		"environment": "development", "client_id": "billmesh-global-admin-test",
	})
	h.RequireStatus(t, http.StatusCreated, http.MethodPost, "/v1/accounts", map[string]any{
		"name": "Daybook All Paid", "external_ref": testkit.Unique("daybook-all-paid"),
	}, token)
	planID := testkit.FixturePlan(t, h, "daybook", "paid", token)
	packID := testkit.FixtureCreditPack(t, h, "daybook", 500, token)
	successURL := "https://app.daybook.test/billing/success"
	cancelURL := "https://app.daybook.test/billing/cancel"

	transitionRaw := h.RequireStatusWithHeaders(t, http.StatusCreated, http.MethodPost, "/v1/subscription-transitions", map[string]any{
		"plan_id": planID, "success_url": successURL, "cancel_url": cancelURL,
	}, token, http.Header{"Idempotency-Key": []string{testkit.Unique("all-paid-subscription")}})
	transition := testkit.Decode[allPaidCheckoutResponse](t, transitionRaw)
	launchAllPaidCheckout(t, h, "subscription transition", transition)

	purchaseRaw := h.RequireStatusWithHeaders(t, http.StatusCreated, http.MethodPost, "/v1/credit-pack-purchases", map[string]any{
		"credit_pack_id": packID, "success_url": successURL, "cancel_url": cancelURL,
	}, token, http.Header{"Idempotency-Key": []string{testkit.Unique("all-paid-credit-pack")}})
	purchase := testkit.Decode[allPaidCheckoutResponse](t, purchaseRaw)
	launchAllPaidCheckout(t, h, "credit-pack purchase", purchase)

	assertAllPaidSessions(t)
	assertStagingRemainsOutsideAllPaidCohort(t, h)
}

func launchAllPaidCheckout(t *testing.T, h *testkit.HTTP, purpose string, response allPaidCheckoutResponse) {
	t.Helper()
	if response.ID == "" || response.Status != "requires_payment" || response.Checkout == nil ||
		response.Checkout.Presentation != "redirect" || !strings.HasPrefix(response.Checkout.URL, "https://checkout.billme.sh/session/") {
		t.Fatalf("%s did not return hosted checkout: %+v", purpose, response)
	}
	parsed, err := url.Parse(response.Checkout.URL)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimPrefix(parsed.Path, "/session/")
	if token == "" || token == parsed.Path {
		t.Fatalf("%s checkout URL has no opaque token", purpose)
	}
	headers := http.Header{"Authorization": []string{"Checkout " + token}}
	h.RequireStatusWithHeaders(t, http.StatusOK, http.MethodGet, "/v1/hosted-checkout/session", nil, "", headers)
	launchRaw := h.RequireStatusWithHeaders(t, http.StatusOK, http.MethodPost, "/v1/hosted-checkout/session/launch", map[string]any{}, "", headers)
	var launch struct {
		Adapter string `json:"adapter"`
		Mode    string `json:"mode"`
		Config  any    `json:"config"`
	}
	if err := json.Unmarshal(launchRaw, &launch); err != nil || launch.Adapter != "razorpay" || launch.Mode != "sdk" || launch.Config == nil {
		t.Fatalf("%s launch failed: %s", purpose, launchRaw)
	}
}

func assertAllPaidSessions(t *testing.T) {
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
	purposes := map[string]bool{}
	count := 0
	for rows.Next() {
		var application, environment, purpose, state string
		if err := rows.Scan(&application, &environment, &purpose, &state); err != nil {
			t.Fatal(err)
		}
		if application != "daybook" || environment != "development" || state != "launched" {
			t.Fatalf("unexpected all-paid session: app=%s environment=%s purpose=%s state=%s", application, environment, purpose, state)
		}
		purposes[purpose] = true
		count++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if count != 2 || !purposes["subscription_transition"] || !purposes["credit_pack_purchase"] {
		t.Fatalf("all-paid sessions=%d purposes=%v", count, purposes)
	}
}

func assertStagingRemainsOutsideAllPaidCohort(t *testing.T, h *testkit.HTTP) {
	t.Helper()
	org := testkit.Unique("all-paid-staging-excluded")
	token := h.IssueToken(t, org, "daybook", []string{"billing:read", "billing:write"}, map[string]any{"environment": "staging"})
	h.RequireStatus(t, http.StatusCreated, http.MethodPost, "/v1/accounts", map[string]any{
		"name": "Staging Excluded", "external_ref": testkit.Unique("all-paid-staging-excluded"),
	}, token)
	packID := testkit.FixtureCreditPack(t, h, "daybook", 500, token)
	status, raw, _ := h.JSONWithHeaders(t, http.MethodPost, "/v1/credit-pack-purchases", map[string]any{
		"credit_pack_id": packID,
		"success_url":    "https://app.daybook.test/billing/success",
		"cancel_url":     "https://app.daybook.test/billing/cancel",
	}, token, http.Header{"Idempotency-Key": []string{testkit.Unique("all-paid-staging-excluded")}})
	if status != http.StatusServiceUnavailable || !strings.Contains(string(raw), `"code":"checkout_not_configured"`) {
		t.Fatalf("staging bypassed the development cohort: status=%d body=%s", status, raw)
	}
}
