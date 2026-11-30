package checkout

import (
	"context"
	"errors"
	"strings"
	"time"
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
