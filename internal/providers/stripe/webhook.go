package stripe

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/tociva/billmesh/internal/checkout"
)

const webhookTolerance = 5 * time.Minute

var (
	errWebhookSignature = errors.New("Stripe webhook signature is invalid")
	errWebhookPayload   = errors.New("Stripe webhook payload is invalid")
)

type webhookEvent struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Type    string `json:"type"`
	Account string `json:"account"`
	Created int64  `json:"created"`
	Data    struct {
		Object json.RawMessage `json:"object"`
	} `json:"data"`
}

func (a *Adapter) ParseAndVerifyWebhook(_ context.Context, request checkout.WebhookRequest) (checkout.ProviderObservation, error) {
	signature, ok := singleHeader(request.Headers, "Stripe-Signature")
	if !ok || !verifyWebhookSignature(request.Body, signature, a.config.WebhookSecret, request.ReceivedAt, a.now) {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("webhook", checkout.ProviderFailureInvalidWebhook, false, errWebhookSignature)
	}
	if len(request.Body) == 0 || len(request.Body) > responseLimit {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("webhook", checkout.ProviderFailureInvalidWebhook, false, errWebhookPayload)
	}
	var event webhookEvent
	if err := json.Unmarshal(request.Body, &event); err != nil || !strings.HasPrefix(event.ID, "evt_") || event.Object != "event" || event.Type == "" || event.Created <= 0 || len(event.Data.Object) == 0 {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("webhook", checkout.ProviderFailureInvalidWebhook, false, errWebhookPayload)
	}
	if event.Account != "" && event.Account != a.config.AccountID {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("webhook", checkout.ProviderFailureInvalidWebhook, false, errors.New("Stripe webhook account does not match"))
	}

	if strings.HasPrefix(event.Type, "payment_intent.") {
		var intent paymentIntent
		if err := json.Unmarshal(event.Data.Object, &intent); err != nil || basicPaymentIntentValid(intent) != nil {
			return checkout.ProviderObservation{}, checkout.NewAdapterError("webhook", checkout.ProviderFailureInvalidWebhook, false, errWebhookPayload)
		}
		outcome, supported := stripeEventOutcome(event.Type, intent)
		if !supported {
			return unsupportedObservation(a.Identity(), event, intent.Amount, intent.Currency), nil
		}
		observation := a.intentObservation(intent, checkout.VerificationWebhookSignature, event.ID, event.Type)
		observation.Outcome = outcome
		observation.Supported = true
		observation.OccurredAt = time.Unix(event.Created, 0).UTC()
		if outcome == checkout.OutcomeFailed {
			observation.Retryable = true
		}
		return observation, nil
	}

	if strings.HasPrefix(event.Type, "refund.") {
		var value refund
		if err := json.Unmarshal(event.Data.Object, &value); err != nil || !strings.HasPrefix(value.ID, "re_") || value.Object != "refund" ||
			!strings.HasPrefix(value.PaymentIntent, "pi_") || value.Amount <= 0 || len(value.Currency) != 3 {
			return checkout.ProviderObservation{}, checkout.NewAdapterError("webhook", checkout.ProviderFailureInvalidWebhook, false, errWebhookPayload)
		}
		outcome, supported := stripeRefundEventOutcome(event.Type, value.Status)
		if !supported {
			return unsupportedObservation(a.Identity(), event, value.Amount, value.Currency), nil
		}
		return checkout.ProviderObservation{
			Identity: a.Identity(), ProviderEventType: event.Type, Supported: true,
			PaymentReference: value.PaymentIntent, EventReference: event.ID, RefundReference: value.ID,
			Outcome: outcome, Retryable: outcome == checkout.OutcomeFailed,
			Money:      checkout.Money{AmountMinor: value.Amount, Currency: strings.ToUpper(value.Currency)},
			OccurredAt: time.Unix(event.Created, 0).UTC(), Verification: checkout.VerificationWebhookSignature,
		}, nil
	}

	return unsupportedObservation(a.Identity(), event, 1, "USD"), nil
}

func stripeEventOutcome(eventType string, intent paymentIntent) (checkout.PaymentOutcome, bool) {
	switch eventType {
	case "payment_intent.created":
		return checkout.OutcomeCreated, intent.Status == "requires_payment_method"
	case "payment_intent.requires_action":
		return checkout.OutcomePending, intent.Status == "requires_action"
	case "payment_intent.processing":
		return checkout.OutcomePending, intent.Status == "processing"
	case "payment_intent.amount_capturable_updated":
		return checkout.OutcomeAuthorized, intent.Status == "requires_capture"
	case "payment_intent.succeeded":
		return checkout.OutcomeCaptured, intent.Status == "succeeded"
	case "payment_intent.payment_failed":
		return checkout.OutcomeFailed, intent.Status == "requires_payment_method"
	case "payment_intent.canceled":
		return checkout.OutcomeCancelled, intent.Status == "canceled"
	default:
		return checkout.OutcomeUnknown, false
	}
}

func stripeRefundEventOutcome(eventType, status string) (checkout.PaymentOutcome, bool) {
	switch eventType {
	case "refund.created", "refund.updated":
		switch status {
		case "pending", "requires_action":
			return checkout.OutcomePending, true
		case "succeeded":
			return checkout.OutcomeRefunded, true
		case "failed", "canceled":
			return checkout.OutcomeFailed, true
		default:
			return checkout.OutcomeUnknown, false
		}
	case "refund.failed":
		return checkout.OutcomeFailed, status == "failed" || status == "canceled"
	default:
		return checkout.OutcomeUnknown, false
	}
}

func unsupportedObservation(identity checkout.AdapterIdentity, event webhookEvent, amount int64, currency string) checkout.ProviderObservation {
	if amount <= 0 {
		amount = 1
	}
	currency = strings.ToUpper(currency)
	if len(currency) != 3 {
		currency = "USD"
	}
	return checkout.ProviderObservation{
		Identity: identity, ProviderEventType: event.Type, Supported: false,
		EventReference: event.ID, Outcome: checkout.OutcomeUnknown,
		Money:      checkout.Money{AmountMinor: amount, Currency: currency},
		OccurredAt: time.Unix(event.Created, 0).UTC(), Verification: checkout.VerificationWebhookSignature,
	}
}

func singleHeader(headers map[string][]string, name string) (string, bool) {
	var values []string
	for key, candidates := range headers {
		if strings.EqualFold(key, name) {
			values = append(values, candidates...)
		}
	}
	returnValue := ""
	if len(values) == 1 {
		returnValue = strings.TrimSpace(values[0])
	}
	return returnValue, len(values) == 1 && returnValue != ""
}

func verifyWebhookSignature(body []byte, header, secret string, receivedAt time.Time, now func() time.Time) bool {
	if secret == "" || header == "" {
		return false
	}
	var timestamp int64
	var signatures [][]byte
	for _, item := range strings.Split(header, ",") {
		key, value, ok := strings.Cut(strings.TrimSpace(item), "=")
		if !ok {
			continue
		}
		switch key {
		case "t":
			parsed, err := strconv.ParseInt(value, 10, 64)
			if err != nil || parsed <= 0 || timestamp != 0 {
				return false
			}
			timestamp = parsed
		case "v1":
			decoded, err := hex.DecodeString(value)
			if err == nil && len(decoded) == sha256.Size {
				signatures = append(signatures, decoded)
			}
		}
	}
	if timestamp == 0 || len(signatures) == 0 {
		return false
	}
	reference := receivedAt.UTC()
	if reference.IsZero() {
		reference = now().UTC()
	}
	signedAt := time.Unix(timestamp, 0).UTC()
	difference := reference.Sub(signedAt)
	if difference < -webhookTolerance || difference > webhookTolerance {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(strconv.FormatInt(timestamp, 10)))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(body)
	expected := mac.Sum(nil)
	for _, candidate := range signatures {
		if hmac.Equal(expected, candidate) {
			return true
		}
	}
	return false
}
