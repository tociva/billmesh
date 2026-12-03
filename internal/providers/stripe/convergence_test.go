package stripe

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tociva/billmesh/internal/checkout"
)

func TestStripeEvidenceSequencesConvergeWithoutDuplicateCapture(t *testing.T) {
	adapter := testAdapter("https://provider.invalid", nil)
	failed := parseConvergenceEvent(t, adapter, "evt_failed", "payment_intent.payment_failed", "requires_payment_method", 300)
	processing := parseConvergenceEvent(t, adapter, "evt_processing", "payment_intent.processing", "processing", 200)
	captured := parseConvergenceEvent(t, adapter, "evt_captured", "payment_intent.succeeded", "succeeded", 400)
	delayedCapture := parseConvergenceEvent(t, adapter, "evt_delayed_capture", "payment_intent.succeeded", "succeeded", 100)

	tests := []struct {
		name             string
		sequence         []checkout.ProviderObservation
		wantDispositions []checkout.EvidenceDisposition
		wantLastEvent    string
	}{
		{name: "failed then captured", sequence: []checkout.ProviderObservation{failed, captured}, wantDispositions: []checkout.EvidenceDisposition{checkout.EvidenceIgnored, checkout.EvidenceApplied}, wantLastEvent: "evt_captured"},
		{name: "captured then reversed failure", sequence: []checkout.ProviderObservation{captured, failed}, wantDispositions: []checkout.EvidenceDisposition{checkout.EvidenceApplied, checkout.EvidenceIgnored}, wantLastEvent: "evt_captured"},
		{name: "processing after captured is stale", sequence: []checkout.ProviderObservation{captured, processing}, wantDispositions: []checkout.EvidenceDisposition{checkout.EvidenceApplied, checkout.EvidenceStale}, wantLastEvent: "evt_captured"},
		{name: "delayed older capture still wins", sequence: []checkout.ProviderObservation{processing, delayedCapture}, wantDispositions: []checkout.EvidenceDisposition{checkout.EvidenceApplied, checkout.EvidenceApplied}, wantLastEvent: "evt_delayed_capture"},
		{name: "duplicate event", sequence: []checkout.ProviderObservation{captured, captured}, wantDispositions: []checkout.EvidenceDisposition{checkout.EvidenceApplied, checkout.EvidenceDuplicate}, wantLastEvent: "evt_captured"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reducer := newStripeReducer(t, adapter)
			captureApplications := 0
			for index, observation := range test.sequence {
				disposition, err := reducer.Apply(observation)
				if err != nil || disposition != test.wantDispositions[index] {
					t.Fatalf("observation %d disposition=%q error=%v", index, disposition, err)
				}
				if observation.Outcome == checkout.OutcomeCaptured && disposition == checkout.EvidenceApplied {
					captureApplications++
				}
			}
			state := reducer.State()
			if state.Outcome != checkout.OutcomeCaptured || state.PaymentReference != "pi_capture" ||
				state.LastEventReference != test.wantLastEvent || captureApplications != 1 {
				t.Fatalf("state=%+v capture applications=%d", state, captureApplications)
			}
		})
	}
}

func TestStripeFetchReconciliationRecoversMissingWebhook(t *testing.T) {
	intent := validIntent("succeeded", nil)
	intent.ID = "pi_capture"
	intent.ClientSecret = "pi_capture_secret_private"
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/payment_intents/pi_capture" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		writeJSON(w, intent)
	}))
	defer provider.Close()
	adapter := testAdapter(provider.URL, provider.Client())
	observation, err := adapter.FetchPayment(context.Background(), checkout.FetchRequest{ObjectReference: "pi_capture"})
	if err != nil {
		t.Fatal(err)
	}
	observation.Supported = true
	observation.EventReference = "reconciliation:pi_capture"
	disposition, err := newStripeReducer(t, adapter).Apply(observation)
	if err != nil || disposition != checkout.EvidenceApplied || observation.Outcome != checkout.OutcomeCaptured {
		t.Fatalf("observation=%+v disposition=%q error=%v", observation, disposition, err)
	}
}

func TestStripeLateCaptureAfterCancellationOrExpiryUsesIdempotentRefund(t *testing.T) {
	var idempotencyKeys []string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/refunds" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		idempotencyKeys = append(idempotencyKeys, r.Header.Get("Idempotency-Key"))
		writeJSON(w, refund{ID: "re_late", Object: "refund", PaymentIntent: "pi_capture", Amount: 500, Currency: "inr", Status: "succeeded", Created: contractTime.Unix()})
	}))
	defer provider.Close()
	adapter := testAdapter(provider.URL, provider.Client())
	captured := parseConvergenceEvent(t, adapter, "evt_late", "payment_intent.succeeded", "succeeded", 300)
	expected := stripeExpectation(adapter)
	paymentID := uuid.MustParse("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")

	for _, terminal := range []checkout.PaymentOutcome{checkout.OutcomeCancelled, checkout.OutcomeExpired} {
		t.Run(string(terminal), func(t *testing.T) {
			reducer, err := checkout.RestoreEvidenceReducer(expected, checkout.PaymentEvidenceState{
				Outcome: terminal, TerminalProviderTime: time.Unix(200, 0).UTC(),
			})
			if err != nil {
				t.Fatal(err)
			}
			disposition, err := reducer.Apply(captured)
			if err != nil || disposition != checkout.EvidenceApplied || !reducer.State().LateCapture {
				t.Fatalf("state=%+v disposition=%q error=%v", reducer.State(), disposition, err)
			}
			plan, err := checkout.PlanLateCaptureRefund(paymentID, expected, reducer.State(), adapter.Capabilities())
			if err != nil || plan.RefundMode != checkout.LateCaptureAutomaticRefund || plan.RefundRequest == nil ||
				plan.ReopenResource || plan.FulfilPaidPurpose {
				t.Fatalf("plan=%+v error=%v", plan, err)
			}
			result, err := adapter.Refund(context.Background(), *plan.RefundRequest)
			if err != nil || result.Outcome != checkout.OutcomeRefunded || result.PaymentReference != "pi_capture" {
				t.Fatalf("refund=%+v error=%v", result, err)
			}
		})
	}
	if len(idempotencyKeys) != 2 || idempotencyKeys[0] == "" || idempotencyKeys[0] != idempotencyKeys[1] {
		t.Fatalf("late-capture refund idempotency keys = %v", idempotencyKeys)
	}
}

func TestStripeCancellationUsesStableIdempotencyAndNormalizedEvidence(t *testing.T) {
	var idempotencyKeys []string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/payment_intents/pi_cancel/cancel" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		idempotencyKeys = append(idempotencyKeys, r.Header.Get("Idempotency-Key"))
		intent := validIntent("canceled", nil)
		intent.ID = "pi_cancel"
		intent.ClientSecret = "pi_cancel_secret_private"
		writeJSON(w, intent)
	}))
	defer provider.Close()
	adapter := testAdapter(provider.URL, provider.Client())
	request := checkout.CancelRequest{ObjectReference: "pi_cancel", IdempotencyReference: "cancel-operation-1"}
	for attempt := 0; attempt < 2; attempt++ {
		observation, err := adapter.Cancel(context.Background(), request)
		if err != nil || observation.Outcome != checkout.OutcomeCancelled || observation.ObjectReference != "pi_cancel" ||
			observation.Verification != checkout.VerificationProviderFetch || observation.IdempotencyReference != request.IdempotencyReference {
			t.Fatalf("attempt %d observation=%+v error=%v", attempt, observation, err)
		}
	}
	if len(idempotencyKeys) != 2 || idempotencyKeys[0] != "cancel-operation-1" || idempotencyKeys[1] != idempotencyKeys[0] {
		t.Fatalf("cancel idempotency keys = %v", idempotencyKeys)
	}
}

func TestStripeConflictingDuplicateEventIdentityIsRejected(t *testing.T) {
	adapter := testAdapter("https://provider.invalid", nil)
	captured := parseConvergenceEvent(t, adapter, "evt_reused", "payment_intent.succeeded", "succeeded", 300)
	cancelled := parseConvergenceEvent(t, adapter, "evt_reused", "payment_intent.canceled", "canceled", 400)
	reducer := newStripeReducer(t, adapter)
	if disposition, err := reducer.Apply(captured); err != nil || disposition != checkout.EvidenceApplied {
		t.Fatalf("capture disposition=%q error=%v", disposition, err)
	}
	if _, err := reducer.Apply(cancelled); err == nil {
		t.Fatal("conflicting duplicate Stripe event identity was accepted")
	}
	if state := reducer.State(); state.Outcome != checkout.OutcomeCaptured || state.PaymentReference != "pi_capture" {
		t.Fatalf("conflict changed accepted state: %+v", state)
	}
}

func newStripeReducer(t *testing.T, adapter *Adapter) *checkout.EvidenceReducer {
	t.Helper()
	reducer, err := checkout.NewEvidenceReducer(stripeExpectation(adapter))
	if err != nil {
		t.Fatal(err)
	}
	return reducer
}

func stripeExpectation(adapter *Adapter) checkout.PaymentExpectation {
	return checkout.PaymentExpectation{
		Purpose: checkout.PurposeCreditPackPurchase, Identity: adapter.Identity(),
		Money: checkout.Money{AmountMinor: 500, Currency: "INR"}, ObjectReference: "pi_capture",
	}
}

func parseConvergenceEvent(t *testing.T, adapter *Adapter, eventID, eventType, status string, createdAt int64) checkout.ProviderObservation {
	t.Helper()
	intent := validIntent(status, nil)
	intent.ID = "pi_capture"
	intent.ClientSecret = "pi_capture_secret_private"
	intent.Created = createdAt
	if eventType == "payment_intent.payment_failed" {
		intent.LastPaymentError = json.RawMessage(`{"code":"card_declined"}`)
	}
	raw, err := json.Marshal(map[string]any{
		"id": eventID, "object": "event", "type": eventType, "account": "acct_billmesh", "created": createdAt,
		"data": map[string]any{"object": intent},
	})
	if err != nil {
		t.Fatal(err)
	}
	observation, err := adapter.ParseAndVerifyWebhook(context.Background(), checkout.WebhookRequest{
		Headers: map[string][]string{"Stripe-Signature": {signatureHeader(raw, contractTime, "whsec_billmesh")}},
		Body:    raw, ReceivedAt: contractTime,
	})
	if err != nil {
		t.Fatal(err)
	}
	return observation
}
