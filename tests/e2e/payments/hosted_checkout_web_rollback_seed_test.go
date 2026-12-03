//go:build hosted_web_rollback_seed

package payments_test

import (
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/tociva/billmesh/tests/testkit"
)

type webRollbackCheckoutResponse struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Checkout *struct {
		URL string `json:"url"`
	} `json:"checkout"`
}

func TestSeedIssuedURLBeforeHostedWebRollback(t *testing.T) {
	h := testkit.NewHTTP(t)
	checkoutWeb := strings.TrimRight(os.Getenv("HOSTED_CHECKOUT_WEB_URL"), "/")
	if checkoutWeb == "" {
		t.Fatal("HOSTED_CHECKOUT_WEB_URL is required")
	}
	organization := testkit.Unique("web-rollback")
	applicationToken := h.IssueToken(t, organization, "daybook", []string{"billing:read", "billing:write"}, map[string]any{
		"environment": "development", "client_id": "billmesh-global-admin-test",
	})
	h.RequireStatus(t, http.StatusCreated, http.MethodPost, "/v1/accounts", map[string]any{
		"name": "Hosted Web Rollback", "external_ref": testkit.Unique("web-rollback"),
	}, applicationToken)
	packID := testkit.FixtureCreditPack(t, h, "daybook", 500, applicationToken)
	raw := h.RequireStatusWithHeaders(t, http.StatusCreated, http.MethodPost, "/v1/credit-pack-purchases", map[string]any{
		"credit_pack_id": packID,
		"success_url":    "https://app.daybook.test/billing/success",
		"cancel_url":     "https://app.daybook.test/billing/cancel",
	}, applicationToken, http.Header{"Idempotency-Key": []string{testkit.Unique("web-rollback")}})
	created := testkit.Decode[webRollbackCheckoutResponse](t, raw)
	if created.ID == "" || created.Status != "requires_payment" || created.Checkout == nil {
		t.Fatalf("issued checkout is incomplete: %s", raw)
	}
	parsed, err := url.Parse(created.Checkout.URL)
	if err != nil {
		t.Fatal(err)
	}
	checkoutToken := strings.TrimPrefix(parsed.Path, "/session/")
	if checkoutToken == "" || checkoutToken == parsed.Path {
		t.Fatal("issued checkout URL has no opaque token")
	}
	checkoutOrigin := parsed.Scheme + "://" + parsed.Host
	assertWebRollbackRelease(t, checkoutWeb, "candidate", parsed.EscapedPath(), checkoutOrigin)
	h.RequireStatusWithHeaders(t, http.StatusOK, http.MethodGet, "/v1/hosted-checkout/session", nil, "",
		http.Header{"Authorization": []string{"Checkout " + checkoutToken}})
	writeWebRollbackEvidence(t, webRollbackEvidence{
		Organization: organization, PurchaseID: created.ID, CheckoutOrigin: checkoutOrigin,
		CheckoutPath: parsed.EscapedPath(), CheckoutToken: checkoutToken,
	})
}
