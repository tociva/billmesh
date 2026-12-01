package checkout

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestThirdPaidPurposeUsesGenericSessionAndFulfilmentBoundary(t *testing.T) {
	ctx := context.Background()
	purpose := Purpose("future_paid_purchase")
	if !purpose.Valid() {
		t.Fatal("normalized extension purpose was rejected")
	}
	adapter := newFakeProviderAdapter("fake", "test")
	request := validProviderObjectRequest()
	request.Purpose = purpose
	request.OperationReference = "1"
	if err := request.Validate(); err != nil {
		t.Fatal(err)
	}
	object, err := adapter.CreateOrRecover(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := NewRegistry(adapter)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := PrepareHostedLaunch(ctx, registry, HostedLaunchSession{
		SessionID: request.SessionID, State: "open", ExpiresAt: now.Add(time.Minute),
		Identity: adapter.Identity(), ObjectReference: object.ObjectReference,
	}, now); err != nil {
		t.Fatal(err)
	}

	public := NewHostedCheckout(
		"https://checkout.billme.sh/session/opaque-token", now.Add(time.Minute),
		"https://app.example/success", "https://app.example/cancel",
	)
	raw, err := json.Marshal(Resource{Status: StatusRequiresPayment, Revision: 1, Checkout: &public})
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"fake", "merchant-test", object.ObjectReference, "public_key", "provider"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("extension changed or leaked into the public schema: %s", raw)
		}
	}

	expected := PaymentExpectation{
		Purpose: purpose, Identity: adapter.Identity(), Money: request.Money,
		ObjectReference: object.ObjectReference,
	}
	observation := capturedObservation(adapter.Identity(), object.ObjectReference, VerificationWebhookSignature)
	fulfiller := &genericCaptureRecorder{}
	if err := ApplyCapturedObservation(ctx, expected, observation, fulfiller); err != nil {
		t.Fatal(err)
	}
	if len(fulfiller.captures) != 1 || fulfiller.captures[0].Purpose != purpose {
		t.Fatalf("extension fulfilment = %+v", fulfiller.captures)
	}
}

func TestPaidPurposeParitySuite(t *testing.T) {
	for _, purpose := range []Purpose{PurposeSubscriptionTransition, PurposeCreditPackPurchase} {
		t.Run(string(purpose), func(t *testing.T) {
			ctx := context.Background()
			adapter := newFakeProviderAdapter("fake", "test")
			request := validProviderObjectRequest()
			request.Purpose = purpose
			request.OperationReference = "1"
			if err := request.Validate(); err != nil {
				t.Fatal(err)
			}
			created, err := adapter.CreateOrRecover(ctx, request)
			if err != nil {
				t.Fatal(err)
			}
			recovered, err := adapter.CreateOrRecover(ctx, request)
			if err != nil || recovered.ObjectReference != created.ObjectReference || recovered.IdempotencyReference != created.IdempotencyReference {
				t.Fatalf("idempotent recovery changed provider object: created=%+v recovered=%+v err=%v", created, recovered, err)
			}

			now := time.Now().UTC()
			manager, err := NewTokenManager([]byte("0123456789abcdef0123456789abcdef"))
			if err != nil {
				t.Fatal(err)
			}
			binding := TokenBinding{
				Application: "test-app", Environment: "test", AccountID: request.AccountID,
				SessionID: request.SessionID, ExpiresAt: now.Add(time.Minute), Version: CheckoutTokenVersion,
			}
			issued, err := manager.Issue(binding)
			if err != nil || manager.Validate(issued.Value, issued.Record, binding, now) != nil {
				t.Fatalf("secure session token failed: %v", err)
			}
			wrongBinding := binding
			wrongBinding.AccountID = uuid.New()
			if manager.Validate(issued.Value, issued.Record, wrongBinding, now) == nil {
				t.Fatal("session token crossed account scope")
			}

			public := NewHostedCheckout(
				"https://checkout.billme.sh/session/opaque-token", binding.ExpiresAt,
				"https://app.example/success", "https://app.example/cancel",
			)
			if err := (Resource{Status: StatusRequiresPayment, Revision: 1, Checkout: &public}).Validate(now); err != nil {
				t.Fatal(err)
			}
			for _, status := range []Status{StatusProcessing, StatusCompleted} {
				if err := (Resource{Status: status, Revision: 2}).Validate(now); err != nil {
					t.Fatalf("%s lifecycle state: %v", status, err)
				}
			}
			for _, terminal := range []struct {
				status Status
				code   FailureCode
			}{{StatusFailed, FailurePaymentFailed}, {StatusCancelled, FailureCheckoutCancelled}, {StatusExpired, FailureCheckoutExpired}} {
				code := terminal.code
				if err := (Resource{Status: terminal.status, FailureCode: &code, Revision: 3}).Validate(now); err != nil {
					t.Fatalf("%s lifecycle state: %v", terminal.status, err)
				}
			}
			if _, err := ResourceETag(string(purpose), request.SubjectID, 3); err != nil {
				t.Fatalf("polling ETag: %v", err)
			}

			expected := PaymentExpectation{Purpose: purpose, Identity: adapter.Identity(), Money: request.Money, ObjectReference: created.ObjectReference}
			fulfiller := &genericCaptureRecorder{}
			for _, method := range []VerificationMethod{VerificationWebhookSignature, VerificationProviderFetch} {
				if err := ApplyCapturedObservation(ctx, expected, capturedObservation(adapter.Identity(), created.ObjectReference, method), fulfiller); err != nil {
					t.Fatalf("%s authoritative capture: %v", method, err)
				}
			}
			if len(fulfiller.captures) != 2 || fulfiller.captures[0].Purpose != purpose || fulfiller.captures[1].Purpose != purpose {
				t.Fatalf("capture fulfilment lost persisted purpose: %+v", fulfiller.captures)
			}
			if cancelled, err := adapter.Cancel(ctx, CancelRequest{ObjectReference: created.ObjectReference, IdempotencyReference: "cancel-1"}); err != nil || cancelled.Outcome != OutcomeCancelled {
				t.Fatalf("cancellation parity: observation=%+v err=%v", cancelled, err)
			}
			if refunded, err := adapter.Refund(ctx, RefundRequest{PaymentReference: "payment-1", Money: request.Money, IdempotencyReference: "refund-1"}); err != nil || refunded.Outcome != OutcomeRefunded {
				t.Fatalf("refund parity: observation=%+v err=%v", refunded, err)
			}
		})
	}
}

func TestPurposeRejectsUnnormalizedExtensionNames(t *testing.T) {
	for _, purpose := range []Purpose{"", "x", "UPPER_CASE", "contains-dash", " leading", Purpose(strings.Repeat("a", 65))} {
		if purpose.Valid() {
			t.Fatalf("invalid purpose %q was accepted", purpose)
		}
	}
}

type genericCaptureRecorder struct {
	captures []VerifiedCapture
}

func (r *genericCaptureRecorder) FulfillCapture(_ context.Context, capture VerifiedCapture) error {
	r.captures = append(r.captures, capture)
	return nil
}

func capturedObservation(identity AdapterIdentity, objectReference string, verification VerificationMethod) ProviderObservation {
	return ProviderObservation{
		Identity: identity, Supported: true, ObjectReference: objectReference, PaymentReference: "payment-1",
		EventReference: "event-1", Outcome: OutcomeCaptured, Money: adapterTestMoney,
		OccurredAt: time.Now().UTC(), Verification: verification,
	}
}
