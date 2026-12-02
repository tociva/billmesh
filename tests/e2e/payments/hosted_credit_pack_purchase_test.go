//go:build e2e

package payments_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tociva/billmesh/tests/testkit"
)

type hostedCreditPackPurchaseResponse struct {
	ID           string `json:"id"`
	CreditPackID string `json:"credit_pack_id"`
	Credits      int64  `json:"credits"`
	Status       string `json:"status"`
	Revision     int64  `json:"revision"`
	Checkout     *struct {
		Presentation string    `json:"presentation"`
		URL          string    `json:"url"`
		ExpiresAt    time.Time `json:"expires_at"`
		SuccessURL   string    `json:"success_url"`
		CancelURL    string    `json:"cancel_url"`
	} `json:"checkout"`
}

func TestHostedCreditPackPurchaseCreationAndPolling(t *testing.T) {
	h := testkit.NewHTTP(t)
	org := testkit.Unique("hosted-credit-pack")
	token := h.IssueToken(t, org, "daybook", []string{"billing:read", "billing:write"}, nil)
	h.RequireStatus(t, http.StatusCreated, http.MethodPost, "/v1/accounts", map[string]any{
		"name": "Hosted Credit Pack", "external_ref": testkit.Unique("hosted-credit-pack"),
	}, token)
	packID := testkit.FixtureCreditPack(t, h, "daybook", 500, token)
	successURL := "https://app.daybook.test/billing/success"
	cancelURL := "https://app.daybook.test/billing/cancel"

	raw := h.RequireStatusWithHeaders(t, http.StatusCreated, http.MethodPost, "/v1/credit-pack-purchases", map[string]any{
		"credit_pack_id": packID,
		"success_url":    successURL,
		"cancel_url":     cancelURL,
	}, token, http.Header{"Idempotency-Key": []string{testkit.Unique("hosted-credit-pack")}})
	created := testkit.Decode[hostedCreditPackPurchaseResponse](t, raw)
	if created.ID == "" || created.CreditPackID != packID || created.Credits != 500 || created.Status != "requires_payment" || created.Revision < 1 {
		t.Fatalf("hosted credit-pack purchase is incomplete: %s", raw)
	}
	if created.Checkout == nil || created.Checkout.Presentation != "redirect" ||
		!strings.HasPrefix(created.Checkout.URL, "https://checkout.billme.sh/session/v1.") ||
		created.Checkout.ExpiresAt.IsZero() || created.Checkout.SuccessURL != successURL || created.Checkout.CancelURL != cancelURL {
		t.Fatalf("hosted checkout contract is invalid: %s", raw)
	}
	for _, forbidden := range []string{"razorpay", "client_config", "order_id", "public_key"} {
		if strings.Contains(strings.ToLower(string(raw)), forbidden) {
			t.Fatalf("provider-specific field %q escaped into hosted checkout: %s", forbidden, raw)
		}
	}

	pollRaw := h.RequireStatus(t, http.StatusOK, http.MethodGet, "/v1/credit-pack-purchases/"+created.ID, nil, token)
	polled := testkit.Decode[hostedCreditPackPurchaseResponse](t, pollRaw)
	if polled.ID != created.ID || polled.Status != "requires_payment" || polled.Revision != created.Revision {
		t.Fatalf("polled purchase does not match creation: %s", pollRaw)
	}
	if polled.Checkout != nil || strings.Contains(string(pollRaw), "/session/v1.") {
		t.Fatalf("polling response re-exposed checkout bearer material: %s", pollRaw)
	}
}
