package checkout_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tociva/billmesh/internal/checkout"
	"github.com/tociva/billmesh/internal/providers/razorpay"
)

func TestRazorpayLaunchDataIsAvailableOnlyThroughHostedSessionPath(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	adapter := razorpay.New(razorpay.Config{
		Enabled: true, Environment: "test", BaseURL: "https://provider.invalid",
		KeyID: "rzp_test_billmesh", KeySecret: "provider-secret",
		WebhookSecret: "webhook-secret", AccountID: "acc_billmesh",
	}, nil)
	registry, err := checkout.NewRegistry(adapter)
	if err != nil {
		t.Fatal(err)
	}
	session := checkout.HostedLaunchSession{
		SessionID: uuid.New(), State: "open", ExpiresAt: now.Add(time.Minute),
		Identity: adapter.Identity(), ObjectReference: "order_private",
	}
	launch, err := checkout.PrepareHostedLaunch(context.Background(), registry, session, now)
	if err != nil {
		t.Fatal(err)
	}
	if launch.Mode != "razorpay_sdk" || launch.Payload["key"] != "rzp_test_billmesh" || launch.Payload["order_id"] != "order_private" {
		t.Fatalf("launch = %+v", launch)
	}
	consumer, err := json.Marshal(checkout.NewHostedCheckout(
		"https://checkout.billme.sh/session/opaque", now.Add(time.Minute),
		"https://app.example/success", "https://app.example/cancel",
	))
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"razorpay", "rzp_test_billmesh", "order_private", "provider-secret"} {
		if strings.Contains(string(consumer), forbidden) {
			t.Fatalf("consumer contract leaked %q: %s", forbidden, consumer)
		}
	}
}

func TestHostedLaunchRevalidatesStateExpiryAndPinnedAdapter(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	adapter := razorpay.New(razorpay.Config{
		Enabled: true, Environment: "test", BaseURL: "https://provider.invalid",
		KeyID: "rzp_test_billmesh", KeySecret: "provider-secret", WebhookSecret: "webhook-secret", AccountID: "acc_billmesh",
	}, nil)
	registry, err := checkout.NewRegistry(adapter)
	if err != nil {
		t.Fatal(err)
	}
	valid := checkout.HostedLaunchSession{SessionID: uuid.New(), State: "open", ExpiresAt: now.Add(time.Minute), Identity: adapter.Identity(), ObjectReference: "order_private"}
	for name, mutate := range map[string]func(*checkout.HostedLaunchSession){
		"expired":        func(s *checkout.HostedLaunchSession) { s.ExpiresAt = now },
		"processing":     func(s *checkout.HostedLaunchSession) { s.State = "processing" },
		"wrong merchant": func(s *checkout.HostedLaunchSession) { s.Identity.MerchantAccount = "acc_other" },
		"wrong version":  func(s *checkout.HostedLaunchSession) { s.Identity.ContractVersion++ },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := valid
			mutate(&candidate)
			if _, err := checkout.PrepareHostedLaunch(context.Background(), registry, candidate, now); err == nil {
				t.Fatal("unsafe launch was accepted")
			}
		})
	}
}
