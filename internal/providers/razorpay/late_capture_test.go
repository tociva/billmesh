package razorpay

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tociva/billmesh/internal/checkout"
)

func TestLateCaptureAfterExpiredOrCancelledUsesApprovedRefundPolicy(t *testing.T) {
	adapter := testAdapter("https://provider.invalid", nil)
	captured := parseConvergenceEvent(t, adapter, "evt_late_capture", "payment.captured", "pay_late", 300)
	expected := checkout.PaymentExpectation{
		Purpose: checkout.PurposeSubscriptionTransition, Identity: adapter.Identity(),
		Money: checkout.Money{AmountMinor: 500, Currency: "INR"}, ObjectReference: "order_capture",
	}
	paymentID := uuid.MustParse("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	terminalAt := time.Unix(200, 0).UTC()

	for _, terminal := range []checkout.PaymentOutcome{checkout.OutcomeExpired, checkout.OutcomeCancelled} {
		t.Run(string(terminal), func(t *testing.T) {
			reducer, err := checkout.RestoreEvidenceReducer(expected, checkout.PaymentEvidenceState{
				Outcome: terminal, TerminalProviderTime: terminalAt,
			})
			if err != nil {
				t.Fatal(err)
			}
			disposition, err := reducer.Apply(captured)
			if err != nil || disposition != checkout.EvidenceApplied {
				t.Fatalf("late capture disposition = %q error = %v", disposition, err)
			}
			state := reducer.State()
			if state.Outcome != checkout.OutcomeCaptured || !state.LateCapture || state.PaymentReference != "pay_late" ||
				!state.TerminalProviderTime.Equal(terminalAt) {
				t.Fatalf("late capture state = %+v", state)
			}

			automatic, err := checkout.PlanLateCaptureRefund(paymentID, expected, state, adapter.Capabilities())
			if err != nil {
				t.Fatal(err)
			}
			if automatic.IssueType != "late_capture" || automatic.RefundMode != checkout.LateCaptureAutomaticRefund ||
				automatic.RefundRequest == nil || automatic.RefundRequest.PaymentReference != "pay_late" ||
				automatic.RefundRequest.Money != expected.Money || automatic.RefundRequest.IdempotencyReference == "" ||
				automatic.ReopenResource || automatic.FulfilPaidPurpose {
				t.Fatalf("automatic refund plan = %+v", automatic)
			}
			repeated, err := checkout.PlanLateCaptureRefund(paymentID, expected, state, adapter.Capabilities())
			if err != nil || repeated.RefundRequest == nil ||
				repeated.RefundRequest.IdempotencyReference != automatic.RefundRequest.IdempotencyReference {
				t.Fatalf("refund idempotency changed: first=%+v repeated=%+v error=%v", automatic, repeated, err)
			}

			unsupported := adapter.Capabilities()
			unsupported.CanRefund = false
			operator, err := checkout.PlanLateCaptureRefund(paymentID, expected, state, unsupported)
			if err != nil {
				t.Fatal(err)
			}
			if operator.RefundMode != checkout.LateCaptureOperatorRefund || operator.RefundRequest != nil ||
				operator.IssueType != "late_capture" || operator.ReopenResource || operator.FulfilPaidPurpose {
				t.Fatalf("operator-assisted plan = %+v", operator)
			}
		})
	}
}

func TestUncertainAutomaticLateCaptureRefundEscalatesToOperator(t *testing.T) {
	adapter := testAdapter("https://provider.invalid", nil)
	expected := checkout.PaymentExpectation{
		Purpose: checkout.PurposeCreditPackPurchase, Identity: adapter.Identity(),
		Money: checkout.Money{AmountMinor: 500, Currency: "INR"}, ObjectReference: "order_capture",
	}
	state := checkout.PaymentEvidenceState{
		Outcome: checkout.OutcomeCaptured, PaymentReference: "pay_late", LateCapture: true,
		TerminalProviderTime: time.Unix(200, 0).UTC(),
	}
	plan, err := checkout.PlanLateCaptureRefund(uuid.New(), expected, state, adapter.Capabilities())
	if err != nil {
		t.Fatal(err)
	}
	escalated, err := checkout.EscalateUncertainLateCaptureRefund(plan, checkout.ProviderFailureUncertainCommit)
	if err != nil {
		t.Fatal(err)
	}
	if escalated.RefundMode != checkout.LateCaptureOperatorRefund || escalated.RefundRequest != nil ||
		escalated.Failure != checkout.ProviderFailureUncertainCommit || escalated.IssueType != "late_capture" ||
		escalated.ReopenResource || escalated.FulfilPaidPurpose {
		t.Fatalf("escalated plan = %+v", escalated)
	}
}
