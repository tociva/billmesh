package razorpay

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"time"
	"unicode/utf8"

	"github.com/tociva/billmesh/internal/checkout"
)

const webhookMaxDepth = 64

var (
	eventIDPattern             = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	signaturePattern           = regexp.MustCompile(`^[0-9a-f]{64}$`)
	ErrWebhookSignatureInvalid = errors.New("Razorpay webhook signature is invalid")
	ErrWebhookPayloadInvalid   = errors.New("Razorpay webhook payload is invalid")
	ErrWebhookMerchantMismatch = errors.New("Razorpay webhook merchant account does not match")
)

type webhookEnvelope struct {
	Entity    string         `json:"entity"`
	AccountID string         `json:"account_id"`
	Event     string         `json:"event"`
	Payload   webhookPayload `json:"payload"`
	CreatedAt int64          `json:"created_at"`
}

type webhookPayload struct {
	Payment struct {
		Entity providerPayment `json:"entity"`
	} `json:"payment"`
	Order struct {
		Entity order `json:"entity"`
	} `json:"order"`
	Refund struct {
		Entity refundResponse `json:"entity"`
	} `json:"refund"`
}

func (a *Adapter) ParseAndVerifyWebhook(_ context.Context, request checkout.WebhookRequest) (checkout.ProviderObservation, error) {
	if a.config.AccountID == "" {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("webhook", checkout.ProviderFailureDisabled, false, ErrWebhookMerchantMismatch)
	}
	eventID, ok := singleHeader(request.Headers, "X-Razorpay-Event-Id")
	if !ok || !eventIDPattern.MatchString(eventID) {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("webhook", checkout.ProviderFailureInvalidWebhook, false, ErrWebhookPayloadInvalid)
	}
	signature, ok := singleHeader(request.Headers, "X-Razorpay-Signature")
	if !ok || !verifyWebhookSignature(request.Body, signature, a.config, request.ReceivedAt) {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("webhook", checkout.ProviderFailureInvalidWebhook, false, ErrWebhookSignatureInvalid)
	}
	if !utf8.Valid(request.Body) || validateJSONDepth(request.Body, webhookMaxDepth) != nil {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("webhook", checkout.ProviderFailureInvalidWebhook, false, ErrWebhookPayloadInvalid)
	}
	var envelope webhookEnvelope
	if err := json.Unmarshal(request.Body, &envelope); err != nil || envelope.Entity != "event" || envelope.Event == "" || envelope.AccountID == "" {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("webhook", checkout.ProviderFailureInvalidWebhook, false, ErrWebhookPayloadInvalid)
	}
	if envelope.AccountID != a.config.AccountID {
		return checkout.ProviderObservation{}, checkout.NewAdapterError("webhook", checkout.ProviderFailureInvalidWebhook, false, ErrWebhookMerchantMismatch)
	}
	occurredAt := request.ReceivedAt.UTC()
	if occurredAt.IsZero() {
		occurredAt = a.now()
	}
	if envelope.CreatedAt > 0 {
		occurredAt = time.Unix(envelope.CreatedAt, 0).UTC()
	}

	switch envelope.Event {
	case "payment.authorized", "payment.captured", "payment.failed":
		payment := envelope.Payload.Payment.Entity
		if payment.Entity != "payment" || payment.ID == "" || payment.OrderID == "" || payment.Amount <= 0 || payment.Currency == "" ||
			(envelope.Event == "payment.authorized" && payment.Status != "authorized") ||
			(envelope.Event == "payment.captured" && payment.Status != "captured") || (envelope.Event == "payment.failed" && payment.Status != "failed") {
			return checkout.ProviderObservation{}, checkout.NewAdapterError("webhook", checkout.ProviderFailureInvalidWebhook, false, errors.New("contradictory payment entity"))
		}
		observation := a.paymentObservation(payment, checkout.VerificationWebhookSignature, eventID, occurredAt)
		observation.ProviderEventType, observation.Supported = envelope.Event, true
		if envelope.Event == "payment.failed" {
			// A failed Razorpay payment attempt does not close its order; the
			// customer can retry against the same provider object.
			observation.Retryable = true
		}
		return observation, nil
	case "order.paid":
		payment, paidOrder := envelope.Payload.Payment.Entity, envelope.Payload.Order.Entity
		if payment.Entity != "payment" || paidOrder.Entity != "order" || payment.ID == "" || paidOrder.ID == "" ||
			payment.OrderID != paidOrder.ID || payment.Status != "captured" || paidOrder.Status != "paid" ||
			payment.Amount != paidOrder.Amount || payment.Currency != paidOrder.Currency {
			return checkout.ProviderObservation{}, checkout.NewAdapterError("webhook", checkout.ProviderFailureInvalidWebhook, false, errors.New("contradictory order entity"))
		}
		observation := a.paymentObservation(payment, checkout.VerificationWebhookSignature, eventID, occurredAt)
		observation.ProviderEventType, observation.Supported = envelope.Event, true
		return observation, nil
	case "refund.processed":
		refund := envelope.Payload.Refund.Entity
		if refund.Entity != "refund" || refund.ID == "" || refund.PaymentID == "" || refund.Status != "processed" || refund.Amount <= 0 || refund.Currency == "" {
			return checkout.ProviderObservation{}, checkout.NewAdapterError("webhook", checkout.ProviderFailureInvalidWebhook, false, errors.New("incomplete refund entity"))
		}
		return checkout.ProviderObservation{
			Identity: a.Identity(), ProviderEventType: envelope.Event, Supported: true,
			PaymentReference: refund.PaymentID, EventReference: eventID, RefundReference: refund.ID,
			Outcome: checkout.OutcomeRefunded, Money: checkout.Money{AmountMinor: refund.Amount, Currency: refund.Currency},
			OccurredAt: occurredAt, Verification: checkout.VerificationWebhookSignature,
		}, nil
	default:
		return checkout.ProviderObservation{
			Identity: a.Identity(), ProviderEventType: envelope.Event, Supported: false,
			EventReference: eventID, Outcome: checkout.OutcomeUnknown,
			Money: checkout.Money{AmountMinor: 1, Currency: "INR"}, OccurredAt: occurredAt,
			Verification: checkout.VerificationWebhookSignature,
		}, nil
	}
}

func VerifyCheckoutSignature(orderID, paymentID, signature, secret string) bool {
	if orderID == "" || paymentID == "" || secret == "" || !signaturePattern.MatchString(signature) {
		return false
	}
	provided, err := hex.DecodeString(signature)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(orderID + "|" + paymentID))
	return hmac.Equal(mac.Sum(nil), provided)
}

func verifyWebhookSignature(raw []byte, signature string, config Config, now time.Time) bool {
	if config.WebhookSecret == "" || !signaturePattern.MatchString(signature) {
		return false
	}
	provided, err := hex.DecodeString(signature)
	if err != nil {
		return false
	}
	validFor := func(secret string) bool {
		mac := hmac.New(sha256.New, []byte(secret))
		_, _ = mac.Write(raw)
		return hmac.Equal(mac.Sum(nil), provided)
	}
	if validFor(config.WebhookSecret) {
		return true
	}
	return config.PreviousWebhookSecret != "" && config.PreviousWebhookSecretExpiresAt != nil &&
		now.Before(*config.PreviousWebhookSecretExpiresAt) && validFor(config.PreviousWebhookSecret)
}

func singleHeader(headers map[string][]string, name string) (string, bool) {
	values := headers[name]
	if len(values) != 1 {
		return "", false
	}
	return values[0], true
}

func validateJSONDepth(raw []byte, maximum int) error {
	depth := 0
	inString := false
	escaped := false
	for _, character := range raw {
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if character == '\\' {
				escaped = true
				continue
			}
			if character == '"' {
				inString = false
			}
			continue
		}
		switch character {
		case '"':
			inString = true
		case '{', '[':
			depth++
			if depth > maximum {
				return errors.New("JSON nesting exceeds limit")
			}
		case '}', ']':
			depth--
			if depth < 0 {
				return errors.New("malformed JSON")
			}
		}
	}
	if inString || depth != 0 {
		return errors.New("malformed JSON")
	}
	return nil
}
