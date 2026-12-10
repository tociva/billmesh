package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tociva/billmesh/internal/checkout"
	razorpayprovider "github.com/tociva/billmesh/internal/providers/razorpay"
)

const (
	razorpayWebhookBodyLimit int64 = 1 << 20
	razorpayWebhookMaxDepth        = 64
)

var (
	razorpayEventIDPattern   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	razorpaySignaturePattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type razorpayWebhookEnvelope struct {
	Entity    string                 `json:"entity"`
	AccountID string                 `json:"account_id"`
	Event     string                 `json:"event"`
	Contains  []string               `json:"contains"`
	Payload   razorpayWebhookPayload `json:"payload"`
	CreatedAt int64                  `json:"created_at"`
}

type razorpayWebhookPayload struct {
	Payment razorpayPaymentPayload `json:"payment"`
	Order   razorpayOrderPayload   `json:"order"`
	Refund  razorpayRefundPayload  `json:"refund"`
}

type razorpayPaymentPayload struct {
	Entity razorpayPaymentEntity `json:"entity"`
}

type razorpayOrderPayload struct {
	Entity razorpayOrderEntity `json:"entity"`
}

type razorpayRefundPayload struct {
	Entity razorpayRefundEntity `json:"entity"`
}

type razorpayPaymentEntity struct {
	ID       string `json:"id"`
	Entity   string `json:"entity"`
	OrderID  string `json:"order_id"`
	Status   string `json:"status"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}

type razorpayOrderEntity struct {
	ID       string `json:"id"`
	Entity   string `json:"entity"`
	Status   string `json:"status"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}

type razorpayRefundEntity struct {
	ID        string `json:"id"`
	Entity    string `json:"entity"`
	PaymentID string `json:"payment_id"`
	Status    string `json:"status"`
	Amount    int64  `json:"amount"`
	Currency  string `json:"currency"`
}

type normalizedRazorpayEvent struct {
	Identity  checkout.AdapterIdentity
	ID        string
	Type      string
	AccountID string
	PaymentID string
	OrderID   string
	Status    string
	RefundID  string
	Amount    int64
	Currency  string
	Supported bool
	Outcome   checkout.PaymentOutcome
}

func (a *API) paymentWebhook(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	requestID := w.Header().Get("X-Request-ID")
	outcome := "processing_failure"
	providerName := "other"
	if a.provider != nil {
		providerName = a.provider.Identity().Provider
	}
	defer func() {
		a.logPaymentProcessingStep(requestID, providerName, "webhook_total", outcome, started, started)
	}()
	if a.metrics != nil {
		a.metrics.webhook("received")
		a.metrics.providerWebhook(providerName, "received")
		defer func() {
			a.metrics.webhook(outcome)
			a.metrics.providerWebhook(providerName, outcome)
			a.metrics.webhookAcknowledgement(outcome, time.Since(started))
		}()
	}
	stepStarted := time.Now()
	release, admitted := a.admitWebhook(w, r)
	if !admitted {
		outcome = "rate_limited"
		a.logPaymentProcessingStep(requestID, providerName, "admit_webhook", outcome, started, stepStarted)
		return
	}
	a.logPaymentProcessingStep(requestID, providerName, "admit_webhook", "success", started, stepStarted)
	defer release()

	stepStarted = time.Now()
	eventID, eventIDPresent := singleHeaderValue(r.Header, "X-Razorpay-Event-Id")
	if !eventIDPresent {
		a.logPaymentProcessingStep(requestID, providerName, "validate_webhook_headers", "invalid", started, stepStarted)
		writeError(w, http.StatusBadRequest, "Razorpay event ID header must occur exactly once")
		return
	}
	if !razorpayEventIDPattern.MatchString(eventID) {
		a.logPaymentProcessingStep(requestID, providerName, "validate_webhook_headers", "invalid", started, stepStarted)
		writeError(w, http.StatusBadRequest, "invalid Razorpay event ID")
		return
	}
	signature, signaturePresent := singleHeaderValue(r.Header, "X-Razorpay-Signature")
	if !signaturePresent {
		a.logPaymentProcessingStep(requestID, providerName, "validate_webhook_headers", "invalid", started, stepStarted)
		if len(r.Header.Values("X-Razorpay-Signature")) > 1 {
			writeError(w, http.StatusBadRequest, "Razorpay signature header must occur exactly once")
		} else {
			writeError(w, http.StatusUnauthorized, "invalid webhook signature")
		}
		outcome = "signature_failure"
		return
	}
	a.logPaymentProcessingStep(requestID, providerName, "validate_webhook_headers", "success", started, stepStarted)

	stepStarted = time.Now()
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, razorpayWebhookBodyLimit))
	if err != nil {
		a.logPaymentProcessingStep(requestID, providerName, "read_webhook_body", "error", started, stepStarted)
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "webhook body exceeds limit")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid webhook body")
		return
	}
	a.logPaymentProcessingStep(requestID, providerName, "read_webhook_body", "success", started, stepStarted)

	stepStarted = time.Now()
	if a.provider == nil || !a.provider.WebhookConfigured() {
		a.logPaymentProcessingStep(requestID, providerName, "validate_provider_configuration", "unavailable", started, stepStarted)
		writeError(w, http.StatusServiceUnavailable, "webhook adapter is not configured")
		return
	}
	a.logPaymentProcessingStep(requestID, providerName, "validate_provider_configuration", "success", started, stepStarted)
	processingStarted := time.Now()
	receivedAt := processingStarted.UTC()
	defer func() {
		if a.metrics != nil {
			a.metrics.webhookProcessing(outcome, time.Since(processingStarted))
		}
	}()

	stepStarted = time.Now()
	observation, err := a.provider.ParseAndVerifyWebhook(r.Context(), checkout.WebhookRequest{
		Headers: map[string][]string{
			"X-Razorpay-Event-Id":  {eventID},
			"X-Razorpay-Signature": {signature},
		},
		Body: raw, ReceivedAt: receivedAt,
	})
	if err != nil {
		a.logPaymentProcessingStep(requestID, providerName, "verify_and_parse_webhook", "error", started, stepStarted)
		if errors.Is(err, razorpayprovider.ErrWebhookSignatureInvalid) {
			writeError(w, http.StatusUnauthorized, "invalid webhook signature")
			outcome = "signature_failure"
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	a.logPaymentProcessingStep(requestID, providerName, "verify_and_parse_webhook", "success", started, stepStarted)

	stepStarted = time.Now()
	if observation.Identity != a.provider.Identity() || observation.Identity.Validate() != nil {
		a.logPaymentProcessingStep(requestID, providerName, "validate_provider_identity", "invalid", started, stepStarted)
		writeError(w, http.StatusBadRequest, "webhook adapter identity mismatch")
		return
	}
	a.logPaymentProcessingStep(requestID, providerName, "validate_provider_identity", "success", started, stepStarted)
	if a.metrics != nil {
		a.metrics.webhookDelay(observation.Identity.Provider, "received", receivedAt.Sub(observation.OccurredAt))
	}
	stepStarted = time.Now()
	duplicate, err := a.persistAndApplyProviderObservation(r.Context(), observation, raw, requestID, receivedAt, started)
	a.logPaymentProcessingStep(requestID, providerName, "persist_and_apply_observation", paymentTimingResult(err), started, stepStarted)
	if err != nil {
		if errors.Is(err, errConflictingProviderEvent) {
			writeError(w, http.StatusConflict, "conflicting provider event")
			return
		}
		if errors.Is(err, errProviderEvidenceMismatch) {
			writeError(w, http.StatusBadRequest, "provider evidence does not match the stored payment")
			return
		}
		if errors.Is(err, errRefundMismatch) {
			if a.metrics != nil {
				a.metrics.paymentLifecycle("mismatched")
				a.metrics.refund(observation.Identity.Provider, "mismatched")
			}
			stepStarted = time.Now()
			if issueErr := a.recordRefundMismatch(r.Context(), observation); issueErr != nil {
				a.logPaymentProcessingStep(requestID, providerName, "record_refund_mismatch", "error", started, stepStarted)
				a.log.Error("failed to record refund reconciliation issue", "event_id", observation.EventReference, "refund_id", observation.RefundReference, "error", issueErr)
			} else {
				a.logPaymentProcessingStep(requestID, providerName, "record_refund_mismatch", "success", started, stepStarted)
			}
			writeCodedError(w, http.StatusConflict, "refund_mismatch", "refund conflicts with the captured payment")
			return
		}
		writeDBError(w, err)
		return
	}
	stepStarted = time.Now()
	if duplicate {
		outcome = "duplicate"
		if observation.ProviderEventType == "refund.processed" && a.metrics != nil {
			a.metrics.refund(observation.Identity.Provider, "duplicate")
		}
	} else {
		outcome = "success"
		switch observation.ProviderEventType {
		case "payment.captured", "order.paid":
			if a.metrics != nil {
				a.metrics.paymentLifecycle("captured")
			}
		case "payment.failed":
			if a.metrics != nil {
				a.metrics.paymentLifecycle("failed")
			}
		case "refund.processed":
			if a.metrics != nil {
				a.metrics.paymentLifecycle("refunded")
				a.metrics.refund(observation.Identity.Provider, "processed")
			}
		}
		if observation.ProviderEventType == "refund.processed" {
			a.traceHostedCheckoutByProviderObject(r.Context(), "refund_processed", observation.Identity,
				observation.ObjectReference, observation.EventReference, w.Header().Get("X-Request-ID"))
		} else {
			a.observeHostedCheckoutByProviderObject(r.Context(), observation.Identity, observation.ObjectReference,
				observation.EventReference, w.Header().Get("X-Request-ID"), observation.Outcome)
		}
	}
	a.logPaymentProcessingStep(requestID, providerName, "publish_payment_outcome", outcome, started, stepStarted)
	a.logRazorpayWebhook(requestID, observation)
	writeNoContent(w)
}

func normalizedRazorpayObservation(observation checkout.ProviderObservation) normalizedRazorpayEvent {
	status := ""
	switch observation.ProviderEventType {
	case "payment.captured":
		status = "captured"
	case "order.paid":
		status = "paid"
	case "payment.failed":
		status = "failed"
	case "refund.processed":
		status = "processed"
	}
	return normalizedRazorpayEvent{
		Identity: observation.Identity, ID: observation.EventReference, Type: observation.ProviderEventType,
		AccountID: observation.Identity.MerchantAccount, PaymentID: observation.PaymentReference,
		OrderID: observation.ObjectReference, Status: status, RefundID: observation.RefundReference,
		Amount: observation.Money.AmountMinor, Currency: observation.Money.Currency, Supported: observation.Supported,
		Outcome: observation.Outcome,
	}
}

func (a *API) logRazorpayWebhook(requestID string, event checkout.ProviderObservation) {
	a.log.Info("processed Razorpay webhook",
		"request_id", requestID,
		"event_id", event.EventReference,
		"event_type", event.ProviderEventType,
		"provider_account_id", event.Identity.MerchantAccount,
		"provider_payment_id", event.PaymentReference,
		"provider_object_id", event.ObjectReference,
		"provider_refund_id", event.RefundReference,
		"supported", event.Supported)
}

func singleHeaderValue(header http.Header, name string) (string, bool) {
	values := header.Values(name)
	if len(values) != 1 {
		return "", false
	}
	return values[0], true
}

func verifyRazorpayWebhookSignature(raw []byte, signature, current, previous string, previousExpiresAt *time.Time, now time.Time) bool {
	if current == "" || !razorpaySignaturePattern.MatchString(signature) {
		return false
	}
	provided, err := hex.DecodeString(signature)
	if err != nil {
		return false
	}
	validFor := func(secret string) bool {
		mac := hmac.New(sha256.New, []byte(secret))
		_, _ = mac.Write(raw)
		return secureHMACEqual(mac.Sum(nil), provided)
	}
	if validFor(current) {
		return true
	}
	return previous != "" && previousExpiresAt != nil && now.Before(*previousExpiresAt) && validFor(previous)
}

func parseRazorpayWebhook(eventID string, raw []byte, expectedAccountID string) (normalizedRazorpayEvent, error) {
	if !utf8.Valid(raw) {
		return normalizedRazorpayEvent{}, errors.New("webhook payload is not valid UTF-8")
	}
	if err := validateJSONDepth(raw, razorpayWebhookMaxDepth); err != nil {
		return normalizedRazorpayEvent{}, err
	}
	var envelope razorpayWebhookEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return normalizedRazorpayEvent{}, errors.New("malformed webhook payload")
	}
	if envelope.Entity != "event" || envelope.Event == "" || envelope.AccountID == "" {
		return normalizedRazorpayEvent{}, errors.New("invalid Razorpay event envelope")
	}
	if expectedAccountID != "" && envelope.AccountID != expectedAccountID {
		return normalizedRazorpayEvent{}, errors.New("unexpected Razorpay merchant account")
	}

	event := normalizedRazorpayEvent{ID: eventID, Type: envelope.Event, AccountID: envelope.AccountID}
	switch envelope.Event {
	case "payment.captured", "payment.failed":
		payment := envelope.Payload.Payment.Entity
		if payment.Entity != "payment" || payment.ID == "" || payment.OrderID == "" || payment.Status == "" {
			return normalizedRazorpayEvent{}, errors.New("incomplete Razorpay payment entity")
		}
		event.PaymentID, event.OrderID, event.Status = payment.ID, payment.OrderID, payment.Status
		event.Amount, event.Currency, event.Supported = payment.Amount, payment.Currency, true
		event.Outcome = checkout.PaymentOutcome(payment.Status)
	case "order.paid":
		payment, order := envelope.Payload.Payment.Entity, envelope.Payload.Order.Entity
		if payment.Entity != "payment" || order.Entity != "order" || payment.ID == "" || order.ID == "" || payment.OrderID != order.ID || order.Status != "paid" {
			return normalizedRazorpayEvent{}, errors.New("incomplete or contradictory Razorpay order entity")
		}
		event.PaymentID, event.OrderID, event.Status = payment.ID, order.ID, order.Status
		event.Amount, event.Currency, event.Supported = payment.Amount, payment.Currency, true
		event.Outcome = checkout.OutcomeCaptured
	case "refund.processed":
		refund := envelope.Payload.Refund.Entity
		if refund.Entity != "refund" || refund.ID == "" || refund.PaymentID == "" || refund.Status != "processed" || refund.Amount <= 0 || refund.Currency == "" {
			return normalizedRazorpayEvent{}, errors.New("incomplete Razorpay refund entity")
		}
		event.PaymentID, event.RefundID, event.Status = refund.PaymentID, refund.ID, refund.Status
		event.Amount, event.Currency, event.Supported = refund.Amount, refund.Currency, true
		event.Outcome = checkout.OutcomeRefunded
	default:
		// Valid signed events outside Billmesh's financial allowlist are durably
		// recorded and acknowledged so Razorpay does not retry them indefinitely.
	}
	return event, nil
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
				return errors.New("webhook JSON nesting exceeds limit")
			}
		case '}', ']':
			depth--
			if depth < 0 {
				return errors.New("malformed webhook payload")
			}
		}
	}
	if inString || depth != 0 {
		return errors.New("malformed webhook payload")
	}
	return nil
}

func (a *API) validateRazorpayEvent(ctx context.Context, event normalizedRazorpayEvent) error {
	switch event.Type {
	case "payment.captured":
		if event.Outcome != checkout.OutcomeCaptured || event.Amount <= 0 || event.Currency == "" {
			return errors.New("incomplete or contradictory capture")
		}
	case "order.paid":
		if event.Outcome != checkout.OutcomeCaptured || event.Amount <= 0 || event.Currency == "" {
			return errors.New("incomplete or contradictory capture")
		}
	case "payment.failed":
		if event.Outcome != checkout.OutcomeFailed {
			return errors.New("contradictory payment failure")
		}
		var exists bool
		if err := a.pool.QueryRow(ctx, `SELECT true FROM payments WHERE provider=$1 AND provider_object_id=$2 AND provider_environment=$3`,
			event.Identity.Provider, event.OrderID, event.Identity.Environment).Scan(&exists); err != nil || !exists {
			return errors.New("unknown payment order")
		}
		return nil
	case "refund.processed":
		return nil
	}
	var expectedAmount int64
	var expectedCurrency string
	if err := a.pool.QueryRow(ctx, `SELECT amount_minor,currency FROM payments WHERE provider=$1 AND provider_object_id=$2 AND provider_environment=$3`,
		event.Identity.Provider, event.OrderID, event.Identity.Environment).Scan(&expectedAmount, &expectedCurrency); err != nil {
		return errors.New("unknown payment order")
	}
	if event.Amount != expectedAmount || event.Currency != expectedCurrency {
		return errors.New("captured amount or currency does not match the order")
	}
	return nil
}

func (a *API) persistAndApplyProviderObservation(ctx context.Context, observation checkout.ProviderObservation, raw []byte, requestID string, receivedAt, flowStarted time.Time) (bool, error) {
	if observation.EventReference == "" || observation.ProviderEventType == "" ||
		observation.Validate(observation.Identity, observation.Money) != nil {
		return false, errProviderEvidenceMismatch
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	if receivedAt.IsZero() {
		receivedAt = time.Now().UTC()
	}
	duplicate := false
	retryStarted := time.Now()
	attempt := 0
	err := retryCheckoutDatabaseOperation(ctx, func() error {
		attempt++
		attemptStarted := time.Now()
		attemptErr := pgx.BeginFunc(ctx, a.pool, func(tx pgx.Tx) error {
			if observation.ProviderEventType == "refund.processed" && observation.RefundReference != "" {
				stepStarted := time.Now()
				if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`,
					observation.Identity.Provider+":refund:"+observation.RefundReference); err != nil {
					a.logPaymentProcessingStep(requestID, observation.Identity.Provider, "acquire_refund_lock", "error", flowStarted, stepStarted, "attempt", attempt)
					return err
				}
				a.logPaymentProcessingStep(requestID, observation.Identity.Provider, "acquire_refund_lock", "success", flowStarted, stepStarted, "attempt", attempt)
			}
			var inserted uuid.UUID
			var billmeshPaymentID *uuid.UUID
			stepStarted := time.Now()
			if observation.ObjectReference != "" {
				var paymentID uuid.UUID
				if lookupErr := tx.QueryRow(ctx, `SELECT id FROM payments WHERE provider=$1 AND provider_environment=$2
				AND provider_object_id=$3
				AND provider_merchant_account=$4
				ORDER BY (provider_merchant_account=$4) DESC LIMIT 1`, observation.Identity.Provider,
					observation.Identity.Environment, observation.ObjectReference, observation.Identity.MerchantAccount).Scan(&paymentID); lookupErr == nil {
					billmeshPaymentID = &paymentID
				} else if !errors.Is(lookupErr, pgx.ErrNoRows) {
					a.logPaymentProcessingStep(requestID, observation.Identity.Provider, "correlate_payment", "error", flowStarted, stepStarted, "attempt", attempt)
					return lookupErr
				}
			} else if observation.PaymentReference != "" {
				var paymentID uuid.UUID
				if lookupErr := tx.QueryRow(ctx, `SELECT id FROM payments WHERE provider=$1 AND provider_environment=$2
				AND provider_payment_id=$3
				AND provider_merchant_account=$4
				ORDER BY (provider_merchant_account=$4) DESC LIMIT 1`, observation.Identity.Provider,
					observation.Identity.Environment, observation.PaymentReference, observation.Identity.MerchantAccount).Scan(&paymentID); lookupErr == nil {
					billmeshPaymentID = &paymentID
				} else if !errors.Is(lookupErr, pgx.ErrNoRows) {
					a.logPaymentProcessingStep(requestID, observation.Identity.Provider, "correlate_payment", "error", flowStarted, stepStarted, "attempt", attempt)
					return lookupErr
				}
			}
			correlationResult := "not_found"
			if billmeshPaymentID != nil {
				correlationResult = "success"
			}
			a.logPaymentProcessingStep(requestID, observation.Identity.Provider, "correlate_payment", correlationResult, flowStarted, stepStarted, "attempt", attempt)

			stepStarted = time.Now()
			err := tx.QueryRow(ctx, `INSERT INTO provider_events(provider,provider_event_id,event_type,payload,raw_payload,payload_sha256,provider_account_id,
			billmesh_payment_id,request_id,provider_object_id,provider_payment_id,provider_refund_id,provider_environment,provider_merchant_account,received_at)
			VALUES($1,$2,$3,$4::jsonb,$5,$6,$7,$8,NULLIF($9,''),NULLIF($10,''),NULLIF($11,''),NULLIF($12,''),$13,$14,$15)
			ON CONFLICT(provider,provider_environment,provider_merchant_account,provider_event_id) DO NOTHING RETURNING id`,
				observation.Identity.Provider, observation.EventReference, observation.ProviderEventType, string(raw), raw, digest, observation.Identity.MerchantAccount,
				billmeshPaymentID, requestID, observation.ObjectReference, observation.PaymentReference, observation.RefundReference,
				observation.Identity.Environment, observation.Identity.MerchantAccount, receivedAt).Scan(&inserted)
			if errors.Is(err, pgx.ErrNoRows) {
				a.logPaymentProcessingStep(requestID, observation.Identity.Provider, "persist_provider_event", "duplicate", flowStarted, stepStarted, "attempt", attempt)
				duplicate = true
				var identical bool
				stepStarted = time.Now()
				if err := tx.QueryRow(ctx, `SELECT COALESCE(payload_sha256=$5,raw_payload=$6,false) AND event_type=$7
				FROM provider_events WHERE provider=$1 AND provider_environment=$2 AND provider_merchant_account=$3 AND provider_event_id=$4`,
					observation.Identity.Provider, observation.Identity.Environment, observation.Identity.MerchantAccount,
					observation.EventReference, digest, raw, observation.ProviderEventType).Scan(&identical); err != nil {
					a.logPaymentProcessingStep(requestID, observation.Identity.Provider, "verify_duplicate_event", "error", flowStarted, stepStarted, "attempt", attempt)
					return err
				}
				if !identical {
					a.logPaymentProcessingStep(requestID, observation.Identity.Provider, "verify_duplicate_event", "conflict", flowStarted, stepStarted, "attempt", attempt)
					return errConflictingProviderEvent
				}
				a.logPaymentProcessingStep(requestID, observation.Identity.Provider, "verify_duplicate_event", "success", flowStarted, stepStarted, "attempt", attempt)
				return nil
			}
			if err != nil {
				a.logPaymentProcessingStep(requestID, observation.Identity.Provider, "persist_provider_event", "error", flowStarted, stepStarted, "attempt", attempt)
				return err
			}
			a.logPaymentProcessingStep(requestID, observation.Identity.Provider, "persist_provider_event", "success", flowStarted, stepStarted, "attempt", attempt)

			stepStarted = time.Now()
			switch observation.ProviderEventType {
			case "payment.authorized":
				err = applyProviderProcessing(ctx, tx, observation)
			case "payment.captured", "order.paid":
				err = applyProviderCapture(ctx, tx, observation)
			case "payment.failed":
				err = applyProviderFailure(ctx, tx, observation)
			case "refund.processed":
				err = refundPayment(ctx, tx, observation.Identity, observation.PaymentReference, observation.RefundReference,
					observation.Money.AmountMinor, observation.Money.Currency)
			}
			a.logPaymentProcessingStep(requestID, observation.Identity.Provider, "apply_payment_outcome", paymentTimingResult(err), flowStarted, stepStarted, "attempt", attempt)
			if err != nil {
				return err
			}

			stepStarted = time.Now()
			_, err = tx.Exec(ctx, `UPDATE provider_events SET processed_at=now() WHERE id=$1`, inserted)
			a.logPaymentProcessingStep(requestID, observation.Identity.Provider, "mark_provider_event_processed", paymentTimingResult(err), flowStarted, stepStarted, "attempt", attempt)
			return err
		})
		a.logPaymentProcessingStep(requestID, observation.Identity.Provider, "provider_event_transaction", paymentTimingResult(attemptErr), flowStarted, attemptStarted, "attempt", attempt)
		return attemptErr
	})
	a.logPaymentProcessingStep(requestID, observation.Identity.Provider, "provider_event_database_retries", paymentTimingResult(err), flowStarted, retryStarted, "attempts", attempt)
	return duplicate, err
}

func (a *API) recordRefundMismatch(ctx context.Context, event checkout.ProviderObservation) error {
	var paymentID, accountID uuid.UUID
	var orderID string
	err := a.pool.QueryRow(ctx, `SELECT id,account_id,COALESCE(provider_object_id,'') FROM payments
		WHERE provider=$1 AND provider_environment=$2 AND provider_payment_id=$3
		AND provider_merchant_account=$4
		ORDER BY (provider_merchant_account=$4) DESC LIMIT 1`, event.Identity.Provider,
		event.Identity.Environment, event.PaymentReference, event.Identity.MerchantAccount).Scan(&paymentID, &accountID, &orderID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	issue := reconciliationIssue{
		Provider: event.Identity.Provider, Environment: event.Identity.Environment, MerchantAccount: event.Identity.MerchantAccount,
		Type: "refund_mismatch", PaymentRef: event.PaymentReference, RefundRef: event.RefundReference,
		Summary: "provider refund could not be applied to Billmesh financial records",
		Details: map[string]any{"event_id": event.EventReference, "amount_minor": event.Money.AmountMinor, "currency": event.Money.Currency},
	}
	if err == nil {
		issue.PaymentID = &paymentID
		issue.AccountID = &accountID
		issue.ObjectID = orderID
	}
	return pgx.BeginFunc(ctx, a.pool, func(tx pgx.Tx) error {
		return upsertReconciliationIssue(ctx, tx, issue)
	})
}
