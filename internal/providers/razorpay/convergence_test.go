package razorpay

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/tociva/billmesh/internal/checkout"
)

func TestRazorpayEvidenceSequencesConvergeWithoutDuplicateCapture(t *testing.T) {
	adapter := testAdapter("https://provider.invalid", nil)
	failed := parseConvergenceEvent(t, adapter, "evt_failed", "payment.failed", "pay_capture", 200)
	captured := parseConvergenceEvent(t, adapter, "evt_captured", "payment.captured", "pay_capture", 300)
	delayedCapture := parseConvergenceEvent(t, adapter, "evt_delayed_capture", "payment.captured", "pay_capture", 100)
	orderPaid := parseConvergenceEvent(t, adapter, "evt_order_paid", "order.paid", "pay_capture", 250)

	tests := []struct {
		name             string
		sequence         []checkout.ProviderObservation
		wantDispositions []checkout.EvidenceDisposition
		wantLastEvent    string
		wantProviderTime time.Time
	}{
		{
			name: "failed then captured", sequence: []checkout.ProviderObservation{failed, captured},
			wantDispositions: []checkout.EvidenceDisposition{checkout.EvidenceIgnored, checkout.EvidenceApplied},
			wantLastEvent:    "evt_captured", wantProviderTime: captured.OccurredAt,
		},
		{
			name: "capture then out-of-order failure", sequence: []checkout.ProviderObservation{captured, failed},
			wantDispositions: []checkout.EvidenceDisposition{checkout.EvidenceApplied, checkout.EvidenceIgnored},
			wantLastEvent:    "evt_captured", wantProviderTime: captured.OccurredAt,
		},
		{
			name: "delayed older capture still wins", sequence: []checkout.ProviderObservation{failed, delayedCapture},
			wantDispositions: []checkout.EvidenceDisposition{checkout.EvidenceIgnored, checkout.EvidenceApplied},
			wantLastEvent:    "evt_delayed_capture", wantProviderTime: delayedCapture.OccurredAt,
		},
		{
			name: "order paid and payment captured are redundant", sequence: []checkout.ProviderObservation{orderPaid, captured},
			wantDispositions: []checkout.EvidenceDisposition{checkout.EvidenceApplied, checkout.EvidenceRedundant},
			wantLastEvent:    "evt_order_paid", wantProviderTime: orderPaid.OccurredAt,
		},
		{
			name: "duplicate event identity is idempotent", sequence: []checkout.ProviderObservation{captured, captured},
			wantDispositions: []checkout.EvidenceDisposition{checkout.EvidenceApplied, checkout.EvidenceDuplicate},
			wantLastEvent:    "evt_captured", wantProviderTime: captured.OccurredAt,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reducer, err := checkout.NewEvidenceReducer(checkout.PaymentExpectation{
				Purpose: checkout.PurposeCreditPackPurchase, Identity: adapter.Identity(),
				Money: checkout.Money{AmountMinor: 500, Currency: "INR"}, ObjectReference: "order_capture",
			})
			if err != nil {
				t.Fatal(err)
			}
			captureApplications := 0
			for index, observation := range test.sequence {
				disposition, err := reducer.Apply(observation)
				if err != nil {
					t.Fatalf("observation %d: %v", index, err)
				}
				if disposition != test.wantDispositions[index] {
					t.Fatalf("observation %d disposition = %q, want %q", index, disposition, test.wantDispositions[index])
				}
				if observation.Outcome == checkout.OutcomeCaptured && disposition == checkout.EvidenceApplied {
					captureApplications++
				}
			}
			state := reducer.State()
			if state.Outcome != checkout.OutcomeCaptured || state.PaymentReference != "pay_capture" ||
				state.LastEventReference != test.wantLastEvent || !state.LastProviderTime.Equal(test.wantProviderTime) ||
				captureApplications != 1 {
				t.Fatalf("state = %+v capture applications = %d", state, captureApplications)
			}
		})
	}
}

func TestRazorpayConflictingDuplicateEventIdentityIsRejected(t *testing.T) {
	adapter := testAdapter("https://provider.invalid", nil)
	captured := parseConvergenceEvent(t, adapter, "evt_reused", "payment.captured", "pay_capture", 100)
	failed := parseConvergenceEvent(t, adapter, "evt_reused", "payment.failed", "pay_capture", 200)
	reducer, err := checkout.NewEvidenceReducer(checkout.PaymentExpectation{
		Purpose: checkout.PurposeSubscriptionTransition, Identity: adapter.Identity(),
		Money: checkout.Money{AmountMinor: 500, Currency: "INR"}, ObjectReference: "order_capture",
	})
	if err != nil {
		t.Fatal(err)
	}
	if disposition, err := reducer.Apply(captured); err != nil || disposition != checkout.EvidenceApplied {
		t.Fatalf("capture disposition = %q error = %v", disposition, err)
	}
	if _, err := reducer.Apply(failed); err == nil {
		t.Fatal("conflicting duplicate event identity was accepted")
	}
	if state := reducer.State(); state.Outcome != checkout.OutcomeCaptured || state.PaymentReference != "pay_capture" {
		t.Fatalf("conflict changed accepted state: %+v", state)
	}
}

func parseConvergenceEvent(t *testing.T, adapter *Adapter, eventID, eventType, paymentID string, createdAt int64) checkout.ProviderObservation {
	t.Helper()
	var raw []byte
	switch eventType {
	case "order.paid":
		raw = []byte(fmt.Sprintf(`{"entity":"event","account_id":"acc_billmesh","event":"order.paid","payload":{"payment":{"entity":{"id":%q,"entity":"payment","order_id":"order_capture","status":"captured","amount":500,"currency":"INR"}},"order":{"entity":{"id":"order_capture","entity":"order","status":"paid","amount":500,"currency":"INR"}}},"created_at":%d}`, paymentID, createdAt))
	case "payment.failed":
		raw = []byte(fmt.Sprintf(`{"entity":"event","account_id":"acc_billmesh","event":"payment.failed","payload":{"payment":{"entity":{"id":%q,"entity":"payment","order_id":"order_capture","status":"failed","amount":500,"currency":"INR"}}},"created_at":%d}`, paymentID, createdAt))
	default:
		raw = []byte(fmt.Sprintf(`{"entity":"event","account_id":"acc_billmesh","event":"payment.captured","payload":{"payment":{"entity":{"id":%q,"entity":"payment","order_id":"order_capture","status":"captured","amount":500,"currency":"INR"}}},"created_at":%d}`, paymentID, createdAt))
	}
	observation, err := adapter.ParseAndVerifyWebhook(context.Background(), checkout.WebhookRequest{
		Headers: map[string][]string{
			"X-Razorpay-Event-Id":  {eventID},
			"X-Razorpay-Signature": {testSignature(raw, "webhook-secret")},
		},
		Body: raw, ReceivedAt: adapterTestTime,
	})
	if err != nil {
		t.Fatal(err)
	}
	return observation
}
