package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tociva/billmesh/internal/auth"
	"github.com/tociva/billmesh/internal/checkout"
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

func TestHostedCheckoutRolloutCanPauseCreationWithoutDisablingExistingUI(t *testing.T) {
	api := NewAPI(nil, nil, nil)
	api.ConfigureRazorpay(config.RazorpayConfig{
		Enabled: true, Environment: "development", BaseURL: "https://api.razorpay.com",
		KeyID: "rzp_test_billmesh", KeySecret: "provider-secret", WebhookSecret: "webhook-secret", AccountID: "acc_billmesh",
	})
	err := api.ConfigureHostedCheckout(config.HostedCheckoutConfig{
		Enabled: true, BaseURL: "https://checkout.billme.sh", TokenKey: make([]byte, 32),
		ReturnURLs: []config.HostedCheckoutReturnURLConfig{{
			Application: "daybook", Environment: "test", URLs: []string{"https://app.example/return"},
		}},
		Rollout: &config.HostedCheckoutRolloutConfig{
			EmitResponses: false, ServeUI: true,
			GenericOrchestration: true, Provider: "razorpay",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !api.hostedCheckoutConfigured() || !api.hostedCheckoutUIEnabled() || api.hostedCheckoutEnabled() {
		t.Fatal("rollout controls did not pause only new hosted checkout creation")
	}
}

func TestHostedCheckoutRolloutRejectsUnregisteredProvider(t *testing.T) {
	api := NewAPI(nil, nil, nil)
	api.ConfigureRazorpay(config.RazorpayConfig{
		Enabled: true, Environment: "development", BaseURL: "https://api.razorpay.com",
		KeyID: "rzp_test_billmesh", KeySecret: "provider-secret", WebhookSecret: "webhook-secret", AccountID: "acc_billmesh",
	})
	err := api.ConfigureHostedCheckout(config.HostedCheckoutConfig{
		Enabled: true, BaseURL: "https://checkout.billme.sh", TokenKey: make([]byte, 32),
		Rollout: &config.HostedCheckoutRolloutConfig{
			EmitResponses: true, ServeUI: true,
			GenericOrchestration: true, Provider: "stripe",
		},
	})
	if err == nil || !strings.Contains(err.Error(), "not registered") {
		t.Fatalf("unregistered provider selection error = %v", err)
	}
}

func TestHostedCheckoutRolloutMatchesApplicationEnvironmentPurposeAndCurrency(t *testing.T) {
	api := NewAPI(nil, nil, nil)
	api.ConfigureRazorpay(config.RazorpayConfig{
		Enabled: true, Environment: "development", BaseURL: "https://api.razorpay.com",
		KeyID: "rzp_test_billmesh", KeySecret: "provider-secret", WebhookSecret: "webhook-secret", AccountID: "acc_billmesh",
	})
	err := api.ConfigureHostedCheckout(config.HostedCheckoutConfig{
		Enabled: true, BaseURL: "https://checkout.billme.sh", TokenKey: make([]byte, 32),
		ReturnURLs: []config.HostedCheckoutReturnURLConfig{{
			Application: "daybook", Environment: "development", URLs: []string{"https://app.example/return"},
		}},
		Rollout: &config.HostedCheckoutRolloutConfig{
			EmitResponses: true, ServeUI: true, GenericOrchestration: true, Provider: "razorpay",
			Cohorts: []config.HostedCheckoutCohortConfig{{
				Name: "daybook-subscriptions", Application: "daybook", Environment: "development",
				Purposes: []string{"subscription_transition"}, Currencies: []string{"INR"},
				Provider: "razorpay", CohortBasisPoints: 10_000,
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	accountID := uuid.New()
	claims := &auth.Claims{App: "daybook", Environment: "development"}
	if !api.hostedCheckoutEnabledFor(claims, accountID, checkout.PurposeSubscriptionTransition, "INR") {
		t.Fatal("matching hosted checkout subscription cohort was rejected")
	}
	for _, mismatch := range []struct {
		claims   *auth.Claims
		purpose  checkout.Purpose
		currency string
	}{
		{claims: &auth.Claims{App: "daybook", Environment: "production"}, purpose: checkout.PurposeSubscriptionTransition, currency: "INR"},
		{claims: &auth.Claims{App: "daybook", Environment: "development"}, purpose: checkout.PurposeCreditPackPurchase, currency: "INR"},
		{claims: &auth.Claims{App: "daybook", Environment: "development"}, purpose: checkout.PurposeSubscriptionTransition, currency: "USD"},
	} {
		if api.hostedCheckoutEnabledFor(mismatch.claims, accountID, mismatch.purpose, mismatch.currency) {
			t.Fatalf("mismatched hosted checkout cohort was accepted: %+v", mismatch)
		}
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

func TestHostedCheckoutViewUsesOnlyServerOwnedSnapshot(t *testing.T) {
	expiresAt := time.Date(2026, time.December, 2, 12, 30, 0, 0, time.UTC)
	providerObject := "order_provider_private"
	row := hostedCheckoutSessionRow{
		state: "open", expiresAt: expiresAt,
		successURL: "https://app.example/success", cancelURL: "https://app.example/cancel",
		branding:       []byte(`{"product_name":"Daybook","item_name":"Pro","item_description":"Authoritative plan","amount_minor":129900,"currency":"INR","merchant_name":"Tociva"}`),
		providerObject: &providerObject,
	}

	view, err := row.view()
	if err != nil {
		t.Fatal(err)
	}
	if view.ExpiresAt != expiresAt || view.State != checkout.StatusRequiresPayment {
		t.Fatalf("view lifecycle = %+v", view)
	}
	want := map[string]any{
		"product_name": "Daybook", "item_name": "Pro", "item_description": "Authoritative plan",
		"amount_minor": float64(129900), "currency": "INR", "merchant_name": "Tociva",
	}
	if !reflect.DeepEqual(view.Display, want) {
		t.Fatalf("display = %#v, want persisted snapshot %#v", view.Display, want)
	}
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), providerObject) {
		t.Fatalf("provider-owned value escaped into hosted view: %s", encoded)
	}
}

func TestHostedCheckoutPublicResponsesExcludeSensitiveProviderMaterial(t *testing.T) {
	token := "v1.opaque-handle.authenticator"
	providerSecret := "provider-secret-value"
	rawPayment := "card_number=4111111111111111"
	providerError := "gateway account secret invalid"
	providerObject := "order_private_reference"
	row := hostedCheckoutSessionRow{
		state: "failed", expiresAt: time.Now().UTC().Add(time.Minute),
		successURL: "https://app.example/success", cancelURL: "https://app.example/cancel",
		failureCode:    pointerTo(string(checkout.FailureProviderUnavailable)),
		branding:       []byte(`{"product_name":"Daybook","item_name":"Pro","amount_minor":129900,"currency":"INR"}`),
		providerObject: &providerObject,
	}
	view, err := row.view()
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	for name, forbidden := range map[string]string{
		"checkout token":   token,
		"provider secret":  providerSecret,
		"raw payment data": rawPayment,
		"provider error":   providerError,
		"provider object":  providerObject,
	} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("hosted session response leaked %s: %s", name, encoded)
		}
	}

	adapterErr := checkout.NewAdapterError("launch", checkout.ProviderFailureAuthentication, false, errors.New(providerError+" "+providerSecret+" "+rawPayment))
	publicFailure := checkout.PublicFailureForProvider(checkout.ProviderFailureAuthentication)
	publicPayload, err := json.Marshal(map[string]any{
		"code":  publicFailure,
		"error": adapterErr.Error(),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{providerSecret, rawPayment, providerError} {
		if strings.Contains(string(publicPayload), forbidden) {
			t.Fatalf("public provider failure leaked sensitive cause: %s", publicPayload)
		}
	}

	telemetry := checkout.RedactCheckoutTelemetry(
		"GET https://checkout.billme.sh/session/"+token+" failed: "+providerError+" "+providerSecret+" "+rawPayment,
		token, providerSecret, rawPayment, providerError,
	)
	for _, forbidden := range []string{token, providerSecret, rawPayment, providerError} {
		if strings.Contains(telemetry, forbidden) {
			t.Fatalf("telemetry leaked sensitive checkout material: %s", telemetry)
		}
	}
}

func TestSharedHostedSessionPersistenceAcceptsBothPaidPurposes(t *testing.T) {
	accountID, productID, paymentID := uuid.New(), uuid.New(), uuid.New()
	transitionID, purchaseID := uuid.New(), uuid.New()
	base := hostedSessionPersistence{
		accountID: accountID, productID: productID, paymentID: paymentID,
		amountMinor: 500, currency: "INR", branding: map[string]any{},
		idempotencyKey: "idempotency-key", requestHash: strings.Repeat("a", 64),
	}
	transition := base
	transition.purpose, transition.transitionID = checkout.PurposeSubscriptionTransition, &transitionID
	if err := transition.validate(); err != nil {
		t.Fatalf("subscription transition persistence rejected: %v", err)
	}
	purchase := base
	purchase.purpose, purchase.purchaseID = checkout.PurposeCreditPackPurchase, &purchaseID
	if err := purchase.validate(); err != nil {
		t.Fatalf("credit-pack purchase persistence rejected: %v", err)
	}

	invalid := transition
	invalid.purchaseID = &purchaseID
	if err := invalid.validate(); err == nil {
		t.Fatal("shared persistence accepted two payable subjects")
	}
}

func TestHostedProviderObjectRecoveryIsBoundedBySessionLifetime(t *testing.T) {
	now := time.Date(2026, time.December, 2, 12, 0, 0, 0, time.UTC)
	for _, purpose := range []checkout.Purpose{checkout.PurposeSubscriptionTransition, checkout.PurposeCreditPackPurchase} {
		for _, state := range []string{"open", "launched", "abandoned"} {
			if !hostedProviderRecoveryEligible(purpose, state, now.Add(time.Minute), now) {
				t.Fatalf("%s active unexpired state %q was not recoverable", purpose, state)
			}
		}
		for _, test := range []struct {
			state     string
			expiresAt time.Time
		}{
			{state: "completed", expiresAt: now.Add(time.Minute)},
			{state: "failed", expiresAt: now.Add(time.Minute)},
			{state: "cancelled", expiresAt: now.Add(time.Minute)},
			{state: "expired", expiresAt: now.Add(time.Minute)},
			{state: "open", expiresAt: now},
			{state: "launched", expiresAt: now.Add(-time.Second)},
		} {
			if hostedProviderRecoveryEligible(purpose, test.state, test.expiresAt, now) {
				t.Fatalf("%s terminal or expired session was recoverable: %+v", purpose, test)
			}
		}
	}
}

func TestPaidPurposeIdempotencyReplayContract(t *testing.T) {
	for _, purpose := range []checkout.Purpose{checkout.PurposeSubscriptionTransition, checkout.PurposeCreditPackPurchase} {
		t.Run(string(purpose), func(t *testing.T) {
			resourceID := uuid.New()
			requestHash := strings.Repeat("a", 64)

			for _, attempt := range []string{"replay", "retry_after_interrupted_response"} {
				t.Run(attempt, func(t *testing.T) {
					resolved, err := resolvePayableReplay(purpose, resourceID, requestHash, requestHash)
					if err != nil || resolved != resourceID {
						t.Fatalf("identical %s did not return original %s resource: id=%s err=%v", attempt, purpose, resolved, err)
					}
				})
			}

			if _, err := resolvePayableReplay(purpose, resourceID, requestHash, strings.Repeat("b", 64)); !errors.Is(err, errIdempotencyConflict) {
				t.Fatalf("changed %s request did not return idempotency conflict: %v", purpose, err)
			}
		})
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
