package checkout

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Presentation is the only application-facing checkout presentation. Provider
// SDK and provider-hosted presentation details remain inside Billmesh.
type Presentation string

const PresentationRedirect Presentation = "redirect"

// Purpose identifies the Billmesh business operation that will be fulfilled by
// a verified capture. It is internal orchestration data, not provider input.
type Purpose string

var purposePattern = regexp.MustCompile(`^[a-z][a-z0-9]*(?:_[a-z0-9]+)*$`)

const (
	PurposeSubscriptionTransition Purpose = "subscription_transition"
	PurposeCreditPackPurchase     Purpose = "credit_pack_purchase"
)

func (p Purpose) Valid() bool {
	raw := string(p)
	return len(raw) >= 2 && len(raw) <= 64 && purposePattern.MatchString(raw)
}

// Status is the common lifecycle exposed by every paid Billmesh resource.
type Status string

const (
	StatusRequiresPayment Status = "requires_payment"
	StatusProcessing      Status = "processing"
	StatusCompleted       Status = "completed"
	StatusFailed          Status = "failed"
	StatusCancelled       Status = "cancelled"
	StatusExpired         Status = "expired"
)

func (s Status) Valid() bool {
	switch s {
	case StatusRequiresPayment, StatusProcessing, StatusCompleted, StatusFailed, StatusCancelled, StatusExpired:
		return true
	default:
		return false
	}
}

func (s Status) Final() bool {
	return s == StatusCompleted || s == StatusFailed || s == StatusCancelled || s == StatusExpired
}

// FailureCode is deliberately provider-neutral. Provider messages and codes
// are retained only in internal diagnostics and reconciliation records.
type FailureCode string

const (
	FailureCheckoutUnavailable       FailureCode = "checkout_unavailable"
	FailureCheckoutExpired           FailureCode = "checkout_expired"
	FailureCheckoutCancelled         FailureCode = "checkout_cancelled"
	FailurePaymentFailed             FailureCode = "payment_failed"
	FailurePaymentProcessingTimeout  FailureCode = "payment_processing_timeout"
	FailurePaymentVerificationFailed FailureCode = "payment_verification_failed"
	FailureProviderUnavailable       FailureCode = "provider_unavailable"
	FailureProviderInvalidResponse   FailureCode = "provider_invalid_response"
)

func (c FailureCode) Valid() bool {
	switch c {
	case FailureCheckoutUnavailable,
		FailureCheckoutExpired,
		FailureCheckoutCancelled,
		FailurePaymentFailed,
		FailurePaymentProcessingTimeout,
		FailurePaymentVerificationFailed,
		FailureProviderUnavailable,
		FailureProviderInvalidResponse:
		return true
	default:
		return false
	}
}

// HostedCheckout is the complete application-facing checkout contract. It
// intentionally contains no provider identity, key, object ID, SDK options, or
// callback fields.
type HostedCheckout struct {
	Presentation Presentation `json:"presentation"`
	URL          string       `json:"url"`
	ExpiresAt    time.Time    `json:"expires_at"`
	SuccessURL   string       `json:"success_url"`
	CancelURL    string       `json:"cancel_url"`
}

func NewHostedCheckout(checkoutURL string, expiresAt time.Time, successURL, cancelURL string) HostedCheckout {
	return HostedCheckout{
		Presentation: PresentationRedirect,
		URL:          checkoutURL,
		ExpiresAt:    expiresAt.UTC(),
		SuccessURL:   successURL,
		CancelURL:    cancelURL,
	}
}

func (c HostedCheckout) Validate() error {
	if c.Presentation != PresentationRedirect {
		return errors.New("checkout presentation must be redirect")
	}
	if c.ExpiresAt.IsZero() || c.ExpiresAt.Location() != time.UTC {
		return errors.New("checkout expiry must be a non-zero UTC timestamp")
	}
	for name, raw := range map[string]string{
		"url":         c.URL,
		"success_url": c.SuccessURL,
		"cancel_url":  c.CancelURL,
	} {
		parsed, err := url.Parse(raw)
		if err != nil || !parsed.IsAbs() || parsed.Host == "" {
			return fmt.Errorf("checkout %s must be an absolute URL", name)
		}
	}
	return nil
}

// Resource contains the common fields shared by every application-facing paid
// resource. Purpose-specific responses add their own immutable business fields.
type Resource struct {
	Status      Status          `json:"status"`
	FailureCode *FailureCode    `json:"failure_code"`
	Revision    int64           `json:"revision"`
	Checkout    *HostedCheckout `json:"checkout"`
}

func (r Resource) Validate(now time.Time) error {
	if !r.Status.Valid() {
		return errors.New("paid resource has an invalid status")
	}
	if r.Revision < 1 {
		return errors.New("paid resource revision must be positive")
	}
	if r.FailureCode != nil && !r.FailureCode.Valid() {
		return errors.New("paid resource has an invalid failure code")
	}
	if r.Status == StatusCompleted || r.Status == StatusProcessing || r.Status == StatusRequiresPayment {
		if r.FailureCode != nil {
			return errors.New("active or completed paid resource cannot have a failure code")
		}
	} else if r.FailureCode == nil {
		return errors.New("failed, cancelled, or expired paid resource requires a failure code")
	}
	if r.Checkout != PresentCheckout(r.Status, r.Checkout, now) {
		return errors.New("paid resource exposes checkout outside an active requires_payment state")
	}
	if r.Checkout != nil {
		return r.Checkout.Validate()
	}
	return nil
}

// ResourceETag is stable for one payable-resource revision and contains no
// provider or checkout-token material.
func ResourceETag(kind string, id uuid.UUID, revision int64) (string, error) {
	kind = strings.TrimSpace(kind)
	if kind == "" || id == uuid.Nil || revision < 1 {
		return "", errors.New("resource ETag requires kind, id, and positive revision")
	}
	if strings.ContainsAny(kind, "\"\\\r\n") {
		return "", errors.New("resource ETag kind contains invalid characters")
	}
	return fmt.Sprintf(`W/"%s:%s:%d"`, kind, id, revision), nil
}

// IfNoneMatch reports whether a conditional GET already has the current
// resource representation. RFC weak comparison is intentional for GET polling:
// representation revisions, not byte-for-byte transfer encoding, define
// freshness. Multiple validators and the wildcard are supported.
func IfNoneMatch(header, current string) bool {
	current = strings.TrimSpace(current)
	if current == "" {
		return false
	}
	normalize := func(value string) string {
		value = strings.TrimSpace(value)
		return strings.TrimSpace(strings.TrimPrefix(value, "W/"))
	}
	current = normalize(current)
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" || normalize(candidate) == current {
			return candidate != ""
		}
	}
	return false
}

// PollDelays defines the recommended foreground polling schedule. Consumers
// stop foreground polling after this sequence and may continue in the
// background no more frequently than every 30 seconds.
var PollDelays = [...]time.Duration{
	1 * time.Second,
	2 * time.Second,
	3 * time.Second,
	5 * time.Second,
	8 * time.Second,
	13 * time.Second,
	21 * time.Second,
}

// PresentCheckout returns checkout only while the resource is payable and its
// hosted URL remains usable. Processing and final resources are polled instead.
func PresentCheckout(status Status, checkout *HostedCheckout, now time.Time) *HostedCheckout {
	if status != StatusRequiresPayment || checkout == nil || !now.Before(checkout.ExpiresAt) {
		return nil
	}
	return checkout
}

// IdempotencyScope prevents a caller's key from colliding across trusted
// application, environment, account, product, operation, or paid purpose.
type IdempotencyScope struct {
	Application string
	Environment string
	AccountID   uuid.UUID
	ProductID   uuid.UUID
	Operation   string
	Purpose     Purpose
}

func (s IdempotencyScope) Validate() error {
	if strings.TrimSpace(s.Application) == "" || strings.TrimSpace(s.Environment) == "" {
		return errors.New("idempotency scope requires application and environment")
	}
	if s.AccountID == uuid.Nil || s.ProductID == uuid.Nil {
		return errors.New("idempotency scope requires account and product")
	}
	if strings.TrimSpace(s.Operation) == "" || !s.Purpose.Valid() {
		return errors.New("idempotency scope requires operation and a normalized purpose")
	}
	return nil
}

type canonicalField struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type canonicalRequest struct {
	Application string           `json:"application"`
	Environment string           `json:"environment"`
	AccountID   string           `json:"account_id"`
	ProductID   string           `json:"product_id"`
	Operation   string           `json:"operation"`
	Purpose     Purpose          `json:"purpose"`
	Fields      []canonicalField `json:"fields"`
}

// CanonicalRequestHash includes every trusted scope dimension and a sorted set
// of behavior-affecting request fields. Callers must include the subject and
// expanded success/cancel URLs in fields. Map iteration order cannot affect the
// result.
func CanonicalRequestHash(scope IdempotencyScope, fields map[string]string) (string, error) {
	if err := scope.Validate(); err != nil {
		return "", err
	}
	if len(fields) == 0 {
		return "", errors.New("canonical request requires behavior-affecting fields")
	}
	names := make([]string, 0, len(fields))
	for name := range fields {
		if strings.TrimSpace(name) == "" {
			return "", errors.New("canonical request field names cannot be empty")
		}
		names = append(names, name)
	}
	sort.Strings(names)
	ordered := make([]canonicalField, 0, len(names))
	for _, name := range names {
		ordered = append(ordered, canonicalField{Name: name, Value: fields[name]})
	}
	payload, err := json.Marshal(canonicalRequest{
		Application: scope.Application,
		Environment: scope.Environment,
		AccountID:   scope.AccountID.String(),
		ProductID:   scope.ProductID.String(),
		Operation:   scope.Operation,
		Purpose:     scope.Purpose,
		Fields:      ordered,
	})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(payload)
	return hex.EncodeToString(digest[:]), nil
}
