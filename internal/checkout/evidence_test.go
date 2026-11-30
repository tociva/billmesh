package checkout_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"github.com/tociva/billmesh/internal/checkout"
	"github.com/tociva/billmesh/internal/providers/razorpay"
)

func TestCapturedRazorpayEvidenceFulfilsEachPurposeThroughGenericOrchestration(t *testing.T) {
	now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	adapter := razorpay.New(razorpay.Config{
		Enabled: true, Environment: "test", BaseURL: "https://provider.invalid",
		KeyID: "rzp_test_billmesh", KeySecret: "provider-secret",
		WebhookSecret: "webhook-secret", AccountID: "acc_billmesh",
	}, nil)
	raw := []byte(`{"entity":"event","account_id":"acc_billmesh","event":"payment.captured","payload":{"payment":{"entity":{"id":"pay_capture","entity":"payment","order_id":"order_capture","status":"captured","amount":500,"currency":"INR"}}},"created_at":1796040000}`)
	observation, err := adapter.ParseAndVerifyWebhook(context.Background(), checkout.WebhookRequest{
		Headers: map[string][]string{
			"X-Razorpay-Event-Id":  {"evt_capture"},
			"X-Razorpay-Signature": {evidenceSignature(raw, "webhook-secret")},
		},
		Body: raw, ReceivedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, purpose := range []checkout.Purpose{
		checkout.PurposeSubscriptionTransition,
		checkout.PurposeCreditPackPurchase,
	} {
		t.Run(string(purpose), func(t *testing.T) {
			fulfiller := &recordingCaptureFulfiller{}
			expected := checkout.PaymentExpectation{
				Purpose: purpose, Identity: adapter.Identity(),
				Money:           checkout.Money{AmountMinor: 500, Currency: "INR"},
				ObjectReference: "order_capture",
			}
			if err := checkout.ApplyCapturedObservation(context.Background(), expected, observation, fulfiller); err != nil {
				t.Fatal(err)
			}
			if fulfiller.purpose != purpose || fulfiller.capture.PaymentReference != "pay_capture" ||
				fulfiller.capture.ObjectReference != "order_capture" || fulfiller.capture.EventReference != "evt_capture" ||
				fulfiller.capture.Verification != checkout.VerificationWebhookSignature {
				t.Fatalf("fulfilment = purpose %q capture %+v", fulfiller.purpose, fulfiller.capture)
			}
		})
	}
}

func TestCaptureOrchestrationRejectsUntrustedOrMismatchedEvidence(t *testing.T) {
	identity := checkout.AdapterIdentity{
		Provider: "razorpay", Environment: "test", MerchantAccount: "acc_billmesh",
		ContractVersion: checkout.AdapterContractVersionV1,
	}
	money := checkout.Money{AmountMinor: 500, Currency: "INR"}
	expected := checkout.PaymentExpectation{
		Purpose: checkout.PurposeCreditPackPurchase, Identity: identity,
		Money: money, ObjectReference: "order_expected",
	}
	valid := checkout.ProviderObservation{
		Identity: identity, Supported: true, ObjectReference: "order_expected", PaymentReference: "pay_capture",
		Outcome: checkout.OutcomeCaptured, Money: money, OccurredAt: time.Now().UTC(),
		Verification: checkout.VerificationWebhookSignature,
	}
	tests := map[string]func(*checkout.ProviderObservation){
		"unsupported event":      func(value *checkout.ProviderObservation) { value.Supported = false },
		"wrong identity":         func(value *checkout.ProviderObservation) { value.Identity.MerchantAccount = "acc_other" },
		"wrong amount":           func(value *checkout.ProviderObservation) { value.Money.AmountMinor++ },
		"wrong currency":         func(value *checkout.ProviderObservation) { value.Money.Currency = "USD" },
		"wrong object":           func(value *checkout.ProviderObservation) { value.ObjectReference = "order_other" },
		"not captured":           func(value *checkout.ProviderObservation) { value.Outcome = checkout.OutcomeAuthorized },
		"missing payment":        func(value *checkout.ProviderObservation) { value.PaymentReference = "" },
		"unverified observation": func(value *checkout.ProviderObservation) { value.Verification = "" },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			candidate := valid
			mutate(&candidate)
			fulfiller := &recordingCaptureFulfiller{}
			if err := checkout.ApplyCapturedObservation(context.Background(), expected, candidate, fulfiller); err == nil {
				t.Fatal("invalid evidence was accepted")
			}
			if fulfiller.purpose != "" {
				t.Fatalf("financial fulfilment ran for invalid evidence: %q", fulfiller.purpose)
			}
		})
	}
}

type recordingCaptureFulfiller struct {
	purpose checkout.Purpose
	capture checkout.VerifiedCapture
}

func (f *recordingCaptureFulfiller) FulfillSubscriptionTransition(_ context.Context, capture checkout.VerifiedCapture) error {
	f.purpose, f.capture = checkout.PurposeSubscriptionTransition, capture
	return nil
}

func (f *recordingCaptureFulfiller) FulfillCreditPackPurchase(_ context.Context, capture checkout.VerifiedCapture) error {
	f.purpose, f.capture = checkout.PurposeCreditPackPurchase, capture
	return nil
}

func evidenceSignature(raw []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(raw)
	return hex.EncodeToString(mac.Sum(nil))
}
