package checkout

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// PaymentExpectation is loaded from Billmesh persistence, never from provider
// payloads. It is the authority against which adapter evidence is checked.
type PaymentExpectation struct {
	Purpose         Purpose
	Identity        AdapterIdentity
	Money           Money
	ObjectReference string
}

func (e PaymentExpectation) Validate() error {
	if !e.Purpose.Valid() {
		return errors.New("payment expectation requires a supported purpose")
	}
	if err := e.Identity.Validate(); err != nil {
		return err
	}
	if err := e.Money.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(e.ObjectReference) == "" {
		return errors.New("payment expectation requires a provider object reference")
	}
	return nil
}

// VerifiedCapture is the provider-neutral evidence passed to financial
// fulfilment after all adapter and persisted-expectation checks have succeeded.
type VerifiedCapture struct {
	Identity         AdapterIdentity
	ObjectReference  string
	PaymentReference string
	EventReference   string
	Money            Money
	OccurredAt       time.Time
	Verification     VerificationMethod
}

// CaptureFulfiller owns purpose-specific financial mutations. Provider
// adapters cannot select a fulfilment method; the persisted purpose does.
type CaptureFulfiller interface {
	FulfillSubscriptionTransition(context.Context, VerifiedCapture) error
	FulfillCreditPackPurchase(context.Context, VerifiedCapture) error
}

// ApplyCapturedObservation is the common capture gate used by webhook,
// confirmation-fetch, and reconciliation evidence paths.
func ApplyCapturedObservation(ctx context.Context, expected PaymentExpectation, observation ProviderObservation, fulfiller CaptureFulfiller) error {
	if err := expected.Validate(); err != nil {
		return err
	}
	if fulfiller == nil {
		return errors.New("capture fulfiller is required")
	}
	if !observation.Supported {
		return errors.New("provider observation is not a supported financial event")
	}
	if err := observation.Validate(expected.Identity, expected.Money); err != nil {
		return err
	}
	if observation.Outcome != OutcomeCaptured {
		return errors.New("provider observation is not a captured payment")
	}
	if observation.ObjectReference != expected.ObjectReference {
		return errors.New("provider observation object reference mismatch")
	}
	if strings.TrimSpace(observation.PaymentReference) == "" {
		return errors.New("captured provider observation requires a payment reference")
	}
	capture := VerifiedCapture{
		Identity: observation.Identity, ObjectReference: observation.ObjectReference,
		PaymentReference: observation.PaymentReference, EventReference: observation.EventReference,
		Money: observation.Money, OccurredAt: observation.OccurredAt, Verification: observation.Verification,
	}
	switch expected.Purpose {
	case PurposeSubscriptionTransition:
		return fulfiller.FulfillSubscriptionTransition(ctx, capture)
	case PurposeCreditPackPurchase:
		return fulfiller.FulfillCreditPackPurchase(ctx, capture)
	default:
		return errors.New("unsupported payment purpose")
	}
}

type EvidenceDisposition string

const (
	EvidenceApplied   EvidenceDisposition = "applied"
	EvidenceDuplicate EvidenceDisposition = "duplicate"
	EvidenceRedundant EvidenceDisposition = "redundant"
	EvidenceStale     EvidenceDisposition = "stale"
	EvidenceIgnored   EvidenceDisposition = "ignored"
)

// PaymentEvidenceState is the provider-neutral financial state derived from
// verified observations. LateCapture flags evidence that arrived after a
// terminal Billmesh state without discarding the financial fact of capture.
type PaymentEvidenceState struct {
	Outcome              PaymentOutcome
	PaymentReference     string
	LastEventReference   string
	LastProviderTime     time.Time
	TerminalProviderTime time.Time
	LateCapture          bool
}

// EvidenceReducer applies the approved monotonic precedence table. Its event
// identity map mirrors the durable provider-event uniqueness check used by the
// database layer and also detects conflicting event-ID reuse.
type EvidenceReducer struct {
	expected PaymentExpectation
	state    PaymentEvidenceState
	events   map[string]string
}

func NewEvidenceReducer(expected PaymentExpectation) (*EvidenceReducer, error) {
	return RestoreEvidenceReducer(expected, PaymentEvidenceState{Outcome: OutcomeCreated})
}

// RestoreEvidenceReducer starts reduction from the payment state loaded under
// a database lock. It allows local cancellation or expiry to participate in
// precedence without pretending those states came from a provider webhook.
func RestoreEvidenceReducer(expected PaymentExpectation, state PaymentEvidenceState) (*EvidenceReducer, error) {
	if err := expected.Validate(); err != nil {
		return nil, err
	}
	if !state.Outcome.Valid() || state.Outcome == OutcomeUnknown {
		return nil, errors.New("restored payment evidence state is invalid")
	}
	if (state.Outcome == OutcomeCaptured || state.Outcome == OutcomePartiallyRefunded || state.Outcome == OutcomeRefunded) &&
		strings.TrimSpace(state.PaymentReference) == "" {
		return nil, errors.New("restored captured or refunded state requires a payment reference")
	}
	if (state.Outcome == OutcomeFailed || state.Outcome == OutcomeCancelled || state.Outcome == OutcomeExpired) && state.TerminalProviderTime.IsZero() {
		return nil, errors.New("restored terminal state requires its terminal time")
	}
	return &EvidenceReducer{
		expected: expected,
		state:    state,
		events:   make(map[string]string),
	}, nil
}

func (r *EvidenceReducer) State() PaymentEvidenceState {
	if r == nil {
		return PaymentEvidenceState{}
	}
	return r.state
}

func (r *EvidenceReducer) Apply(observation ProviderObservation) (disposition EvidenceDisposition, err error) {
	if r == nil {
		return "", errors.New("evidence reducer is required")
	}
	if !observation.Supported {
		return EvidenceIgnored, nil
	}
	if err := observation.Validate(r.expected.Identity, r.expected.Money); err != nil {
		return "", err
	}
	if observation.ObjectReference != r.expected.ObjectReference {
		return "", errors.New("provider observation object reference mismatch")
	}
	fingerprint := observationFingerprint(observation)
	if observation.EventReference != "" {
		if existing, found := r.events[observation.EventReference]; found {
			if existing != fingerprint {
				return "", errors.New("provider event identity was reused with conflicting evidence")
			}
			return EvidenceDuplicate, nil
		}
		defer func() {
			if err == nil {
				r.events[observation.EventReference] = fingerprint
			}
		}()
	}

	current := r.state.Outcome
	switch observation.Outcome {
	case OutcomeCaptured:
		if strings.TrimSpace(observation.PaymentReference) == "" {
			return "", errors.New("captured evidence requires a payment reference")
		}
		if current == OutcomeCaptured || current == OutcomePartiallyRefunded || current == OutcomeRefunded {
			if r.state.PaymentReference != observation.PaymentReference {
				return "", errors.New("multiple payment references claimed capture for one provider object")
			}
			return EvidenceRedundant, nil
		}
		late := current == OutcomeFailed || current == OutcomeCancelled || current == OutcomeExpired
		r.state = PaymentEvidenceState{
			Outcome: OutcomeCaptured, PaymentReference: observation.PaymentReference,
			LastEventReference: observation.EventReference, LastProviderTime: observation.OccurredAt,
			TerminalProviderTime: r.state.TerminalProviderTime, LateCapture: late,
		}
		return EvidenceApplied, nil

	case OutcomeAuthorized, OutcomePending:
		if current == OutcomeCaptured || current == OutcomePartiallyRefunded || current == OutcomeRefunded ||
			current == OutcomeFailed || current == OutcomeCancelled || current == OutcomeExpired {
			return EvidenceStale, nil
		}
		if current == OutcomeAuthorized && observation.Outcome == OutcomePending {
			return EvidenceStale, nil
		}
		r.applyState(observation)
		return EvidenceApplied, nil

	case OutcomeFailed:
		if observation.Retryable {
			return EvidenceIgnored, nil
		}
		if current == OutcomeCaptured || current == OutcomePartiallyRefunded || current == OutcomeRefunded {
			return EvidenceStale, nil
		}
		r.applyTerminalState(observation)
		return EvidenceApplied, nil

	case OutcomeCancelled, OutcomeExpired:
		if current == OutcomeCaptured || current == OutcomePartiallyRefunded || current == OutcomeRefunded {
			return EvidenceStale, nil
		}
		r.applyTerminalState(observation)
		return EvidenceApplied, nil

	case OutcomeCreated:
		if current == OutcomeCreated {
			return EvidenceRedundant, nil
		}
		return EvidenceStale, nil

	case OutcomePartiallyRefunded, OutcomeRefunded:
		if current != OutcomeCaptured && current != OutcomePartiallyRefunded && current != OutcomeRefunded {
			return "", errors.New("refund evidence requires an accepted capture")
		}
		if r.state.PaymentReference != "" && observation.PaymentReference != r.state.PaymentReference {
			return "", errors.New("refund evidence does not match captured payment")
		}
		r.applyState(observation)
		return EvidenceApplied, nil

	case OutcomeUnknown:
		return EvidenceIgnored, nil
	default:
		return "", fmt.Errorf("unsupported provider outcome %q", observation.Outcome)
	}
}

func (r *EvidenceReducer) applyState(observation ProviderObservation) {
	r.state.Outcome = observation.Outcome
	if observation.PaymentReference != "" {
		r.state.PaymentReference = observation.PaymentReference
	}
	r.state.LastEventReference = observation.EventReference
	r.state.LastProviderTime = observation.OccurredAt
}

func (r *EvidenceReducer) applyTerminalState(observation ProviderObservation) {
	r.applyState(observation)
	r.state.TerminalProviderTime = observation.OccurredAt
}

func observationFingerprint(observation ProviderObservation) string {
	value := strings.Join([]string{
		observation.Identity.Provider, observation.Identity.Environment, observation.Identity.MerchantAccount,
		observation.ProviderEventType, observation.ObjectReference, observation.PaymentReference,
		observation.RefundReference, string(observation.Outcome),
		fmt.Sprintf("%d", observation.Money.AmountMinor), observation.Money.Currency,
		observation.OccurredAt.UTC().Format(time.RFC3339Nano), fmt.Sprintf("%t", observation.Retryable),
	}, "\x00")
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

type LateCaptureRefundMode string

const (
	LateCaptureAutomaticRefund LateCaptureRefundMode = "automatic_refund"
	LateCaptureOperatorRefund  LateCaptureRefundMode = "operator_assisted_refund"
)

// LateCapturePlan never authorizes fulfilment or reopens a terminal payable
// resource. It describes the reconciliation issue and safe refund workflow.
type LateCapturePlan struct {
	IssueType         string
	RefundMode        LateCaptureRefundMode
	RefundRequest     *RefundRequest
	ReopenResource    bool
	FulfilPaidPurpose bool
	Failure           ProviderFailure
}

func PlanLateCaptureRefund(paymentID uuid.UUID, expected PaymentExpectation, state PaymentEvidenceState, capabilities AdapterCapabilities) (LateCapturePlan, error) {
	if paymentID == uuid.Nil {
		return LateCapturePlan{}, errors.New("late capture requires a Billmesh payment identifier")
	}
	if err := expected.Validate(); err != nil {
		return LateCapturePlan{}, err
	}
	if state.Outcome != OutcomeCaptured || !state.LateCapture || strings.TrimSpace(state.PaymentReference) == "" {
		return LateCapturePlan{}, errors.New("late capture refund requires accepted late-capture evidence")
	}
	plan := LateCapturePlan{IssueType: "late_capture", RefundMode: LateCaptureOperatorRefund}
	if capabilities.Enabled && capabilities.CanRefund {
		plan.RefundMode = LateCaptureAutomaticRefund
		plan.RefundRequest = &RefundRequest{
			PaymentReference: state.PaymentReference,
			Money:            expected.Money,
			IdempotencyReference: deterministicLateCaptureRefundReference(
				paymentID, expected.Identity, state.PaymentReference,
			),
		}
	}
	return plan, nil
}

// EscalateUncertainLateCaptureRefund preserves the issue and switches to the
// audited operator workflow without producing another automatic refund call.
func EscalateUncertainLateCaptureRefund(plan LateCapturePlan, failure ProviderFailure) (LateCapturePlan, error) {
	if plan.IssueType != "late_capture" || plan.RefundMode != LateCaptureAutomaticRefund || plan.RefundRequest == nil {
		return LateCapturePlan{}, errors.New("only an automatic late-capture refund can be escalated")
	}
	if !failure.Valid() {
		return LateCapturePlan{}, errors.New("late-capture escalation requires a stable provider failure")
	}
	plan.RefundMode = LateCaptureOperatorRefund
	plan.RefundRequest = nil
	plan.Failure = failure
	return plan, nil
}

func deterministicLateCaptureRefundReference(paymentID uuid.UUID, identity AdapterIdentity, paymentReference string) string {
	value := strings.Join([]string{
		"late_capture", paymentID.String(), identity.Provider, identity.Environment,
		identity.MerchantAccount, paymentReference,
	}, "\x00")
	digest := sha256.Sum256([]byte(value))
	return "late_capture_" + hex.EncodeToString(digest[:16])
}
