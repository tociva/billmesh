package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/tociva/billmesh/internal/checkout"
)

func TestCreditPackPurchaseResponseUsesProviderNeutralCheckout(t *testing.T) {
	expiresAt := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	hosted := checkout.NewHostedCheckout(
		"https://checkout.billme.sh/session/opaque-token",
		expiresAt,
		"https://app.example.test/billing/success",
		"https://app.example.test/billing/cancel",
	)
	encoded, err := json.Marshal(creditPackPurchaseResponse{
		ID: uuid.New(), CreditPackID: uuid.New(), Credits: 100,
		Status: string(checkout.StatusRequiresPayment), Revision: 1, Checkout: &hosted,
	})
	if err != nil {
		t.Fatal(err)
	}
	value := string(encoded)
	for _, expected := range []string{`"presentation":"redirect"`, `"url":"https://checkout.billme.sh/session/opaque-token"`,
		`"expires_at":"2026-12-01T12:00:00Z"`, `"success_url":`, `"cancel_url":`} {
		if !strings.Contains(value, expected) {
			t.Fatalf("response %s does not contain %s", value, expected)
		}
	}
	for _, forbidden := range []string{"provider", "public_key", "order_id", "client_config"} {
		if strings.Contains(value, forbidden) {
			t.Fatalf("response exposes provider-specific field %q: %s", forbidden, value)
		}
	}
}

func TestCreditPackPurchasePollingResponseOmitsCheckoutToken(t *testing.T) {
	encoded, err := json.Marshal(creditPackPurchaseResponse{
		ID: uuid.New(), CreditPackID: uuid.New(), Credits: 100,
		Status: string(checkout.StatusProcessing), Revision: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"checkout":null`) {
		t.Fatalf("polling response must not re-expose a checkout token: %s", encoded)
	}
}
