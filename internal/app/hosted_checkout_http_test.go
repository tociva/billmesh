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

	"github.com/tociva/billmesh/internal/checkout"
	"github.com/tociva/billmesh/internal/config"
	"github.com/tociva/billmesh/internal/products"
)

func TestHostedCheckoutConfigurationRequiresProvider(t *testing.T) {
	api := NewAPI(nil, nil, nil)
	err := api.ConfigureHostedCheckout()
	if err == nil {
		t.Fatal("hosted checkout was enabled without a configured provider")
	}
}

func TestHostedCheckoutConfigurationIsAlwaysAvailableWithProvider(t *testing.T) {
	api := NewAPI(nil, nil, nil)
	api.ConfigureRazorpay(config.RazorpayConfig{
		Enabled: true, Environment: "development", BaseURL: "https://api.razorpay.com",
		KeyID: "rzp_test_billmesh", KeySecret: "provider-secret", WebhookSecret: "webhook-secret", AccountID: "acc_billmesh",
	})
	err := api.ConfigureHostedCheckout()
	if err != nil {
		t.Fatal(err)
	}
	if !api.hostedCheckoutConfigured() {
		t.Fatal("hosted checkout was not configured with its UI")
	}
}

func TestHostedCheckoutViewUsesOnlyServerOwnedSnapshot(t *testing.T) {
	expiresAt := time.Date(2026, time.December, 2, 12, 30, 0, 0, time.UTC)
	providerObject := "order_provider_private"
	row := hostedCheckoutSessionRow{
		state: "open", expiresAt: expiresAt,
		successURL: "https://app.example/success", cancelURL: "https://app.example/cancel",
		branding:       []byte(`{"merchant":{"display_name":"Tociva","logo_url":null,"accent_color":"#3157D5"},"product_name":"Daybook","item_name":"Pro","item_description":"Authoritative plan","amount_minor":"129900","currency":"INR"}`),
		providerObject: &providerObject,
	}

	view, err := row.view()
	if err != nil {
		t.Fatal(err)
	}
	if view.ExpiresAt != expiresAt || view.State != checkout.StatusRequiresPayment {
		t.Fatalf("view lifecycle = %+v", view)
	}
	want := hostedCheckoutDisplay{
		Merchant:    products.CheckoutBranding{DisplayName: "Tociva", AccentColor: "#3157D5"},
		ProductName: "Daybook", ItemName: "Pro", ItemDescription: "Authoritative plan",
		AmountMinor: "129900", Currency: "INR",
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
		branding:       []byte(`{"merchant":{"display_name":"Daybook","logo_url":null,"accent_color":"#3157D5"},"product_name":"Daybook","item_name":"Pro","item_description":"","amount_minor":"129900","currency":"INR"}`),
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
		amountMinor: 500, currency: "INR", branding: hostedCheckoutDisplay{
			Merchant: products.CheckoutBranding{DisplayName: "Daybook", AccentColor: "#3157D5"}, ProductName: "Daybook",
		},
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

func TestCheckoutRequestMustUseSnapshottedCatalogueOrigin(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "https://checkout.example/v1/hosted-checkout/session", nil)
	request.Host = "checkout.example"
	request.Header.Set("Origin", "https://checkout.example")
	if !checkoutRequestMatchesBaseURL(request, "https://checkout.example") {
		t.Fatal("matching checkout host and origin were rejected")
	}
	request.Host = "other.example"
	if checkoutRequestMatchesBaseURL(request, "https://checkout.example") {
		t.Fatal("a checkout token crossed catalogue hosts")
	}
	request.Host = "checkout.example"
	request.Header.Set("Origin", "https://other.example")
	if checkoutRequestMatchesBaseURL(request, "https://checkout.example") {
		t.Fatal("a checkout token crossed browser origins")
	}
}
