package app

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tociva/billmesh/internal/checkout"
)

func configuredCheckoutWebAPI(t *testing.T) (*API, http.Handler, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	api := NewAPI(nil, nil, slog.New(slog.NewTextHandler(&logs, nil)))
	api.hostedCheckout = &hostedCheckoutRuntime{tokens: checkout.NewTokenManager()}
	if err := api.ConfigureCheckoutWeb(CheckoutWebConfig{
		APIHost: "api.billme.sh", ReleaseID: "revision-1",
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

	page := checkoutRequest(handler, http.MethodGet, "checkout.billme.sh", "/return-unavailable")
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "Secure checkout") ||
		!strings.Contains(page.Body.String(), "/assets/checkout.css") {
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
	asset := checkoutRequest(handler, http.MethodGet, "checkout.billme.sh", "/assets/checkout-launch.js")
	if asset.Code != http.StatusOK || !strings.Contains(asset.Body.String(), `request(endpoints.launch, "POST")`) {
		t.Fatalf("embedded checkout asset status=%d body=%s", asset.Code, asset.Body.String())
	}

	configResponse := checkoutRequest(handler, http.MethodGet, "checkout.billme.sh", "/config/config.json")
	var config map[string]any
	if err := json.Unmarshal(configResponse.Body.Bytes(), &config); err != nil {
		t.Fatal(err)
	}
	if config["apiBaseUrl"] != nil || config["releaseId"] != "revision-1" {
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
	raw := "v1.AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	response := checkoutRequest(handler, http.MethodGet, "checkout.billme.sh", "/session/"+raw)
	if response.Code != http.StatusNotFound {
		t.Fatalf("checkout page status=%d", response.Code)
	}
	if strings.Contains(logs.String(), raw) || !strings.Contains(logs.String(), "/session/[redacted]") {
		t.Fatalf("checkout request log was not safely redacted: %s", logs.String())
	}
}

func TestCheckoutWebConfigurationDoesNotRequireOneGlobalCheckoutHost(t *testing.T) {
	api := NewAPI(nil, nil, nil)
	api.hostedCheckout = &hostedCheckoutRuntime{tokens: checkout.NewTokenManager()}
	err := api.ConfigureCheckoutWeb(CheckoutWebConfig{
		APIHost: "api.billme.sh", ReleaseID: "revision-1",
	})
	if err != nil {
		t.Fatalf("catalogue-specific checkout hosts should not require global configuration: %v", err)
	}
}

func TestEmbeddedCheckoutAssetsPreserveMinimalBrowserContract(t *testing.T) {
	scripts := map[string][]string{
		"checkout-brand.js":      {"--checkout-accent", "--checkout-accent-foreground", "merchant-logo"},
		"checkout-common.js":     {"/v1/hosted-checkout/session/launch", "Authorization: `Checkout ${token}`", "requires_payment", "completed", "failed", "cancelled", "expired", "watchTerminalState"},
		"checkout-launch.js":     {"https://checkout.razorpay.com/v1/checkout.js", "payment.failed", "dataset.autoLaunch", "showFallback", "watchForServerCompletion"},
		"checkout-processing.js": {"Waiting for secure server confirmation", "watchTerminalState", "terminal.page", "return-link", "returnLink.hidden = busy"},
		"checkout-result.js":     {"dataset.autoReturn", "window.location.replace", "Returning in"},
	}
	for filename, requiredValues := range scripts {
		javascript, err := checkoutWebAssets.ReadFile("checkoutui/static/" + filename)
		if err != nil {
			t.Fatal(err)
		}
		script := string(javascript)
		for _, required := range requiredValues {
			if !strings.Contains(script, required) {
				t.Fatalf("embedded %s omitted %q", filename, required)
			}
		}
		for _, prohibited := range []string{"localStorage", "sessionStorage", "indexedDB", "document.cookie", "innerHTML"} {
			if strings.Contains(script, prohibited) {
				t.Fatalf("embedded %s uses prohibited browser storage or HTML API %q", filename, prohibited)
			}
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

func TestCheckoutProcessingTemplateProvidesReturnAction(t *testing.T) {
	var rendered bytes.Buffer
	returnURL := "https://app.example/billing/return?checkout_result=success&amp;resource=resource-1"
	if err := checkoutWebTemplates.ExecuteTemplate(&rendered, "checkout-processing.html", checkoutWebTemplateData{
		ReleaseID: "revision-1",
		ReturnURL: "https://app.example/billing/return?checkout_result=success&resource=resource-1",
	}); err != nil {
		t.Fatal(err)
	}
	body := rendered.String()
	for _, required := range []string{
		`id="retry-button" class="primary"`,
		`id="return-link" class="button-link secondary"`,
		`href="` + returnURL + `"`,
		`hidden>Return to application</a>`,
		"You can safely return to the application if confirmation takes longer than expected.",
	} {
		if !strings.Contains(body, required) {
			t.Errorf("processing checkout omitted %q: %s", required, body)
		}
	}
}

func TestCheckoutPageRoutingUsesAuthoritativeState(t *testing.T) {
	tests := []struct {
		state, requested, want string
	}{
		{state: "open", requested: "success", want: "launch"},
		{state: "launched", requested: "launch", want: "launch"},
		{state: "launched", requested: "processing", want: "processing"},
		{state: "processing", requested: "launch", want: "processing"},
		{state: "completed", requested: "failure", want: "success"},
		{state: "failed", requested: "success", want: "failure"},
		{state: "cancelled", requested: "launch", want: "failure"},
		{state: "expired", requested: "processing", want: "failure"},
	}
	for _, test := range tests {
		if got := canonicalCheckoutPage(test.state, test.requested); got != test.want {
			t.Errorf("state=%s requested=%s page=%s, want %s", test.state, test.requested, got, test.want)
		}
	}
}

func TestCheckoutPagePathKeepsEntryURLStable(t *testing.T) {
	token := "v1.AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	for path, wantPage := range map[string]string{
		"/session/" + token:                 "launch",
		"/session/" + token + "/processing": "processing",
		"/session/" + token + "/success":    "success",
		"/session/" + token + "/failure":    "failure",
	} {
		gotToken, gotPage, ok := checkoutPagePath(path)
		if !ok || gotToken != token || gotPage != wantPage {
			t.Errorf("path=%s token=%q page=%q ok=%v", path, gotToken, gotPage, ok)
		}
	}
}
