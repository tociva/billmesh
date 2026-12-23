package checkout

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

const AdapterContractVersionV1 uint16 = 1

var providerNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// ProviderKey identifies configured adapter code. Merchant identity is part of
// AdapterIdentity and the persisted pin, but is never selected by a consumer.
type ProviderKey struct {
	Name        string
	Environment string
}

func (k ProviderKey) Validate() error {
	if !providerNamePattern.MatchString(k.Name) {
		return errors.New("provider name must use the normalized provider identifier format")
	}
	if strings.TrimSpace(k.Environment) == "" || len(k.Environment) > 64 {
		return errors.New("provider environment is required")
	}
	return nil
}

func (k ProviderKey) String() string {
	return k.Name + "/" + k.Environment
}

// AdapterIdentity is persisted before any provider mutation. Existing sessions
// resolve this exact identity and are unaffected by later selection changes.
type AdapterIdentity struct {
	Provider        string
	Environment     string
	MerchantAccount string
	ContractVersion uint16
}

func (i AdapterIdentity) Key() ProviderKey {
	return ProviderKey{Name: i.Provider, Environment: i.Environment}
}

func (i AdapterIdentity) Validate() error {
	if err := i.Key().Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(i.MerchantAccount) == "" || len(i.MerchantAccount) > 255 {
		return errors.New("provider merchant account is required")
	}
	if i.ContractVersion == 0 {
		return errors.New("adapter contract version must be positive")
	}
	return nil
}

// Money carries provider-neutral integer minor units and an ISO-style,
// uppercase, three-letter currency code.
type Money struct {
	AmountMinor int64
	Currency    string
}

func (m Money) Validate() error {
	if m.AmountMinor <= 0 {
		return errors.New("payment amount must be positive minor units")
	}
	if len(m.Currency) != 3 || m.Currency != strings.ToUpper(m.Currency) {
		return errors.New("payment currency must be a normalized uppercase three-letter code")
	}
	for _, char := range m.Currency {
		if char < 'A' || char > 'Z' {
			return errors.New("payment currency must contain only uppercase letters")
		}
	}
	return nil
}

// PaymentOutcome is the closed, provider-neutral financial observation set.
type PaymentOutcome string

const (
	OutcomeCreated           PaymentOutcome = "created"
	OutcomePending           PaymentOutcome = "pending"
	OutcomeAuthorized        PaymentOutcome = "authorized"
	OutcomeCaptured          PaymentOutcome = "captured"
	OutcomeFailed            PaymentOutcome = "failed"
	OutcomeCancelled         PaymentOutcome = "cancelled"
	OutcomeExpired           PaymentOutcome = "expired"
	OutcomePartiallyRefunded PaymentOutcome = "partially_refunded"
	OutcomeRefunded          PaymentOutcome = "refunded"
	OutcomeUnknown           PaymentOutcome = "unknown"
)

func (o PaymentOutcome) Valid() bool {
	switch o {
	case OutcomeCreated, OutcomePending, OutcomeAuthorized, OutcomeCaptured,
		OutcomeFailed, OutcomeCancelled, OutcomeExpired, OutcomePartiallyRefunded,
		OutcomeRefunded, OutcomeUnknown:
		return true
	default:
		return false
	}
}

type VerificationMethod string

const (
	VerificationWebhookSignature VerificationMethod = "webhook_signature"
	VerificationProviderFetch    VerificationMethod = "provider_fetch"
)

// ProviderFailure is an internal, stable classification. Raw provider errors
// remain owned by the adapter and are deliberately absent from this type.
type ProviderFailure string

const (
	ProviderFailureTimeout             ProviderFailure = "timeout"
	ProviderFailureRateLimited         ProviderFailure = "rate_limited"
	ProviderFailureMalformedResponse   ProviderFailure = "malformed_response"
	ProviderFailureUncertainCommit     ProviderFailure = "uncertain_commit"
	ProviderFailureAuthentication      ProviderFailure = "authentication_failed"
	ProviderFailureUnavailable         ProviderFailure = "provider_unavailable"
	ProviderFailureUnsupportedCurrency ProviderFailure = "unsupported_currency"
	ProviderFailureDisabled            ProviderFailure = "provider_disabled"
	ProviderFailureInvalidWebhook      ProviderFailure = "invalid_webhook"
	ProviderFailureConflict            ProviderFailure = "provider_conflict"
	ProviderFailureNotFound            ProviderFailure = "provider_object_not_found"
)

func (c ProviderFailure) Valid() bool {
	switch c {
	case ProviderFailureTimeout, ProviderFailureRateLimited,
		ProviderFailureMalformedResponse, ProviderFailureUncertainCommit,
		ProviderFailureAuthentication, ProviderFailureUnavailable,
		ProviderFailureUnsupportedCurrency, ProviderFailureDisabled,
		ProviderFailureInvalidWebhook, ProviderFailureConflict,
		ProviderFailureNotFound:
		return true
	default:
		return false
	}
}

// AdapterError has a safe public string. Its raw cause is available only to
// internal error inspection through errors.Unwrap and is never serialized.
type AdapterError struct {
	operation string
	code      ProviderFailure
	retryable bool
	cause     error
}

func NewAdapterError(operation string, code ProviderFailure, retryable bool, cause error) error {
	return &AdapterError{operation: strings.TrimSpace(operation), code: code, retryable: retryable, cause: cause}
}

func (e *AdapterError) Error() string {
	if e == nil || !e.code.Valid() {
		return "payment provider operation failed"
	}
	if e.operation == "" {
		return "payment provider failed: " + string(e.code)
	}
	return fmt.Sprintf("payment provider %s failed: %s", e.operation, e.code)
}

func (e *AdapterError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

func (e *AdapterError) Code() ProviderFailure {
	if e == nil {
		return ""
	}
	return e.code
}

func (e *AdapterError) Retryable() bool {
	return e != nil && e.retryable
}

func PublicFailureForProvider(code ProviderFailure) FailureCode {
	switch code {
	case ProviderFailureTimeout, ProviderFailureRateLimited,
		ProviderFailureUnavailable, ProviderFailureDisabled:
		return FailureProviderUnavailable
	case ProviderFailureAuthentication, ProviderFailureMalformedResponse,
		ProviderFailureUncertainCommit, ProviderFailureInvalidWebhook,
		ProviderFailureConflict, ProviderFailureUnsupportedCurrency,
		ProviderFailureNotFound:
		return FailureProviderInvalidResponse
	default:
		return FailureCheckoutUnavailable
	}
}

type AdapterCapabilities struct {
	Enabled             bool
	SupportedCurrencies []string
	Features            []string
	CanCancel           bool
	CanRefund           bool
}

func (c AdapterCapabilities) Validate() error {
	seen := make(map[string]struct{}, len(c.SupportedCurrencies))
	for _, currency := range c.SupportedCurrencies {
		if err := (Money{AmountMinor: 1, Currency: currency}).Validate(); err != nil {
			return fmt.Errorf("invalid supported currency %q: %w", currency, err)
		}
		if _, exists := seen[currency]; exists {
			return fmt.Errorf("duplicate supported currency %q", currency)
		}
		seen[currency] = struct{}{}
	}
	for _, feature := range c.Features {
		if strings.TrimSpace(feature) == "" {
			return errors.New("adapter feature names cannot be empty")
		}
	}
	return nil
}

func (c AdapterCapabilities) SupportsCurrency(currency string) bool {
	for _, supported := range c.SupportedCurrencies {
		if supported == currency {
			return true
		}
	}
	return false
}

func (c AdapterCapabilities) SupportsFeatures(features []string) bool {
	available := make(map[string]struct{}, len(c.Features))
	for _, feature := range c.Features {
		available[feature] = struct{}{}
	}
	for _, feature := range features {
		if _, ok := available[feature]; !ok {
			return false
		}
	}
	return true
}

type AdapterReadiness struct {
	Healthy bool
	Code    ProviderFailure
}

func (r AdapterReadiness) Validate() error {
	if r.Healthy && r.Code != "" {
		return errors.New("healthy adapter readiness cannot have a failure code")
	}
	if !r.Healthy && !r.Code.Valid() {
		return errors.New("unhealthy adapter readiness requires a stable failure code")
	}
	return nil
}

type ProviderObjectRequest struct {
	SessionID          uuid.UUID
	PaymentID          uuid.UUID
	AccountID          uuid.UUID
	ProductID          uuid.UUID
	SubjectID          uuid.UUID
	Purpose            Purpose
	Money              Money
	OperationReference string
}

func (r ProviderObjectRequest) Validate() error {
	if r.SessionID == uuid.Nil || r.PaymentID == uuid.Nil || r.AccountID == uuid.Nil ||
		r.ProductID == uuid.Nil || r.SubjectID == uuid.Nil {
		return errors.New("provider object request requires all Billmesh identifiers")
	}
	if !r.Purpose.Valid() {
		return errors.New("provider object request requires a normalized purpose")
	}
	if strings.TrimSpace(r.OperationReference) == "" {
		return errors.New("provider object request requires an operation reference")
	}
	return r.Money.Validate()
}

type ProviderObject struct {
	ObjectReference      string
	IdempotencyReference string
	Outcome              PaymentOutcome
	Retryable            bool
}

type LaunchRequest struct {
	SessionID       uuid.UUID
	ObjectReference string
	Presentation    LaunchPresentation
}

// LaunchPresentation is trusted, snapshotted product presentation that an
// adapter may map into its provider-owned checkout UI.
type LaunchPresentation struct {
	DisplayName string
	LogoURL     string
	AccentColor string
	Description string
}

// HostedLaunchData is consumed only by the Billmesh-hosted checkout backend
// and browser. It must never be embedded in an application-facing Resource.
type HostedLaunchData struct {
	Mode    string
	Payload map[string]any
}

type WebhookRequest struct {
	Headers    map[string][]string
	Body       []byte
	ReceivedAt time.Time
}

type FetchRequest struct {
	ObjectReference string
}

type CancelRequest struct {
	ObjectReference      string
	IdempotencyReference string
}

type RefundRequest struct {
	PaymentReference     string
	Money                Money
	IdempotencyReference string
}

// ProviderInventoryRequest bounds an adapter-owned provider object scan. The
// adapter translates provider pagination and wire fields into normalized
// snapshots before reconciliation sees them.
type ProviderInventoryRequest struct {
	From time.Time
	To   time.Time
}

type ProviderObjectSnapshot struct {
	ObjectReference          string
	IdempotencyReference     string
	BillmeshPaymentReference string
	BillmeshAccountReference string
	BillmeshEnvironment      string
	OperationReference       string
	Money                    Money
	Outcome                  PaymentOutcome
	OccurredAt               time.Time
}

type ProviderRefundSnapshot struct {
	PaymentReference string
	RefundReference  string
	Money            Money
	Outcome          PaymentOutcome
	OccurredAt       time.Time
}

// ProviderObservation is validated again by generic orchestration against the
// persisted adapter pin and expected money before it may affect Billmesh state.
type ProviderObservation struct {
	Identity             AdapterIdentity
	ProviderEventType    string
	Supported            bool
	ObjectReference      string
	PaymentReference     string
	EventReference       string
	RefundReference      string
	Outcome              PaymentOutcome
	Retryable            bool
	Money                Money
	OccurredAt           time.Time
	Verification         VerificationMethod
	IdempotencyReference string
	Failure              ProviderFailure
}

func (o ProviderObservation) Validate(expected AdapterIdentity, expectedMoney Money) error {
	if o.Identity != expected {
		return errors.New("provider observation does not match the persisted adapter identity")
	}
	if !o.Outcome.Valid() {
		return errors.New("provider observation has an invalid outcome")
	}
	if err := o.Money.Validate(); err != nil {
		return err
	}
	if o.Money != expectedMoney {
		return errors.New("provider observation amount or currency mismatch")
	}
	if o.Verification != VerificationWebhookSignature && o.Verification != VerificationProviderFetch {
		return errors.New("provider observation is not verified")
	}
	if o.OccurredAt.IsZero() {
		return errors.New("provider observation requires an occurrence time")
	}
	if o.Failure != "" && !o.Failure.Valid() {
		return errors.New("provider observation has an invalid failure category")
	}
	return nil
}

// ProviderAdapter owns its credentials, provider HTTP client, raw errors, and
// provider-specific payloads. Generic checkout code sees only these types.
type ProviderAdapter interface {
	Identity() AdapterIdentity
	Capabilities() AdapterCapabilities
	Readiness(context.Context) AdapterReadiness
	CreateOrRecover(context.Context, ProviderObjectRequest) (ProviderObject, error)
	PrepareLaunch(context.Context, LaunchRequest) (HostedLaunchData, error)
	ParseAndVerifyWebhook(context.Context, WebhookRequest) (ProviderObservation, error)
	FetchPayment(context.Context, FetchRequest) (ProviderObservation, error)
	Cancel(context.Context, CancelRequest) (ProviderObservation, error)
	Refund(context.Context, RefundRequest) (ProviderObservation, error)
}

// ReconciliationAdapter is implemented by providers eligible for background
// recovery and financial reconciliation. Adding such a provider does not
// require worker changes; provider wire formats and pagination stay inside the
// adapter.
type ReconciliationAdapter interface {
	ProviderAdapter
	ListProviderObjects(context.Context, ProviderInventoryRequest) ([]ProviderObjectSnapshot, error)
	ListProviderRefunds(context.Context, string) ([]ProviderRefundSnapshot, error)
}

func sortedStrings(values []string) []string {
	result := append([]string(nil), values...)
	sort.Strings(result)
	return result
}
