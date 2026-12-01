package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tociva/billmesh/internal/auth"
	"github.com/tociva/billmesh/internal/config"
)

func TestHostedCheckoutConfigurationRequiresProvider(t *testing.T) {
	api := NewAPI(nil, nil, nil)
	err := api.ConfigureHostedCheckout(config.HostedCheckoutConfig{
		Enabled: true, BaseURL: "https://checkout.billme.sh", TokenKey: make([]byte, 32),
	})
	if err == nil {
		t.Fatal("hosted checkout was enabled without a configured provider")
	}
}

func TestIssuedHostedCheckoutIsOpaqueAndProviderNeutral(t *testing.T) {
	api := NewAPI(nil, nil, nil)
	api.ConfigureRazorpay(config.RazorpayConfig{
		Enabled: true, Environment: "development", BaseURL: "https://api.razorpay.com",
		KeyID: "rzp_test_billmesh", KeySecret: "provider-secret", WebhookSecret: "webhook-secret", AccountID: "acc_billmesh",
	})
	if err := api.ConfigureHostedCheckout(config.HostedCheckoutConfig{
		Enabled: true, BaseURL: "https://checkout.billme.sh", TokenKey: make([]byte, 32),
		ReturnURLs: []config.HostedCheckoutReturnURLConfig{{
			Application: "daybook", Environment: "test",
			URLs: []string{"https://app.example/success", "https://app.example/cancel"},
		}},
	}); err != nil {
		t.Fatal(err)
	}

	expiresAt := time.Now().UTC().Add(30 * time.Minute)
	issued, err := api.issueHostedSession(&auth.Claims{App: "daybook", Environment: "test"}, uuid.New(), expiresAt,
		"https://app.example/success", "https://app.example/cancel")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(issued.checkout.URL, "https://checkout.billme.sh/session/v1.") || !issued.checkout.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("hosted checkout = %+v", issued.checkout)
	}
	raw, err := json.Marshal(issued.checkout)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"razorpay", "provider", "order_id", "public_key", "session_id"} {
		if strings.Contains(strings.ToLower(string(raw)), forbidden) {
			t.Fatalf("application checkout contract exposed %q: %s", forbidden, raw)
		}
	}
}

func TestHostedCheckoutReturnURLsAreExactAndRevalidated(t *testing.T) {
	api := NewAPI(nil, nil, nil)
	api.ConfigureRazorpay(config.RazorpayConfig{
		Enabled: true, Environment: "development", BaseURL: "https://api.razorpay.com",
		KeyID: "rzp_test_billmesh", KeySecret: "provider-secret", WebhookSecret: "webhook-secret", AccountID: "acc_billmesh",
	})
	if err := api.ConfigureHostedCheckout(config.HostedCheckoutConfig{
		Enabled: true, BaseURL: "https://checkout.billme.sh", TokenKey: make([]byte, 32),
		ReturnURLs: []config.HostedCheckoutReturnURLConfig{{
			Application: "daybook", Environment: "production",
			URLs: []string{"https://app.daybook.cloud/app/management/subscription/payment-success"},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	allowed := "https://app.daybook.cloud/app/management/subscription/payment-success"
	claims := &auth.Claims{App: "daybook", Environment: "production"}
	if _, err := api.issueHostedSession(claims, uuid.New(), time.Now().Add(time.Minute), allowed, allowed); err != nil {
		t.Fatalf("registered return URL rejected: %v", err)
	}
	for _, rejected := range []struct{ app, environment, url string }{
		{app: "daybook", environment: "production", url: "https://app.daybook.cloud/other"},
		{app: "daybook", environment: "staging", url: allowed},
		{app: "other", environment: "production", url: allowed},
	} {
		if _, err := api.issueHostedSession(&auth.Claims{App: rejected.app, Environment: rejected.environment}, uuid.New(), time.Now().Add(time.Minute), rejected.url, rejected.url); err == nil {
			t.Fatalf("unregistered return URL accepted: %+v", rejected)
		}
	}

	row := hostedCheckoutSessionRow{
		application: "daybook", environment: "production", state: "open",
		expiresAt: time.Now().Add(time.Minute), successURL: "https://app.daybook.cloud/removed",
		cancelURL: allowed, branding: []byte(`{}`),
	}
	view, err := api.hostedCheckoutSessionView(row)
	if err != nil {
		t.Fatal(err)
	}
	if view.SuccessURL != "https://checkout.billme.sh/return-unavailable" || view.CancelURL != allowed {
		t.Fatalf("revalidated return URLs = %+v", view)
	}
}

func TestCheckoutAuthorizationParserIsStrict(t *testing.T) {
	for _, candidate := range []struct {
		name   string
		header []string
		ok     bool
	}{
		{name: "valid", header: []string{"Checkout v1.handle.mac"}, ok: true},
		{name: "wrong scheme", header: []string{"Bearer v1.handle.mac"}},
		{name: "missing value", header: []string{"Checkout "}},
		{name: "embedded space", header: []string{"Checkout v1.handle. mac"}},
		{name: "duplicate", header: []string{"Checkout first", "Checkout second"}},
	} {
		t.Run(candidate.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/v1/hosted-checkout/session", nil)
			for _, value := range candidate.header {
				request.Header.Add("Authorization", value)
			}
			_, ok := checkoutBearer(request)
			if ok != candidate.ok {
				t.Fatalf("checkoutBearer() ok = %t, want %t", ok, candidate.ok)
			}
		})
	}
}
