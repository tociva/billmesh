package app

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func configuredCheckoutWebAPI(t *testing.T) (*API, http.Handler, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	api := NewAPI(nil, nil, slog.New(slog.NewTextHandler(&logs, nil)))
	api.hostedCheckout = &hostedCheckoutRuntime{baseURL: "https://checkout.billme.sh", serveUI: true}
	if err := api.ConfigureCheckoutWeb(CheckoutWebConfig{
		APIHost: "api.billme.sh", CheckoutHost: "checkout.billme.sh",
		AssetOrigin: "https://assets.billme.sh", ReleaseID: "revision-1",
	}); err != nil {
		t.Fatal(err)
	}
	return api, api.Handler(), &logs
}

func checkoutRequest(handler http.Handler, method, host, path string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, "https://"+host+path, nil)
	request.Host = host
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestCheckoutWebHostRoutingAndRuntimeConfiguration(t *testing.T) {
	_, handler, _ := configuredCheckoutWebAPI(t)

	page := checkoutRequest(handler, http.MethodGet, "checkout.billme.sh", "/session/v1.secret.handle")
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "Billmesh secure checkout") ||
		!strings.Contains(page.Body.String(), "/assets/checkout.js") {
		t.Fatalf("checkout page status=%d body=%s", page.Code, page.Body.String())
	}
	for _, header := range []string{"Content-Security-Policy", "Referrer-Policy", "X-Frame-Options", "Cross-Origin-Opener-Policy"} {
		if page.Header().Get(header) == "" {
			t.Fatalf("checkout response is missing %s", header)
		}
	}
	if page.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("checkout cache policy=%q", page.Header().Get("Cache-Control"))
	}
	asset := checkoutRequest(handler, http.MethodGet, "checkout.billme.sh", "/assets/checkout.js")
	if asset.Code != http.StatusOK || !strings.Contains(asset.Body.String(), "hosted-checkout/session/launch") {
		t.Fatalf("embedded checkout asset status=%d body=%s", asset.Code, asset.Body.String())
	}

	configResponse := checkoutRequest(handler, http.MethodGet, "checkout.billme.sh", "/config/config.json")
	var config map[string]any
	if err := json.Unmarshal(configResponse.Body.Bytes(), &config); err != nil {
		t.Fatal(err)
	}
	if config["apiBaseUrl"] != "https://checkout.billme.sh" || config["releaseId"] != "revision-1" {
		t.Fatalf("unexpected checkout config: %#v", config)
	}

	if response := checkoutRequest(handler, http.MethodGet, "checkout.billme.sh", "/v1/public/catalog"); response.Code != http.StatusNotFound {
		t.Fatalf("checkout host exposed public API: %d", response.Code)
	}
	if response := checkoutRequest(handler, http.MethodGet, "checkout.billme.sh", "/v1/hosted-checkout/session"); response.Code != http.StatusUnauthorized {
		t.Fatalf("checkout session endpoint status=%d", response.Code)
	}
	if response := checkoutRequest(handler, http.MethodGet, "api.billme.sh", "/session/token"); response.Code != http.StatusNotFound {
		t.Fatalf("API host exposed checkout SPA: %d", response.Code)
	}
	if response := checkoutRequest(handler, http.MethodGet, "unknown.billme.sh", "/"); response.Code != http.StatusMisdirectedRequest {
		t.Fatalf("unknown host status=%d", response.Code)
	}
	if response := checkoutRequest(handler, http.MethodGet, "checkout.billme.sh", "/healthz"); response.Code != http.StatusMisdirectedRequest {
		t.Fatalf("checkout public host exposed internal probe: %d", response.Code)
	}
	if response := checkoutRequest(handler, http.MethodGet, "127.0.0.1:8080", "/healthz"); response.Code != http.StatusOK {
		t.Fatalf("probe status=%d", response.Code)
	}
}

func TestCheckoutWebRequestLogRedactsBearerPath(t *testing.T) {
	_, handler, logs := configuredCheckoutWebAPI(t)
	raw := "v1.AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA.BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
	response := checkoutRequest(handler, http.MethodGet, "checkout.billme.sh", "/session/"+raw)
	if response.Code != http.StatusOK {
		t.Fatalf("checkout page status=%d", response.Code)
	}
	if strings.Contains(logs.String(), raw) || !strings.Contains(logs.String(), "/session/[redacted]") {
		t.Fatalf("checkout request log was not safely redacted: %s", logs.String())
	}
}

func TestCheckoutWebConfigurationRejectsSharedPublicHost(t *testing.T) {
	api := NewAPI(nil, nil, nil)
	api.hostedCheckout = &hostedCheckoutRuntime{baseURL: "https://checkout.billme.sh", serveUI: true}
	err := api.ConfigureCheckoutWeb(CheckoutWebConfig{
		APIHost: "checkout.billme.sh", CheckoutHost: "checkout.billme.sh",
		AssetOrigin: "https://assets.billme.sh", ReleaseID: "revision-1",
	})
	if err == nil || !strings.Contains(err.Error(), "must be different") {
		t.Fatalf("shared public host should be rejected, got %v", err)
	}
}

func TestEmbeddedCheckoutAssetsPreserveMinimalBrowserContract(t *testing.T) {
	javascript, err := checkoutWebAssets.ReadFile("checkoutui/static/checkout.js")
	if err != nil {
		t.Fatal(err)
	}
	script := string(javascript)
	for _, required := range []string{
		"requires_payment", "launching", "processing", "completed", "failed", "cancelled", "expired", "offline",
		"/v1/hosted-checkout/session/launch", "Authorization: `Checkout ${token}`",
		"https://checkout.razorpay.com/v1/checkout.js", "payment.failed", "window.location.assign",
	} {
		if !strings.Contains(script, required) {
			t.Fatalf("embedded checkout JavaScript omitted %q", required)
		}
	}
	for _, prohibited := range []string{"localStorage", "sessionStorage", "indexedDB", "document.cookie", "innerHTML"} {
		if strings.Contains(script, prohibited) {
			t.Fatalf("embedded checkout JavaScript uses prohibited browser storage or HTML API %q", prohibited)
		}
	}

	stylesheet, err := checkoutWebAssets.ReadFile("checkoutui/static/checkout.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(stylesheet)
	for _, required := range []string{"@media (max-width: 30rem)", "prefers-reduced-motion", "forced-colors", ":focus-visible", "overflow-wrap: anywhere"} {
		if !strings.Contains(css, required) {
			t.Fatalf("embedded checkout CSS omitted %q", required)
		}
	}
}
