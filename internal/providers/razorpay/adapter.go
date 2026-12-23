package razorpay

import (
	"bytes"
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
	createAttempts = 3
	recoveryPages  = 5
	recoveryCount  = 100
	responseLimit  = 1 << 20
)

// Config contains all Razorpay-specific material. It is deliberately owned by
// this package so generic checkout orchestration never handles credentials.
type Config struct {
	Enabled                        bool
	Environment                    string
	BaseURL                        string
	KeyID                          string
	KeySecret                      string
	WebhookSecret                  string
	AccountID                      string
	PreviousWebhookSecret          string
	PreviousWebhookSecretExpiresAt *time.Time
}

func (config Config) String() string {
	return fmt.Sprintf("enabled=%t environment=%s base_url=%s key_id=%s account_id=%s key_secret=[redacted] webhook_secret=[redacted] previous_webhook_secret=[redacted]",
		config.Enabled, config.Environment, config.BaseURL, config.KeyID, config.AccountID)
}

func (config Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("enabled", config.Enabled),
		slog.String("environment", config.Environment),
		slog.String("base_url", config.BaseURL),
		slog.String("key_id", config.KeyID),
		slog.String("account_id", config.AccountID),
		slog.String("key_secret", "[redacted]"),
		slog.String("webhook_secret", "[redacted]"),
		slog.String("previous_webhook_secret", "[redacted]"),
	)
}

// Adapter implements the provider-neutral checkout contract for Razorpay.
// Provider-specific wire structures and errors never escape this package.
type Adapter struct {
	config          Config
	client          *http.Client
	now             func() time.Time
	requestObserver func(string, *http.Response, error, time.Duration)
}

var _ checkout.ProviderAdapter = (*Adapter)(nil)

func New(config Config, client *http.Client) *Adapter {
	config.BaseURL = strings.TrimRight(strings.TrimSpace(config.BaseURL), "/")
	config.Environment = strings.TrimSpace(config.Environment)
	config.AccountID = strings.TrimSpace(config.AccountID)
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &Adapter{config: config, client: client, now: func() time.Time { return time.Now().UTC() }}
}

func (a *Adapter) Environment() string { return a.config.Environment }
func (a *Adapter) PublicKey() string   { return a.config.KeyID }
func (a *Adapter) AccountID() string   { return a.config.AccountID }

func (a *Adapter) WebhookConfigured() bool {
	return a.config.WebhookSecret != "" && a.config.AccountID != ""
}

func (a *Adapter) SetRequestObserver(observer func(string, *http.Response, error, time.Duration)) {
	a.requestObserver = observer
}

// Do owns provider URL construction, authentication, and network execution.
// Callers may temporarily decode legacy response shapes while those operations
// are migrated behind the typed adapter methods.
func (a *Adapter) Do(ctx context.Context, operation, method, path string, body io.Reader) (*http.Response, error) {
	return a.request(ctx, method, path, body, operation)
}

func (a *Adapter) VerifyCheckoutSignature(orderID, paymentID, signature string) bool {
	return VerifyCheckoutSignature(orderID, paymentID, signature, a.config.KeySecret)
}

func (a *Adapter) VerifyWebhookSignature(raw []byte, signature string, now time.Time) bool {
	return verifyWebhookSignature(raw, signature, a.config, now)
}

func (a *Adapter) Identity() checkout.AdapterIdentity {
	merchant := a.config.AccountID
	if merchant == "" {
		merchant = a.config.KeyID
	}
	if merchant == "" {
		merchant = "unconfigured"
	}
	environment := a.config.Environment
	if environment == "" {
		environment = "unconfigured"
	}
	return checkout.AdapterIdentity{
		Provider: "razorpay", Environment: environment, MerchantAccount: merchant,
		ContractVersion: checkout.AdapterContractVersionV1,
	}
}

func (a *Adapter) Capabilities() checkout.AdapterCapabilities {
	return checkout.AdapterCapabilities{
		Enabled: a.config.Enabled && a.configured(), SupportedCurrencies: []string{"INR"},
		Features: []string{"hosted_sdk", "webhooks", "reconciliation", "refunds"}, CanRefund: true,
	}
}

func (a *Adapter) Readiness(context.Context) checkout.AdapterReadiness {
	if !a.config.Enabled || !a.configured() {
		return checkout.AdapterReadiness{Code: checkout.ProviderFailureDisabled}
	}
	return checkout.AdapterReadiness{Healthy: true}
}

func (a *Adapter) configured() bool {
	return a.config.BaseURL != "" && a.config.KeyID != "" && a.config.KeySecret != "" && a.config.WebhookSecret != ""
}

type orderRequest struct {
	Amount   int64             `json:"amount"`
	Currency string            `json:"currency"`
	Receipt  string            `json:"receipt"`
	Notes    map[string]string `json:"notes"`
}

type order struct {
	ID         string            `json:"id"`
	Entity     string            `json:"entity"`
	Amount     int64             `json:"amount"`
	AmountPaid int64             `json:"amount_paid"`
	AmountDue  int64             `json:"amount_due"`
	Currency   string            `json:"currency"`
	Receipt    string            `json:"receipt"`
	Status     string            `json:"status"`
	Attempts   int               `json:"attempts"`
	Notes      map[string]string `json:"notes"`
	CreatedAt  int64             `json:"created_at"`
}

type orderExpectation struct {
	request   checkout.ProviderObjectRequest
	receipt   string
	createdAt time.Time
}

func (e orderExpectation) notes(environment string) map[string]string {
	return map[string]string{
		"billmesh_session_id":    e.request.SessionID.String(),
		"billmesh_payment_id":    e.request.PaymentID.String(),
		"billmesh_account_id":    e.request.AccountID.String(),
		"billmesh_product_id":    e.request.ProductID.String(),
		"billmesh_subject_id":    e.request.SubjectID.String(),
		"billmesh_purpose":       string(e.request.Purpose),
		"billmesh_environment":   environment,
		"billmesh_operation_ref": e.request.OperationReference,
	}
}

func Receipt(environment, operationReference string) string {
	digest := sha256.Sum256([]byte(environment + "\x00" + operationReference))
	return "bm_" + hex.EncodeToString(digest[:16])
}

func (a *Adapter) CreateOrRecover(ctx context.Context, request checkout.ProviderObjectRequest) (checkout.ProviderObject, error) {
	return a.CreateOrRecoverAt(ctx, request, a.now())
}

func (a *Adapter) CreateOrRecoverAt(ctx context.Context, request checkout.ProviderObjectRequest, createdAt time.Time) (checkout.ProviderObject, error) {
	return a.createOrRecoverAt(ctx, request, createdAt, false)
}

// RecoverOrCreateAt is used after Billmesh has already attempted this persisted
// payment operation. It avoids repeating a provider mutation when the earlier
// attempt committed remotely but its response or local attachment failed.
func (a *Adapter) RecoverOrCreateAt(ctx context.Context, request checkout.ProviderObjectRequest, createdAt time.Time) (checkout.ProviderObject, error) {
	return a.createOrRecoverAt(ctx, request, createdAt, true)
}

func (a *Adapter) createOrRecoverAt(ctx context.Context, request checkout.ProviderObjectRequest, createdAt time.Time, recoverFirst bool) (checkout.ProviderObject, error) {
	if err := request.Validate(); err != nil {
		return checkout.ProviderObject{}, checkout.NewAdapterError("create", checkout.ProviderFailureConflict, false, err)
	}
	if !a.config.Enabled || !a.configured() {
		return checkout.ProviderObject{}, checkout.NewAdapterError("create", checkout.ProviderFailureDisabled, false, nil)
	}
	if request.Money.Currency != "INR" {
		return checkout.ProviderObject{}, checkout.NewAdapterError("create", checkout.ProviderFailureUnsupportedCurrency, false, nil)
	}
	if createdAt.IsZero() {
		createdAt = a.now()
	}
	expected := orderExpectation{request: request, receipt: Receipt(a.config.Environment, request.OperationReference), createdAt: createdAt.UTC()}
	if recoverFirst {
		recovered, err := a.recoverOrder(ctx, expected)
		if err == nil {
			return providerObject(recovered, expected.receipt), nil
		}
		var adapterErr *checkout.AdapterError
		if !errors.As(err, &adapterErr) || adapterErr.Code() != checkout.ProviderFailureNotFound {
			return checkout.ProviderObject{}, err
		}
	}
	created, err := a.createOrRecoverOrder(ctx, expected)
	if err != nil {
		return checkout.ProviderObject{}, err
	}
	return providerObject(created, expected.receipt), nil
}

func providerObject(created order, receipt string) checkout.ProviderObject {
	return checkout.ProviderObject{
		ObjectReference: created.ID, IdempotencyReference: receipt,
		Outcome: checkout.OutcomeCreated, Retryable: true,
	}
}

func (a *Adapter) createOrRecoverOrder(ctx context.Context, expected orderExpectation) (order, error) {
	var lastErr error
	for attempt := 0; attempt < createAttempts; attempt++ {
		created, err := a.createOrder(ctx, expected)
		if err == nil {
			return created, nil
		}
		lastErr = err
		var adapterErr *checkout.AdapterError
		if errors.As(err, &adapterErr) && !adapterErr.Retryable() {
			// A malformed or rejected response is not evidence that the provider
			// committed the expected object. Surface it on this attempt; a later
			// idempotent retry may recover the stored object after provider behavior
			// returns to normal. Conflicts can represent an already-committed receipt,
			// so they remain eligible for immediate deterministic recovery.
			if adapterErr.Code() == checkout.ProviderFailureConflict {
				if recovered, recoveryErr := a.recoverOrder(ctx, expected); recoveryErr == nil {
					return recovered, nil
				}
			}
			return order{}, err
		}
		if recovered, recoveryErr := a.recoverOrder(ctx, expected); recoveryErr == nil {
			return recovered, nil
		}
		if attempt+1 < createAttempts {
			timer := time.NewTimer(time.Duration(50*(1<<attempt)) * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return order{}, checkout.NewAdapterError("create", checkout.ProviderFailureTimeout, true, ctx.Err())
			case <-timer.C:
			}
		}
	}
	return order{}, lastErr
}

func (a *Adapter) createOrder(ctx context.Context, expected orderExpectation) (order, error) {
	payload, err := json.Marshal(orderRequest{
		Amount: expected.request.Money.AmountMinor, Currency: expected.request.Money.Currency,
		Receipt: expected.receipt, Notes: expected.notes(a.config.Environment),
	})
	if err != nil {
		return order{}, checkout.NewAdapterError("create", checkout.ProviderFailureMalformedResponse, false, err)
	}
	response, err := a.request(ctx, http.MethodPost, "/v1/orders", bytes.NewReader(payload), "create")
	if err != nil {
		return order{}, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		drain(response.Body)
		return order{}, classifyHTTP("create", response.StatusCode)
	}
	created, err := decodeJSON[order](response.Body)
	if err != nil || validateOrder(created, expected, a.config.Environment) != nil {
		return order{}, checkout.NewAdapterError("create", checkout.ProviderFailureMalformedResponse, false, err)
	}
	return created, nil
}

func (a *Adapter) recoverOrder(ctx context.Context, expected orderExpectation) (order, error) {
	from := expected.createdAt.Add(-time.Minute).Unix()
	to := a.now().Add(time.Minute).Unix()
	var match *order
	for page := 0; page < recoveryPages; page++ {
		query := url.Values{
			"from": {strconv.FormatInt(from, 10)}, "to": {strconv.FormatInt(to, 10)},
			"count": {strconv.Itoa(recoveryCount)}, "skip": {strconv.Itoa(page * recoveryCount)},
		}
		response, err := a.request(ctx, http.MethodGet, "/v1/orders?"+query.Encode(), nil, "recover")
		if err != nil {
			return order{}, err
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			response.Body.Close()
			return order{}, classifyHTTP("recover", response.StatusCode)
		}
		collection, decodeErr := decodeJSON[struct {
			Entity string  `json:"entity"`
			Count  int     `json:"count"`
			Items  []order `json:"items"`
		}](response.Body)
		response.Body.Close()
		if decodeErr != nil || collection.Entity != "collection" || collection.Count != len(collection.Items) {
			return order{}, checkout.NewAdapterError("recover", checkout.ProviderFailureMalformedResponse, false, decodeErr)
		}
		for index := range collection.Items {
			candidate := collection.Items[index]
			if candidate.Receipt != expected.receipt {
				continue
			}
			if err := validateOrder(candidate, expected, a.config.Environment); err != nil {
				return order{}, checkout.NewAdapterError("recover", checkout.ProviderFailureConflict, false, err)
			}
			if match != nil && match.ID != candidate.ID {
				return order{}, checkout.NewAdapterError("recover", checkout.ProviderFailureConflict, false, errors.New("multiple orders matched receipt"))
			}
			copy := candidate
			match = &copy
		}
		if len(collection.Items) < recoveryCount {
			break
		}
	}
	if match == nil {
		return order{}, checkout.NewAdapterError("recover", checkout.ProviderFailureNotFound, false, errors.New("order not found"))
	}
	return *match, nil
}

func validateOrder(candidate order, expected orderExpectation, environment string) error {
	money := expected.request.Money
	if !strings.HasPrefix(candidate.ID, "order_") || candidate.Entity != "order" || candidate.Amount != money.AmountMinor ||
		candidate.AmountPaid != 0 || candidate.AmountDue != money.AmountMinor || candidate.Currency != money.Currency ||
		candidate.Receipt != expected.receipt || candidate.Status != "created" || candidate.Attempts != 0 || candidate.CreatedAt <= 0 {
		return errors.New("provider order fields do not match Billmesh operation")
	}
	for key, value := range expected.notes(environment) {
		if candidate.Notes[key] != value {
			return fmt.Errorf("provider order note %s does not match", key)
		}
	}
	return nil
}

func (a *Adapter) PrepareLaunch(_ context.Context, request checkout.LaunchRequest) (checkout.HostedLaunchData, error) {
	if !a.config.Enabled || !a.configured() {
		return checkout.HostedLaunchData{}, checkout.NewAdapterError("launch", checkout.ProviderFailureDisabled, false, nil)
	}
	if request.SessionID == uuid.Nil || !strings.HasPrefix(request.ObjectReference, "order_") {
		return checkout.HostedLaunchData{}, checkout.NewAdapterError("launch", checkout.ProviderFailureConflict, false, nil)
	}
	payload := map[string]any{
		"key": a.config.KeyID, "order_id": request.ObjectReference,
	}
	if request.Presentation.DisplayName != "" {
		payload["name"] = request.Presentation.DisplayName
	}
	if request.Presentation.Description != "" {
		payload["description"] = request.Presentation.Description
	}
	if request.Presentation.AccentColor != "" {
		payload["theme"] = map[string]any{"color": request.Presentation.AccentColor}
	}
	if request.Presentation.LogoURL != "" {
		payload["image"] = request.Presentation.LogoURL
	}
	return checkout.HostedLaunchData{Mode: "razorpay_sdk", Payload: payload}, nil
}

type providerPayment struct {
	ID       string `json:"id"`
	Entity   string `json:"entity"`
	OrderID  string `json:"order_id"`
	Status   string `json:"status"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	Created  int64  `json:"created_at"`
}

func (a *Adapter) FetchPayment(ctx context.Context, request checkout.FetchRequest) (checkout.ProviderObservation, error) {
	if request.ObjectReference == "" {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("fetch", checkout.ProviderFailureConflict, false, nil)
	}
	var payment providerPayment
	if strings.HasPrefix(request.ObjectReference, "pay_") {
		response, err := a.request(ctx, http.MethodGet, "/v1/payments/"+url.PathEscape(request.ObjectReference), nil, "fetch")
		if err != nil {
			return checkout.ProviderObservation{}, err
		}
		defer response.Body.Close()
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			drain(response.Body)
			return checkout.ProviderObservation{}, classifyHTTP("fetch", response.StatusCode)
		}
		payment, err = decodeJSON[providerPayment](response.Body)
		if err != nil {
			return checkout.ProviderObservation{}, checkout.NewAdapterError("fetch", checkout.ProviderFailureMalformedResponse, false, err)
		}
		if payment.ID != request.ObjectReference || payment.OrderID == "" || mapPaymentStatus(payment.Status) == checkout.OutcomeUnknown {
			return checkout.ProviderObservation{}, checkout.NewAdapterError("fetch", checkout.ProviderFailureMalformedResponse, false, nil)
		}
	} else {
		response, err := a.request(ctx, http.MethodGet, "/v1/orders/"+url.PathEscape(request.ObjectReference)+"/payments", nil, "fetch")
		if err != nil {
			return checkout.ProviderObservation{}, err
		}
		defer response.Body.Close()
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			drain(response.Body)
			return checkout.ProviderObservation{}, classifyHTTP("fetch", response.StatusCode)
		}
		collection, decodeErr := decodeJSON[struct {
			Entity string            `json:"entity"`
			Count  int               `json:"count"`
			Items  []providerPayment `json:"items"`
		}](response.Body)
		if decodeErr != nil || collection.Entity != "collection" || collection.Count != len(collection.Items) {
			return checkout.ProviderObservation{}, checkout.NewAdapterError("fetch", checkout.ProviderFailureMalformedResponse, false, decodeErr)
		}
		if len(collection.Items) == 0 {
			return checkout.ProviderObservation{
				Identity: a.Identity(), ObjectReference: request.ObjectReference,
				Outcome: checkout.OutcomeUnknown, OccurredAt: a.now(), Verification: checkout.VerificationProviderFetch,
			}, nil
		}
		if err := validatePaymentCollection(collection.Items, request.ObjectReference); err != nil {
			return checkout.ProviderObservation{}, err
		}
		payment = preferredPayment(collection.Items)
	}
	if payment.ID == "" || payment.Entity != "payment" || payment.Amount <= 0 || payment.Currency == "" {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("fetch", checkout.ProviderFailureMalformedResponse, false, nil)
	}
	return a.paymentObservation(payment, checkout.VerificationProviderFetch, "", a.now()), nil
}

func validatePaymentCollection(payments []providerPayment, orderID string) error {
	captured := ""
	for _, payment := range payments {
		if payment.ID == "" || payment.Entity != "payment" || payment.OrderID != orderID ||
			payment.Amount <= 0 || payment.Currency == "" || mapPaymentStatus(payment.Status) == checkout.OutcomeUnknown {
			return checkout.NewAdapterError("fetch", checkout.ProviderFailureMalformedResponse, false, nil)
		}
		if payment.Status == "captured" {
			if captured != "" && captured != payment.ID {
				return checkout.NewAdapterError("fetch", checkout.ProviderFailureConflict, false, errors.New("multiple captured payments found for provider object"))
			}
			captured = payment.ID
		}
	}
	return nil
}

func preferredPayment(payments []providerPayment) providerPayment {
	rank := map[string]int{"captured": 5, "authorized": 4, "created": 3, "failed": 2, "refunded": 1}
	var selected providerPayment
	for _, candidate := range payments {
		if rank[candidate.Status] > rank[selected.Status] {
			selected = candidate
		}
	}
	return selected
}

func (a *Adapter) paymentObservation(payment providerPayment, verification checkout.VerificationMethod, eventID string, occurredAt time.Time) checkout.ProviderObservation {
	if payment.Created > 0 {
		occurredAt = time.Unix(payment.Created, 0).UTC()
	}
	return checkout.ProviderObservation{
		Identity: a.Identity(), ObjectReference: payment.OrderID, PaymentReference: payment.ID,
		EventReference: eventID, Outcome: mapPaymentStatus(payment.Status),
		Money:      checkout.Money{AmountMinor: payment.Amount, Currency: payment.Currency},
		OccurredAt: occurredAt, Verification: verification,
	}
}

func mapPaymentStatus(status string) checkout.PaymentOutcome {
	switch status {
	case "created":
		return checkout.OutcomeCreated
	case "authorized":
		return checkout.OutcomeAuthorized
	case "captured":
		return checkout.OutcomeCaptured
	case "failed":
		return checkout.OutcomeFailed
	case "refunded":
		return checkout.OutcomeRefunded
	default:
		return checkout.OutcomeUnknown
	}
}

func (a *Adapter) Cancel(context.Context, checkout.CancelRequest) (checkout.ProviderObservation, error) {
	return checkout.ProviderObservation{}, checkout.NewAdapterError("cancel", checkout.ProviderFailureConflict, false, errors.New("Razorpay orders cannot be cancelled"))
}

type refundResponse struct {
	ID        string `json:"id"`
	Entity    string `json:"entity"`
	PaymentID string `json:"payment_id"`
	Status    string `json:"status"`
	Amount    int64  `json:"amount"`
	Currency  string `json:"currency"`
	CreatedAt int64  `json:"created_at"`
}

func (a *Adapter) Refund(ctx context.Context, request checkout.RefundRequest) (checkout.ProviderObservation, error) {
	if request.PaymentReference == "" || request.IdempotencyReference == "" || request.Money.Validate() != nil {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("refund", checkout.ProviderFailureConflict, false, nil)
	}
	payload, err := json.Marshal(map[string]any{
		"amount": request.Money.AmountMinor,
		"notes":  map[string]string{"billmesh_idempotency_reference": request.IdempotencyReference},
	})
	if err != nil {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("refund", checkout.ProviderFailureMalformedResponse, false, err)
	}
	response, err := a.request(ctx, http.MethodPost, "/v1/payments/"+url.PathEscape(request.PaymentReference)+"/refund", bytes.NewReader(payload), "refund")
	if err != nil {
		return checkout.ProviderObservation{}, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		drain(response.Body)
		return checkout.ProviderObservation{}, classifyHTTP("refund", response.StatusCode)
	}
	refund, err := decodeJSON[refundResponse](response.Body)
	if err != nil || refund.ID == "" || refund.Entity != "refund" || refund.PaymentID != request.PaymentReference ||
		refund.Amount != request.Money.AmountMinor || refund.Currency != request.Money.Currency {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("refund", checkout.ProviderFailureMalformedResponse, false, err)
	}
	outcome := checkout.OutcomePending
	if refund.Status == "processed" {
		outcome = checkout.OutcomeRefunded
	}
	occurredAt := a.now()
	if refund.CreatedAt > 0 {
		occurredAt = time.Unix(refund.CreatedAt, 0).UTC()
	}
	return checkout.ProviderObservation{
		Identity: a.Identity(), PaymentReference: refund.PaymentID, RefundReference: refund.ID,
		Outcome: outcome, Money: request.Money, OccurredAt: occurredAt,
		Verification: checkout.VerificationProviderFetch, IdempotencyReference: request.IdempotencyReference,
	}, nil
}

func (a *Adapter) request(ctx context.Context, method, path string, body io.Reader, operation string) (*http.Response, error) {
	if !a.config.Enabled || !a.configured() {
		return nil, checkout.NewAdapterError(operation, checkout.ProviderFailureDisabled, false, nil)
	}
	request, err := http.NewRequestWithContext(ctx, method, a.config.BaseURL+path, body)
	if err != nil {
		return nil, checkout.NewAdapterError(operation, checkout.ProviderFailureConflict, false, err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	request.SetBasicAuth(a.config.KeyID, a.config.KeySecret)
	started := time.Now()
	response, err := a.client.Do(request)
	if a.requestObserver != nil {
		a.requestObserver(operation, response, err, time.Since(started))
	}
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
