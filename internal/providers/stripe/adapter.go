package stripe

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/tociva/billmesh/internal/checkout"
)

const (
	responseLimit = 1 << 20
	stripeJSURL   = "https://js.stripe.com/v3/"
)

// Config owns every Stripe credential and wire-level option. Generic checkout
// orchestration receives only the provider-neutral Adapter interface.
type Config struct {
	Enabled        bool
	Environment    string
	BaseURL        string
	SecretKey      string
	PublishableKey string
	WebhookSecret  string
	AccountID      string
	APIVersion     string
}

func (config Config) String() string {
	return fmt.Sprintf("enabled=%t environment=%s base_url=%s account_id=%s api_version=%s secret_key=[redacted] publishable_key=[redacted] webhook_secret=[redacted]",
		config.Enabled, config.Environment, config.BaseURL, config.AccountID, config.APIVersion)
}

func (config Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("enabled", config.Enabled),
		slog.String("environment", config.Environment),
		slog.String("base_url", config.BaseURL),
		slog.String("account_id", config.AccountID),
		slog.String("api_version", config.APIVersion),
		slog.String("secret_key", "[redacted]"),
		slog.String("publishable_key", "[redacted]"),
		slog.String("webhook_secret", "[redacted]"),
	)
}

// Adapter is the non-production Stripe implementation used to prove the
// provider contract before Stripe is eligible for a rollout policy.
type Adapter struct {
	config Config
	client *http.Client
	now    func() time.Time
}

var _ checkout.ProviderAdapter = (*Adapter)(nil)

func New(config Config, client *http.Client) *Adapter {
	config.BaseURL = strings.TrimRight(strings.TrimSpace(config.BaseURL), "/")
	config.Environment = strings.TrimSpace(config.Environment)
	config.AccountID = strings.TrimSpace(config.AccountID)
	config.APIVersion = strings.TrimSpace(config.APIVersion)
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &Adapter{config: config, client: client, now: func() time.Time { return time.Now().UTC() }}
}

func (a *Adapter) Identity() checkout.AdapterIdentity {
	merchant := a.config.AccountID
	if merchant == "" {
		merchant = "unconfigured"
	}
	environment := a.config.Environment
	if environment == "" {
		environment = "unconfigured"
	}
	return checkout.AdapterIdentity{
		Provider: "stripe", Environment: environment, MerchantAccount: merchant,
		ContractVersion: checkout.AdapterContractVersionV1,
	}
}

func (a *Adapter) Capabilities() checkout.AdapterCapabilities {
	return checkout.AdapterCapabilities{
		Enabled:             a.config.Enabled && a.configured(),
		SupportedCurrencies: []string{"INR", "USD"},
		Features:            []string{"hosted_sdk", "webhooks", "reconciliation", "refunds"},
		CanCancel:           true,
		CanRefund:           true,
	}
}

func (a *Adapter) Readiness(context.Context) checkout.AdapterReadiness {
	if !a.config.Enabled || !a.configured() {
		return checkout.AdapterReadiness{Code: checkout.ProviderFailureDisabled}
	}
	return checkout.AdapterReadiness{Healthy: true}
}

func (a *Adapter) configured() bool {
	return a.config.BaseURL != "" && a.config.SecretKey != "" && a.config.PublishableKey != "" &&
		a.config.WebhookSecret != "" && a.config.AccountID != "" && a.config.APIVersion != ""
}

type paymentIntent struct {
	ID                 string            `json:"id"`
	Object             string            `json:"object"`
	Amount             int64             `json:"amount"`
	AmountReceived     int64             `json:"amount_received"`
	Currency           string            `json:"currency"`
	Status             string            `json:"status"`
	Created            int64             `json:"created"`
	ClientSecret       string            `json:"client_secret"`
	LatestCharge       string            `json:"latest_charge"`
	Metadata           map[string]string `json:"metadata"`
	CancellationReason string            `json:"cancellation_reason"`
	LastPaymentError   json.RawMessage   `json:"last_payment_error"`
}

func (a *Adapter) CreateOrRecover(ctx context.Context, request checkout.ProviderObjectRequest) (checkout.ProviderObject, error) {
	if err := request.Validate(); err != nil {
		return checkout.ProviderObject{}, checkout.NewAdapterError("create", checkout.ProviderFailureConflict, false, err)
	}
	if !a.config.Enabled || !a.configured() {
		return checkout.ProviderObject{}, checkout.NewAdapterError("create", checkout.ProviderFailureDisabled, false, nil)
	}
	if !a.Capabilities().SupportsCurrency(request.Money.Currency) {
		return checkout.ProviderObject{}, checkout.NewAdapterError("create", checkout.ProviderFailureUnsupportedCurrency, false, nil)
	}

	metadata := objectMetadata(request, a.config.Environment)
	form := url.Values{
		"amount":                             {strconv.FormatInt(request.Money.AmountMinor, 10)},
		"currency":                           {strings.ToLower(request.Money.Currency)},
		"automatic_payment_methods[enabled]": {"true"},
	}
	for key, value := range metadata {
		form.Set("metadata["+key+"]", value)
	}
	idempotencyKey := idempotencyReference(a.config.Environment, request.OperationReference)
	response, err := a.request(ctx, http.MethodPost, "/v1/payment_intents", strings.NewReader(form.Encode()), "create", idempotencyKey)
	if err != nil {
		return checkout.ProviderObject{}, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		drain(response.Body)
		return checkout.ProviderObject{}, classifyHTTP("create", response.StatusCode)
	}
	intent, err := decodeJSON[paymentIntent](response.Body)
	if err != nil {
		return checkout.ProviderObject{}, checkout.NewAdapterError("create", checkout.ProviderFailureMalformedResponse, false, err)
	}
	if err := validatePaymentIntent(intent, request.Money, metadata); err != nil {
		return checkout.ProviderObject{}, checkout.NewAdapterError("create", checkout.ProviderFailureMalformedResponse, false, err)
	}
	return checkout.ProviderObject{
		ObjectReference: intent.ID, IdempotencyReference: idempotencyKey,
		Outcome: mapPaymentIntentStatus(intent), Retryable: intent.Status != "succeeded" && intent.Status != "canceled",
	}, nil
}

func objectMetadata(request checkout.ProviderObjectRequest, environment string) map[string]string {
	return map[string]string{
		"billmesh_session_id":    request.SessionID.String(),
		"billmesh_payment_id":    request.PaymentID.String(),
		"billmesh_account_id":    request.AccountID.String(),
		"billmesh_product_id":    request.ProductID.String(),
		"billmesh_subject_id":    request.SubjectID.String(),
		"billmesh_purpose":       string(request.Purpose),
		"billmesh_environment":   environment,
		"billmesh_operation_ref": request.OperationReference,
	}
}

func idempotencyReference(environment, operationReference string) string {
	digest := sha256.Sum256([]byte(environment + "\x00" + operationReference))
	return "bm_" + hex.EncodeToString(digest[:])
}

func validatePaymentIntent(intent paymentIntent, expected checkout.Money, metadata map[string]string) error {
	if basicPaymentIntentValid(intent) != nil || intent.Amount != expected.AmountMinor || strings.ToUpper(intent.Currency) != expected.Currency {
		return errors.New("Stripe PaymentIntent does not match the Billmesh operation")
	}
	for key, value := range metadata {
		if intent.Metadata[key] != value {
			return fmt.Errorf("Stripe PaymentIntent metadata %s does not match", key)
		}
	}
	return nil
}

func (a *Adapter) PrepareLaunch(ctx context.Context, request checkout.LaunchRequest) (checkout.HostedLaunchData, error) {
	if !a.config.Enabled || !a.configured() {
		return checkout.HostedLaunchData{}, checkout.NewAdapterError("launch", checkout.ProviderFailureDisabled, false, nil)
	}
	if request.SessionID == uuid.Nil || !strings.HasPrefix(request.ObjectReference, "pi_") {
		return checkout.HostedLaunchData{}, checkout.NewAdapterError("launch", checkout.ProviderFailureConflict, false, nil)
	}
	intent, err := a.fetchIntent(ctx, request.ObjectReference, "launch")
	if err != nil {
		return checkout.HostedLaunchData{}, err
	}
	if intent.ClientSecret == "" || !strings.HasPrefix(intent.ClientSecret, intent.ID+"_secret_") {
		return checkout.HostedLaunchData{}, checkout.NewAdapterError("launch", checkout.ProviderFailureMalformedResponse, false, nil)
	}
	return checkout.HostedLaunchData{Mode: "stripe_elements", Payload: map[string]any{
		"publishable_key": a.config.PublishableKey,
		"client_secret":   intent.ClientSecret,
		"sdk_url":         stripeJSURL,
	}}, nil
}

func (a *Adapter) FetchPayment(ctx context.Context, request checkout.FetchRequest) (checkout.ProviderObservation, error) {
	if !strings.HasPrefix(request.ObjectReference, "pi_") {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("fetch", checkout.ProviderFailureConflict, false, nil)
	}
	intent, err := a.fetchIntent(ctx, request.ObjectReference, "fetch")
	if err != nil {
		return checkout.ProviderObservation{}, err
	}
	return a.intentObservation(intent, checkout.VerificationProviderFetch, "", ""), nil
}

func (a *Adapter) fetchIntent(ctx context.Context, reference, operation string) (paymentIntent, error) {
	response, err := a.request(ctx, http.MethodGet, "/v1/payment_intents/"+url.PathEscape(reference), nil, operation, "")
	if err != nil {
		return paymentIntent{}, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		drain(response.Body)
		return paymentIntent{}, classifyHTTP(operation, response.StatusCode)
	}
	intent, err := decodeJSON[paymentIntent](response.Body)
	if err != nil || intent.ID != reference || basicPaymentIntentValid(intent) != nil {
		return paymentIntent{}, checkout.NewAdapterError(operation, checkout.ProviderFailureMalformedResponse, false, err)
	}
	return intent, nil
}

func basicPaymentIntentValid(intent paymentIntent) error {
	if !strings.HasPrefix(intent.ID, "pi_") || intent.Object != "payment_intent" || intent.Amount <= 0 ||
		!stripeCurrencyValid(intent.Currency) || intent.Created <= 0 || mapPaymentIntentStatus(intent) == checkout.OutcomeUnknown ||
		intent.AmountReceived < 0 || intent.AmountReceived > intent.Amount ||
		intent.Status == "succeeded" && intent.AmountReceived != intent.Amount {
		return errors.New("invalid Stripe PaymentIntent")
	}
	return nil
}

func stripeCurrencyValid(currency string) bool {
	if len(currency) != 3 || currency != strings.ToLower(currency) {
		return false
	}
	for _, character := range currency {
		if character < 'a' || character > 'z' {
			return false
		}
	}
	return true
}

func (a *Adapter) intentObservation(intent paymentIntent, verification checkout.VerificationMethod, eventID, eventType string) checkout.ProviderObservation {
	outcome := mapPaymentIntentStatus(intent)
	retryable := outcome == checkout.OutcomeCreated || outcome == checkout.OutcomePending || outcome == checkout.OutcomeFailed
	return checkout.ProviderObservation{
		Identity: a.Identity(), ProviderEventType: eventType, Supported: eventType != "",
		ObjectReference: intent.ID, PaymentReference: intent.ID, EventReference: eventID,
		Outcome: outcome, Retryable: retryable,
		Money:      checkout.Money{AmountMinor: intent.Amount, Currency: strings.ToUpper(intent.Currency)},
		OccurredAt: time.Unix(intent.Created, 0).UTC(), Verification: verification,
	}
}

func mapPaymentIntentStatus(intent paymentIntent) checkout.PaymentOutcome {
	switch intent.Status {
	case "requires_payment_method":
		if len(intent.LastPaymentError) > 0 && string(intent.LastPaymentError) != "null" {
			return checkout.OutcomeFailed
		}
		return checkout.OutcomeCreated
	case "requires_confirmation", "requires_action", "processing":
		return checkout.OutcomePending
	case "requires_capture":
		return checkout.OutcomeAuthorized
	case "succeeded":
		return checkout.OutcomeCaptured
	case "canceled":
		return checkout.OutcomeCancelled
	default:
		return checkout.OutcomeUnknown
	}
}

func (a *Adapter) Cancel(ctx context.Context, request checkout.CancelRequest) (checkout.ProviderObservation, error) {
	if !strings.HasPrefix(request.ObjectReference, "pi_") || strings.TrimSpace(request.IdempotencyReference) == "" {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("cancel", checkout.ProviderFailureConflict, false, nil)
	}
	response, err := a.request(ctx, http.MethodPost, "/v1/payment_intents/"+url.PathEscape(request.ObjectReference)+"/cancel",
		strings.NewReader(url.Values{}.Encode()), "cancel", request.IdempotencyReference)
	if err != nil {
		return checkout.ProviderObservation{}, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		drain(response.Body)
		return checkout.ProviderObservation{}, classifyHTTP("cancel", response.StatusCode)
	}
	intent, err := decodeJSON[paymentIntent](response.Body)
	if err != nil || intent.ID != request.ObjectReference || basicPaymentIntentValid(intent) != nil || intent.Status != "canceled" {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("cancel", checkout.ProviderFailureMalformedResponse, false, err)
	}
	observation := a.intentObservation(intent, checkout.VerificationProviderFetch, "", "")
	observation.IdempotencyReference = request.IdempotencyReference
	return observation, nil
}

type refund struct {
	ID            string `json:"id"`
	Object        string `json:"object"`
	PaymentIntent string `json:"payment_intent"`
	Amount        int64  `json:"amount"`
	Currency      string `json:"currency"`
	Status        string `json:"status"`
	Created       int64  `json:"created"`
}

func (a *Adapter) Refund(ctx context.Context, request checkout.RefundRequest) (checkout.ProviderObservation, error) {
	if !strings.HasPrefix(request.PaymentReference, "pi_") || request.Money.Validate() != nil || strings.TrimSpace(request.IdempotencyReference) == "" {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("refund", checkout.ProviderFailureConflict, false, nil)
	}
	form := url.Values{
		"payment_intent": {request.PaymentReference},
		"amount":         {strconv.FormatInt(request.Money.AmountMinor, 10)},
		"metadata[billmesh_idempotency_reference]": {request.IdempotencyReference},
	}
	response, err := a.request(ctx, http.MethodPost, "/v1/refunds", strings.NewReader(form.Encode()), "refund", request.IdempotencyReference)
	if err != nil {
		return checkout.ProviderObservation{}, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		drain(response.Body)
		return checkout.ProviderObservation{}, classifyHTTP("refund", response.StatusCode)
	}
	value, err := decodeJSON[refund](response.Body)
	if err != nil || !strings.HasPrefix(value.ID, "re_") || value.Object != "refund" || value.PaymentIntent != request.PaymentReference ||
		value.Amount != request.Money.AmountMinor || strings.ToUpper(value.Currency) != request.Money.Currency || value.Created <= 0 {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("refund", checkout.ProviderFailureMalformedResponse, false, err)
	}
	outcome := checkout.OutcomeUnknown
	switch value.Status {
	case "pending", "requires_action":
		outcome = checkout.OutcomePending
	case "succeeded":
		outcome = checkout.OutcomeRefunded
	case "failed", "canceled":
		outcome = checkout.OutcomeFailed
	}
	if outcome == checkout.OutcomeUnknown {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("refund", checkout.ProviderFailureMalformedResponse, false, nil)
	}
	return checkout.ProviderObservation{
		Identity: a.Identity(), PaymentReference: value.PaymentIntent, RefundReference: value.ID,
		Outcome: outcome, Retryable: outcome == checkout.OutcomePending || outcome == checkout.OutcomeFailed,
		Money: request.Money, OccurredAt: time.Unix(value.Created, 0).UTC(),
		Verification: checkout.VerificationProviderFetch, IdempotencyReference: request.IdempotencyReference,
	}, nil
}

func (a *Adapter) request(ctx context.Context, method, path string, body io.Reader, operation, idempotencyKey string) (*http.Response, error) {
	if !a.config.Enabled || !a.configured() {
		return nil, checkout.NewAdapterError(operation, checkout.ProviderFailureDisabled, false, nil)
	}
	request, err := http.NewRequestWithContext(ctx, method, a.config.BaseURL+path, body)
	if err != nil {
		return nil, checkout.NewAdapterError(operation, checkout.ProviderFailureConflict, false, err)
	}
	request.Header.Set("Authorization", "Bearer "+a.config.SecretKey)
	request.Header.Set("Stripe-Version", a.config.APIVersion)
	if body != nil {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if idempotencyKey != "" {
		request.Header.Set("Idempotency-Key", idempotencyKey)
	}
	response, err := a.client.Do(request)
	if err != nil {
		code := checkout.ProviderFailureUnavailable
		var networkError net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &networkError) && networkError.Timeout() {
			code = checkout.ProviderFailureTimeout
		}
		return nil, checkout.NewAdapterError(operation, code, true, err)
	}
	return response, nil
}

func classifyHTTP(operation string, status int) error {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return checkout.NewAdapterError(operation, checkout.ProviderFailureAuthentication, false, nil)
	case status == http.StatusTooManyRequests:
		return checkout.NewAdapterError(operation, checkout.ProviderFailureRateLimited, true, nil)
	case status == http.StatusNotFound:
		return checkout.NewAdapterError(operation, checkout.ProviderFailureNotFound, false, nil)
	case status == http.StatusConflict:
		return checkout.NewAdapterError(operation, checkout.ProviderFailureConflict, false, nil)
	case status >= 500:
		return checkout.NewAdapterError(operation, checkout.ProviderFailureUnavailable, true, nil)
	case status >= 400:
		return checkout.NewAdapterError(operation, checkout.ProviderFailureMalformedResponse, false, nil)
	default:
		return checkout.NewAdapterError(operation, checkout.ProviderFailureConflict, false, nil)
	}
}

func decodeJSON[T any](reader io.Reader) (T, error) {
	var value T
	decoder := json.NewDecoder(io.LimitReader(reader, responseLimit))
	if err := decoder.Decode(&value); err != nil {
		return value, err
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		return value, errors.New("provider response contains trailing JSON")
	}
	return value, nil
}

func drain(reader io.Reader) {
	_, _ = io.Copy(io.Discard, io.LimitReader(reader, 32<<10))
}
