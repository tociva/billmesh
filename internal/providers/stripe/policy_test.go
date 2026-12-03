package stripe_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tociva/billmesh/internal/checkout"
	"github.com/tociva/billmesh/internal/providers/razorpay"
	"github.com/tociva/billmesh/internal/providers/stripe"
)

func TestBillmeshPolicySwitchesRealAdaptersWithoutChangingConsumerContract(t *testing.T) {
	razorpayAdapter := razorpay.New(razorpay.Config{
		Enabled: true, Environment: "test", BaseURL: "https://razorpay.invalid",
		KeyID: "rzp_test_billmesh", KeySecret: "secret", WebhookSecret: "webhook", AccountID: "acc_billmesh",
	}, nil)
	stripeAdapter := stripe.New(stripe.Config{
		Enabled: true, Environment: "test", BaseURL: "https://stripe.invalid",
		SecretKey: "sk_test_billmesh", PublishableKey: "pk_test_billmesh", WebhookSecret: "whsec_billmesh",
		AccountID: "acct_billmesh", APIVersion: "2024-06-20",
	}, nil)
	registry, err := checkout.NewRegistry(razorpayAdapter, stripeAdapter)
	if err != nil {
		t.Fatal(err)
	}
	productID := uuid.New()
	policy, err := checkout.NewSelectionPolicy(razorpayAdapter.Identity().Key(), []checkout.SelectionRule{{
		Name: "stripe readiness cohort", Priority: 100, Application: "daybook", Environment: "test",
		ProductID: productID, Currency: "INR", CohortStart: 0, CohortEnd: 10_000,
		Target: stripeAdapter.Identity().Key(),
	}})
	if err != nil {
		t.Fatal(err)
	}
	base := checkout.SelectionContext{
		Application: "other", Environment: "test", MerchantAccount: "billmesh", ProductID: productID,
		Currency: "INR", RolloutCohortKey: "account-1",
	}
	oldSession, err := policy.Select(context.Background(), registry, base)
	if err != nil || oldSession.Identity != razorpayAdapter.Identity() {
		t.Fatalf("default selection=%+v error=%v", oldSession, err)
	}
	cohort := base
	cohort.Application = "daybook"
	newSession, err := policy.Select(context.Background(), registry, cohort)
	if err != nil || newSession.Identity != stripeAdapter.Identity() || newSession.Rule != "stripe readiness cohort" {
		t.Fatalf("cohort selection=%+v error=%v", newSession, err)
	}

	switchedDefault, err := checkout.NewSelectionPolicy(stripeAdapter.Identity().Key(), nil)
	if err != nil {
		t.Fatal(err)
	}
	pinned, err := switchedDefault.ResolveExisting(registry, oldSession.Identity)
	if err != nil || pinned.Identity() != razorpayAdapter.Identity() {
		t.Fatalf("existing session pin=%+v error=%v", pinned, err)
	}
	if _, err := policy.Select(context.Background(), registry, checkout.SelectionContext{
		Application: "daybook", Environment: "test", MerchantAccount: "billmesh", ProductID: productID,
		Currency: "INR", RolloutCohortKey: "account-1", RequestedProvider: "stripe",
	}); !errors.Is(err, checkout.ErrProviderSelectionControlled) {
		t.Fatalf("consumer provider override error=%v", err)
	}

	consumer, err := json.Marshal(checkout.NewHostedCheckout(
		"https://checkout.billme.sh/session/opaque", time.Now().UTC().Add(time.Hour),
		"https://app.example/success", "https://app.example/cancel",
	))
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"razorpay", "stripe", "provider", "payment_intent", "order_id", "client_secret"} {
		if strings.Contains(strings.ToLower(string(consumer)), forbidden) {
			t.Fatalf("consumer contract changed for provider switch: %s", consumer)
		}
	}
}
