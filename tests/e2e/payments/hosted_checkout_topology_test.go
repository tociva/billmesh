//go:build e2e

package payments_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tociva/billmesh/tests/testkit"
)

func TestHostedCheckoutRunsInRealHTTPTopology(t *testing.T) {
	h := testkit.NewHTTP(t)
	checkoutWeb := requiredTopologyURL(t, "HOSTED_CHECKOUT_WEB_URL")
	consumerWeb := requiredTopologyURL(t, "CONSUMER_RETURN_WEB_URL")

	assertTopologyResource(t, checkoutWeb+"/health.json", "application/json", `"status"`)
	configRaw, configHeaders := readTopologyResource(t, checkoutWeb+"/config/config.json")
	var runtimeConfig struct {
		ReleaseID string `json:"releaseId"`
	}
	if err := json.Unmarshal(configRaw, &runtimeConfig); err != nil {
		t.Fatalf("decode checkout runtime configuration: %v", err)
	}
	if runtimeConfig.ReleaseID == "" || strings.Contains(string(configRaw), "apiBaseUrl") {
		t.Fatalf("checkout web app must use its catalogue-specific same origin: %s", configRaw)
	}
	if configHeaders.Get("Cache-Control") != "no-store" {
		t.Fatalf("checkout runtime configuration is cacheable: %q", configHeaders.Get("Cache-Control"))
	}

	org := testkit.Unique("hosted-topology")
	token := h.IssueToken(t, org, "daybook", []string{"billing:read", "billing:write"}, nil)
	h.RequireStatus(t, http.StatusCreated, http.MethodPost, "/v1/accounts", map[string]any{
		"name": "Hosted Topology", "external_ref": testkit.Unique("hosted-topology"),
	}, token)
	packID := testkit.FixtureCreditPack(t, h, "daybook", 500, token)
	raw := h.RequireStatusWithHeaders(t, http.StatusCreated, http.MethodPost, "/v1/credit-pack-purchases", map[string]any{
		"credit_pack_id": packID,
		"success_url":    "https://app.daybook.test/billing/success",
		"cancel_url":     "https://app.daybook.test/billing/cancel",
	}, token, http.Header{"Idempotency-Key": []string{testkit.Unique("hosted-topology")}})
	purchase := testkit.Decode[hostedCreditPackPurchaseResponse](t, raw)
	if purchase.Checkout == nil {
		t.Fatalf("hosted checkout response omitted redirect: %s", raw)
	}
	publicCheckout, err := url.Parse(purchase.Checkout.URL)
	if err != nil {
		t.Fatal(err)
	}
	pageRaw, pageHeaders := readTopologyResourceWithHost(t, checkoutWeb+publicCheckout.EscapedPath(), publicCheckout.Host)
	page := string(pageRaw)
	if !strings.Contains(page, "Secure checkout · Daybook") || !strings.Contains(page, "/assets/checkout-launch.js") ||
		strings.Contains(page, "Billmesh secure checkout") || strings.Contains(page, "billmesh-checkout-root") {
		t.Fatalf("checkout route did not serve the embedded Go checkout page: %s", pageRaw)
	}
	for name, want := range map[string]string{
		"Cache-Control":          "no-store",
		"Referrer-Policy":        "no-referrer",
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
	} {
		if got := pageHeaders.Get(name); got != want {
			t.Fatalf("checkout response header %s=%q, want %q", name, got, want)
		}
	}
	if !strings.Contains(pageHeaders.Get("Content-Security-Policy"), "connect-src 'self'") {
		t.Fatalf("checkout CSP does not allow its same-origin Billmesh API")
	}

	for _, result := range []string{"success", "cancel"} {
		body, headers := readTopologyResource(t, consumerWeb+"/billing/"+result)
		if !strings.Contains(string(body), `data-checkout-result="`+result+`"`) ||
			!strings.Contains(string(body), `data-authority="billmesh-poll"`) {
			t.Fatalf("consumer %s return page does not retain Billmesh polling authority: %s", result, body)
		}
		if headers.Get("Cache-Control") != "no-store" {
			t.Fatalf("consumer %s return page is cacheable", result)
		}
	}
}

func requiredTopologyURL(t *testing.T, name string) string {
	t.Helper()
	value := strings.TrimRight(os.Getenv(name), "/")
	if value == "" {
		t.Fatalf("%s is required", name)
	}
	return value
}

func assertTopologyResource(t *testing.T, target, contentType, contains string) {
	t.Helper()
	body, headers := readTopologyResource(t, target)
	if !strings.Contains(headers.Get("Content-Type"), contentType) || !strings.Contains(string(body), contains) {
		t.Fatalf("unexpected topology resource %s: headers=%v body=%s", target, headers, body)
	}
}

func readTopologyResource(t *testing.T, target string) ([]byte, http.Header) {
	return readTopologyResourceWithHost(t, target, "")
}

func readTopologyResourceWithHost(t *testing.T, target, host string) ([]byte, http.Header) {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	request, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		t.Fatalf("prepare GET %s: %v", target, err)
	}
	if host != "" {
		request.Host = host
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status=%d body=%s", target, response.StatusCode, body)
	}
	return body, response.Header
}
