package app

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tociva/billmesh/internal/checkout"
)

const (
	reconciliationClaimLease  = 5 * time.Minute
	reconciliationMaxAttempts = 8
	providerInventoryInterval = 5 * time.Minute
	financeInterval           = 24 * time.Hour
)

type providerReconciliationError struct {
	code      string
	permanent bool
	status    int
	cause     error
}

func (failure *providerReconciliationError) Error() string {
	if failure.status != 0 {
		return fmt.Sprintf("provider reconciliation %s (status %d)", failure.code, failure.status)
	}
	return "provider reconciliation " + failure.code
}

func (failure *providerReconciliationError) Unwrap() error { return failure.cause }

type reconciliationCandidate struct {
	id, accountID         uuid.UUID
	attemptID             uuid.UUID
	orderID, currency     string
	amount                int64
	attempt, retrySeconds int
}

type providerObjectExpectation struct {
	paymentID, accountID uuid.UUID
	receipt, environment string
	operation, currency  string
	amount               int64
}

func (w *Worker) reconcileProviderPayments(ctx context.Context) error {
	if !w.providerConfigured() {
		return nil
	}
	items, err := w.claimReconciliationCandidates(ctx)
	if err != nil {
		return err
	}
	for _, item := range items {
		observation, fetchErr := w.fetchProviderObservation(ctx, item.orderID, item.amount, item.currency)
		if fetchErr != nil {
			if err := w.recordReconciliationFailure(ctx, item, fetchErr); err != nil {
				return err
			}
			continue
		}
		switch observation.Outcome {
		case checkout.OutcomeCaptured:
			if err := w.applyReconciledCapture(ctx, item, observation); err != nil {
				if errors.Is(err, errConflictingProviderEvent) || errors.Is(err, errProviderEvidenceMismatch) {
					if finishErr := w.recordReconciliationAttention(ctx, item, "capture_mismatch", observation.PaymentReference, "provider payment conflicts with the stored payment"); finishErr != nil {
						return finishErr
					}
					continue
				}
				return err
			}
			if w.metrics != nil {
				w.metrics.paymentLifecycle("captured")
				w.metrics.reconciliation(observation.Identity.Provider, "recovered")
			}
			w.traceHostedCheckoutByPayment(ctx, "reconciled", item.id, item.attemptID.String())
		case checkout.OutcomeRefunded, checkout.OutcomePartiallyRefunded:
			if err := w.recordReconciliationAttention(ctx, item, "refund_mismatch", observation.PaymentReference,
				"provider reports a refund before Billmesh recorded capture fulfilment"); err != nil {
				return err
			}
		case checkout.OutcomeCancelled, checkout.OutcomeExpired:
			if err := w.recordReconciliationAttention(ctx, item, "provider_terminal_state", observation.PaymentReference,
				"provider object reached a terminal state before Billmesh capture fulfilment"); err != nil {
				return err
			}
		default:
			if err := w.recordUnresolvedObservation(ctx, item, observation); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *Worker) providerConfigured() bool {
	return w.provider != nil && w.provider.Readiness(context.Background()).Healthy
}

func (w *Worker) providerIdentity() checkout.AdapterIdentity {
	if w.provider == nil {
		return checkout.AdapterIdentity{}
	}
	return w.provider.Identity()
}

func (w *Worker) claimReconciliationCandidates(ctx context.Context) ([]reconciliationCandidate, error) {
	items := make([]reconciliationCandidate, 0, 100)
	identity := w.providerIdentity()
	err := pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `WITH candidates AS (
			SELECT pay.id,COALESCE((pr.billing_policy->'projection'->>'reconciliation_seconds')::integer,300) retry_seconds
			FROM payments pay
			LEFT JOIN credit_packs cp ON cp.id=pay.credit_pack_id
			LEFT JOIN subscription_transitions st ON st.id=pay.transition_id
			JOIN products pr ON pr.id=COALESCE(cp.product_id,st.product_id)
			WHERE pay.provider=$1 AND pay.status IN ('created','authorized')
			AND pay.provider_environment=$2 AND COALESCE(pay.provider_object_id,pay.provider_order_id) IS NOT NULL
			AND (pay.provider_merchant_account=$3 OR (pay.provider_merchant_account='legacy-unscoped' AND pay.checkout_contract='legacy_provider'))
			AND pay.reconciliation_outcome IS DISTINCT FROM 'attention_required'
			AND COALESCE(pay.reconciliation_next_attempt_at,
				pay.last_reconciled_at + COALESCE((pr.billing_policy->'projection'->>'reconciliation_seconds')::integer,300) * interval '1 second',
				pay.created_at + COALESCE((pr.billing_policy->'projection'->>'reconciliation_seconds')::integer,300) * interval '1 second') <= now()
			ORDER BY COALESCE(pay.reconciliation_next_attempt_at,pay.last_reconciled_at,pay.created_at),pay.id
			FOR UPDATE OF pay SKIP LOCKED LIMIT 100
		), claimed AS (
			UPDATE payments pay SET last_reconciled_at=now(),reconciliation_attempts=pay.reconciliation_attempts+1,
				reconciliation_outcome='in_progress',reconciliation_error_code=NULL,
				reconciliation_next_attempt_at=now()+($4::bigint * interval '1 second')
			FROM candidates c WHERE pay.id=c.id
			RETURNING pay.id,pay.account_id,COALESCE(pay.provider_object_id,pay.provider_order_id) AS provider_object_reference,pay.amount_minor,pay.currency,
				pay.reconciliation_attempts,c.retry_seconds
		)
		SELECT id,account_id,provider_object_reference,amount_minor,currency,reconciliation_attempts,retry_seconds FROM claimed`,
			identity.Provider, identity.Environment, identity.MerchantAccount, int64(reconciliationClaimLease/time.Second))
		if err != nil {
			return err
		}
		for rows.Next() {
			var item reconciliationCandidate
			if err := rows.Scan(&item.id, &item.accountID, &item.orderID, &item.amount, &item.currency, &item.attempt, &item.retrySeconds); err != nil {
				rows.Close()
				return err
			}
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		for index := range items {
			item := &items[index]
			if err := tx.QueryRow(ctx, `INSERT INTO reconciliation_attempts(payment_id,outcome,provider_order_id)
				VALUES($1,'in_progress',$2) RETURNING id`, item.id, item.orderID).Scan(&item.attemptID); err != nil {
				return err
			}
		}
		return nil
	})
	return items, err
}

func (w *Worker) applyReconciledCapture(ctx context.Context, item reconciliationCandidate, observation checkout.ProviderObservation) error {
	return pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		observation.Identity = w.provider.Identity()
		observation.ProviderEventType = "payment.reconciled"
		observation.Supported = true
		if observation.EventReference == "" {
			observation.EventReference = "reconciliation:" + observation.PaymentReference
		}
		payload, err := json.Marshal(map[string]any{
			"payment_id": observation.PaymentReference, "order_id": observation.ObjectReference, "status": "captured",
			"amount": observation.Money.AmountMinor, "currency": observation.Money.Currency,
		})
		if err != nil {
			return err
		}
		var eventID uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO provider_events(provider,provider_event_id,event_type,payload,billmesh_payment_id,provider_order_id,provider_payment_id,
			provider_environment,provider_merchant_account,received_at)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) ON CONFLICT(provider,provider_environment,provider_merchant_account,provider_event_id) DO UPDATE
			SET provider_event_id=excluded.provider_event_id RETURNING id`, observation.Identity.Provider, observation.EventReference,
			observation.ProviderEventType, payload, item.id, observation.ObjectReference, observation.PaymentReference,
			observation.Identity.Environment, observation.Identity.MerchantAccount, observation.OccurredAt).Scan(&eventID); err != nil {
			return err
		}
		if err := applyProviderCapture(ctx, tx, observation); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE provider_events SET processed_at=COALESCE(processed_at,now()) WHERE id=$1`, eventID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE payments SET reconciliation_outcome='recovered',reconciliation_next_attempt_at=NULL,
			reconciliation_error_code=NULL,reconciliation_provider_payment_id=$2 WHERE id=$1`, item.id, observation.PaymentReference); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE reconciliation_attempts SET outcome='recovered',provider_payment_id=$2,completed_at=now() WHERE id=$1`, item.attemptID, observation.PaymentReference)
		return err
	})
}

func (w *Worker) finishReconciliation(ctx context.Context, item reconciliationCandidate, outcome, code, providerPaymentID string, next time.Time) error {
	err := pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		var nextValue any
		if !next.IsZero() {
			nextValue = next
		}
		if _, err := tx.Exec(ctx, `UPDATE payments SET reconciliation_outcome=$2,reconciliation_error_code=NULLIF($3,''),
			reconciliation_provider_payment_id=NULLIF($4,''),reconciliation_next_attempt_at=$5 WHERE id=$1`,
			item.id, outcome, code, providerPaymentID, nextValue); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE reconciliation_attempts SET outcome=$2,error_code=NULLIF($3,''),
			provider_payment_id=NULLIF($4,''),completed_at=now() WHERE id=$1`, item.attemptID, outcome, code, providerPaymentID)
		return err
	})
	if err == nil && w.metrics != nil {
		w.metrics.reconciliation(w.providerIdentity().Provider, outcome)
		w.traceHostedCheckoutByPayment(ctx, "reconciled", item.id, item.attemptID.String())
	}
	return err
}

func (w *Worker) recordUnresolvedObservation(ctx context.Context, item reconciliationCandidate, observation checkout.ProviderObservation) error {
	if item.attempt >= reconciliationMaxAttempts {
		return w.recordReconciliationAttention(ctx, item, "payment_unresolved", observation.PaymentReference,
			"provider payment remained non-captured after the bounded reconciliation window")
	}
	delay := reconciliationBackoff(item.attempt, item.id)
	policyDelay := time.Duration(item.retrySeconds) * time.Second
	if policyDelay > delay {
		delay = policyDelay
	}
	code := string(observation.Outcome)
	if code == "" {
		code = string(checkout.OutcomeUnknown)
	}
	if w.metrics != nil {
		w.metrics.paymentLifecycle("unreconciled")
	}
	return w.finishReconciliation(ctx, item, "no_capture", code, observation.PaymentReference, time.Now().UTC().Add(delay))
}

func (w *Worker) recordReconciliationFailure(ctx context.Context, item reconciliationCandidate, cause error) error {
	failure := classifyProviderReconciliationError(cause)
	if failure.permanent || item.attempt >= reconciliationMaxAttempts {
		issueType := "provider_response_invalid"
		if failure.code == "authentication" {
			issueType = "provider_authentication"
		} else if failure.code == "order_not_found" {
			issueType = "provider_order_missing"
		} else if failure.code == "captured_payment_mismatch" {
			issueType = "capture_mismatch"
		} else if failure.code == "multiple_captured_payments" {
			issueType = "capture_mismatch"
		}
		return w.recordReconciliationAttention(ctx, item, issueType, "", failure.Error())
	}
	delay := reconciliationBackoff(item.attempt, item.id)
	w.log.Warn("provider order reconciliation retry scheduled", "payment_id", item.id, "order_id", item.orderID, "error_code", failure.code, "attempt", item.attempt)
	return w.finishReconciliation(ctx, item, "retry_scheduled", failure.code, "", time.Now().UTC().Add(delay))
}

func (w *Worker) recordReconciliationAttention(ctx context.Context, item reconciliationCandidate, issueType, providerPaymentID, summary string) error {
	w.log.Error("provider reconciliation requires attention", "payment_id", item.id, "order_id", item.orderID, "issue_type", issueType)
	if w.metrics != nil {
		w.metrics.paymentLifecycle("mismatched")
	}
	err := pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE payments SET reconciliation_outcome='attention_required',
			reconciliation_error_code=$2,reconciliation_provider_payment_id=NULLIF($3,''),reconciliation_next_attempt_at=NULL WHERE id=$1`,
			item.id, issueType, providerPaymentID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE reconciliation_attempts SET outcome='attention_required',error_code=$2,
			provider_payment_id=NULLIF($3,''),completed_at=now() WHERE id=$1`, item.attemptID, issueType, providerPaymentID); err != nil {
			return err
		}
		identity := w.providerIdentity()
		return upsertReconciliationIssue(ctx, tx, reconciliationIssue{
			Provider: identity.Provider, Environment: identity.Environment, MerchantAccount: identity.MerchantAccount,
			AccountID: &item.accountID, PaymentID: &item.id,
			Type: issueType, OrderID: item.orderID, PaymentRef: providerPaymentID, Summary: summary,
		})
	})
	if err == nil && w.metrics != nil {
		identity := w.providerIdentity()
		w.metrics.reconciliation(identity.Provider, "attention_required")
		if issueType == "late_capture" {
			w.metrics.lateCapture(identity.Provider, "attention_required")
		}
		w.traceHostedCheckoutByPayment(ctx, "reconciled", item.id, item.attemptID.String())
	}
	return err
}

func reconciliationBackoff(attempt int, paymentID uuid.UUID) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	exponent := min(attempt-1, 8)
	base := time.Minute * time.Duration(1<<exponent)
	digest := sha256.Sum256(append(paymentID[:], byte(attempt)))
	jitter := int64(binary.BigEndian.Uint16(digest[:2])%41) - 20
	return base + time.Duration(int64(base)*jitter/100)
}

func classifyProviderReconciliationError(err error) *providerReconciliationError {
	var failure *providerReconciliationError
	if errors.As(err, &failure) {
		return failure
	}
	return &providerReconciliationError{code: "transport", cause: err}
}

func (w *Worker) fetchProviderObservation(ctx context.Context, orderID string, expectedAmount int64, expectedCurrency string) (checkout.ProviderObservation, error) {
	observation, err := w.provider.FetchPayment(ctx, checkout.FetchRequest{ObjectReference: orderID})
	if err != nil {
		return checkout.ProviderObservation{}, reconciliationAdapterError(err)
	}
	if observation.Identity != w.providerIdentity() || observation.ObjectReference != orderID ||
		observation.Verification != checkout.VerificationProviderFetch || observation.OccurredAt.IsZero() {
		return checkout.ProviderObservation{}, &providerReconciliationError{code: "invalid_response", permanent: true}
	}
	if observation.Money.AmountMinor != 0 || observation.Money.Currency != "" {
		if observation.Money != (checkout.Money{AmountMinor: expectedAmount, Currency: expectedCurrency}) {
			return checkout.ProviderObservation{}, &providerReconciliationError{code: "captured_payment_mismatch", permanent: true}
		}
	}
	if (observation.Outcome == checkout.OutcomeCaptured || observation.Outcome == checkout.OutcomeRefunded ||
		observation.Outcome == checkout.OutcomePartiallyRefunded) && observation.PaymentReference == "" {
		return checkout.ProviderObservation{}, &providerReconciliationError{code: "invalid_response", permanent: true}
	}
	return observation, nil
}

func reconciliationAdapterError(err error) error {
	var failure *checkout.AdapterError
	if !errors.As(err, &failure) {
		return &providerReconciliationError{code: "transport", cause: err}
	}
	switch failure.Code() {
	case checkout.ProviderFailureAuthentication:
		return &providerReconciliationError{code: "authentication", permanent: true, cause: err}
	case checkout.ProviderFailureNotFound:
		return &providerReconciliationError{code: "order_not_found", permanent: true, cause: err}
	case checkout.ProviderFailureMalformedResponse:
		return &providerReconciliationError{code: "invalid_response", permanent: true, cause: err}
	case checkout.ProviderFailureConflict:
		return &providerReconciliationError{code: "multiple_captured_payments", permanent: true, cause: err}
	case checkout.ProviderFailureRateLimited, checkout.ProviderFailureTimeout, checkout.ProviderFailureUnavailable:
		return &providerReconciliationError{code: "provider_transient", cause: err}
	default:
		return &providerReconciliationError{code: "provider_rejected", permanent: true, cause: err}
	}
}

type reconciliationIssue struct {
	Provider, Environment     string
	MerchantAccount           string
	AccountID, PaymentID      *uuid.UUID
	Type, OrderID, PaymentRef string
	RefundRef, Summary        string
	Details                   map[string]any
}

func upsertReconciliationIssue(ctx context.Context, tx pgx.Tx, issue reconciliationIssue) error {
	if issue.Provider == "" {
		issue.Provider = "razorpay"
	}
	if issue.MerchantAccount == "" {
		issue.MerchantAccount = "legacy-unscoped"
	}
	if issue.Details == nil {
		issue.Details = map[string]any{}
	}
	_, err := tx.Exec(ctx, `INSERT INTO reconciliation_issues(provider,provider_environment,provider_merchant_account,account_id,payment_id,issue_type,
		provider_order_id,provider_payment_id,provider_refund_id,summary,details)
		VALUES($1,$2,$3,$4,$5,$6,NULLIF($7,''),NULLIF($8,''),NULLIF($9,''),$10,$11)
		ON CONFLICT (provider,provider_environment,provider_merchant_account,issue_type,COALESCE(payment_id,'00000000-0000-0000-0000-000000000000'::uuid),
			COALESCE(provider_order_id,''),COALESCE(provider_payment_id,''),COALESCE(provider_refund_id,'')) WHERE status<>'resolved'
		DO UPDATE SET last_detected_at=now(),summary=excluded.summary,details=excluded.details,version=reconciliation_issues.version+1`,
		issue.Provider, issue.Environment, issue.MerchantAccount, issue.AccountID, issue.PaymentID, issue.Type,
		issue.OrderID, issue.PaymentRef, issue.RefundRef, issue.Summary, issue.Details)
	return err
}

func (w *Worker) reconcileProviderInventory(ctx context.Context) error {
	if !w.providerConfigured() {
		return nil
	}
	claimed := false
	identity := w.providerIdentity()
	err := pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO provider_reconciliation_checkpoints(provider,provider_environment,provider_merchant_account)
			VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, identity.Provider, identity.Environment, identity.MerchantAccount); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `UPDATE provider_reconciliation_checkpoints SET last_inventory_at=now(),
			last_inventory_outcome='in_progress',updated_at=now() WHERE provider=$1 AND provider_environment=$2
			AND provider_merchant_account=$3
			AND COALESCE(last_inventory_at,'epoch') <= now()-($4::bigint * interval '1 second') RETURNING true`,
			identity.Provider, identity.Environment, identity.MerchantAccount, int64(providerInventoryInterval/time.Second)).Scan(&claimed)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil || !claimed {
		return err
	}
	objects, err := w.provider.ListProviderObjects(ctx, checkout.ProviderInventoryRequest{
		From: time.Now().UTC().Add(-24 * time.Hour), To: time.Now().UTC().Add(time.Minute),
	})
	if err != nil {
		_, _ = w.pool.Exec(ctx, `UPDATE provider_reconciliation_checkpoints SET last_inventory_outcome='failed',updated_at=now()
			WHERE provider=$1 AND provider_environment=$2 AND provider_merchant_account=$3`,
			identity.Provider, identity.Environment, identity.MerchantAccount)
		failure := classifyProviderReconciliationError(reconciliationAdapterError(err))
		if failure.permanent {
			issueType := "provider_response_invalid"
			if failure.code == "authentication" {
				issueType = "provider_authentication"
			}
			issueErr := pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
				return upsertReconciliationIssue(ctx, tx, reconciliationIssue{
					Provider: identity.Provider, Environment: identity.Environment, MerchantAccount: identity.MerchantAccount, Type: issueType,
					Summary: "provider inventory reconciliation requires operator attention",
				})
			})
			if issueErr != nil {
				return errors.Join(err, issueErr)
			}
		}
		return err
	}
	for _, object := range objects {
		if err := w.reconcileProviderObject(ctx, object); err != nil {
			return err
		}
	}
	_, err = w.pool.Exec(ctx, `UPDATE provider_reconciliation_checkpoints SET last_inventory_outcome='completed',updated_at=now()
		WHERE provider=$1 AND provider_environment=$2 AND provider_merchant_account=$3`,
		identity.Provider, identity.Environment, identity.MerchantAccount)
	return err
}

func (w *Worker) reconcileProviderObject(ctx context.Context, object checkout.ProviderObjectSnapshot) error {
	paymentID, parseErr := uuid.Parse(object.BillmeshPaymentReference)
	if parseErr != nil {
		return w.recordOrphanObject(ctx, object, nil, "provider object has no usable Billmesh payment reference")
	}
	identity := w.providerIdentity()
	var accountID uuid.UUID
	var storedObjectID, legacyOrderID *string
	var receipt, environment, operation, currency, merchantAccount string
	var amount int64
	err := w.pool.QueryRow(ctx, `SELECT account_id,provider_object_id,provider_order_id,provider_receipt,provider_environment,
		operation_ref,amount_minor,currency,provider_merchant_account FROM payments WHERE id=$1 AND provider=$2
		AND provider_environment=$3
		AND (provider_merchant_account=$4 OR (provider_merchant_account='legacy-unscoped' AND checkout_contract='legacy_provider'))
		ORDER BY (provider_merchant_account=$4) DESC LIMIT 1`, paymentID, identity.Provider, identity.Environment,
		identity.MerchantAccount).Scan(&accountID, &storedObjectID, &legacyOrderID, &receipt, &environment, &operation, &amount, &currency, &merchantAccount)
	if errors.Is(err, pgx.ErrNoRows) {
		return w.recordOrphanObject(ctx, object, nil, "provider object references a missing Billmesh payment")
	}
	if err != nil {
		return err
	}
	expected := providerObjectExpectation{paymentID: paymentID, accountID: accountID, receipt: receipt, environment: environment,
		operation: operation, currency: currency, amount: amount}
	if !providerObjectMatchesPayment(object, expected) ||
		(merchantAccount != identity.MerchantAccount && merchantAccount != "legacy-unscoped") {
		return pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
			return upsertReconciliationIssue(ctx, tx, reconciliationIssue{
				Provider: identity.Provider, Environment: identity.Environment, MerchantAccount: identity.MerchantAccount,
				AccountID: &accountID, PaymentID: &paymentID,
				Type: "orphan_order", OrderID: object.ObjectReference, Summary: "provider object does not match its Billmesh payment",
			})
		})
	}
	if storedObjectID == nil && legacyOrderID != nil {
		storedObjectID = legacyOrderID
	}
	if storedObjectID == nil {
		_, err = w.pool.Exec(ctx, `UPDATE payments SET provider_order_id=$2,provider_object_id=$2,failure_reason=NULL,
			reconciliation_outcome='order_recovered',reconciliation_next_attempt_at=now(),updated_at=now()
			WHERE id=$1 AND provider_order_id IS NULL AND provider_object_id IS NULL`, paymentID, object.ObjectReference)
		return err
	}
	if *storedObjectID != object.ObjectReference {
		return w.recordOrphanObject(ctx, object, &paymentID, "provider object conflicts with the stored Billmesh object")
	}
	if legacyOrderID != nil && *legacyOrderID != object.ObjectReference {
		return w.recordOrphanObject(ctx, object, &paymentID, "provider object conflicts with the stored legacy provider order")
	}
	if legacyOrderID == nil {
		_, err = w.pool.Exec(ctx, `UPDATE payments SET provider_order_id=$2,provider_object_id=$2,failure_reason=NULL,
			reconciliation_outcome='order_recovered',reconciliation_next_attempt_at=now(),updated_at=now()
			WHERE id=$1 AND (provider_order_id IS NULL OR provider_order_id=$2)`, paymentID, object.ObjectReference)
		return err
	}
	return nil
}

func providerObjectMatchesPayment(object checkout.ProviderObjectSnapshot, expected providerObjectExpectation) bool {
	return object.ObjectReference != "" && object.IdempotencyReference == expected.receipt &&
		object.Money == (checkout.Money{AmountMinor: expected.amount, Currency: expected.currency}) &&
		object.BillmeshPaymentReference == expected.paymentID.String() &&
		object.BillmeshAccountReference == expected.accountID.String() &&
		object.BillmeshEnvironment == expected.environment && object.OperationReference == expected.operation &&
		!object.OccurredAt.IsZero() && object.Outcome != checkout.OutcomeUnknown
}

func (w *Worker) recordOrphanObject(ctx context.Context, object checkout.ProviderObjectSnapshot, paymentID *uuid.UUID, summary string) error {
	observation, fetchErr := w.fetchProviderObservation(ctx, object.ObjectReference, object.Money.AmountMinor, object.Money.Currency)
	if fetchErr != nil {
		return fetchErr
	}
	issueType := "orphan_order"
	if observation.Outcome == checkout.OutcomeCaptured {
		issueType = "captured_payment_missing"
	}
	identity := w.providerIdentity()
	return pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		return upsertReconciliationIssue(ctx, tx, reconciliationIssue{
			Provider: identity.Provider, Environment: identity.Environment, MerchantAccount: identity.MerchantAccount,
			PaymentID: paymentID, Type: issueType,
			OrderID: object.ObjectReference, PaymentRef: observation.PaymentReference, Summary: summary,
		})
	})
}

func (w *Worker) reconcileFinancialRecords(ctx context.Context) error {
	if !w.providerConfigured() {
		return nil
	}
	identity := w.providerIdentity()
	rows, err := w.pool.Query(ctx, `SELECT id,account_id,COALESCE(provider_object_id,provider_order_id),provider_payment_id,purpose,amount_minor,currency
		FROM payments WHERE provider=$1 AND provider_environment=$2 AND status IN ('captured','refunded')
		AND (provider_merchant_account=$3 OR (provider_merchant_account='legacy-unscoped' AND checkout_contract='legacy_provider'))
		AND COALESCE(provider_object_id,provider_order_id) IS NOT NULL AND provider_payment_id IS NOT NULL
		AND COALESCE(finance_reconciled_at,'epoch') <= now()-($4::bigint * interval '1 second')
		ORDER BY COALESCE(finance_reconciled_at,'epoch'),id LIMIT 100`, identity.Provider, identity.Environment,
		identity.MerchantAccount, int64(financeInterval/time.Second))
	if err != nil {
		return err
	}
	type financialCandidate struct {
		id, accountID                uuid.UUID
		orderID, paymentRef, purpose string
		amount                       int64
		currency                     string
	}
	items := make([]financialCandidate, 0, 100)
	for rows.Next() {
		var item financialCandidate
		if err := rows.Scan(&item.id, &item.accountID, &item.orderID, &item.paymentRef, &item.purpose, &item.amount, &item.currency); err != nil {
			rows.Close()
			return err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, item := range items {
		if err := w.reconcileFinancialRecord(ctx, item.id, item.accountID, item.orderID, item.paymentRef, item.purpose, item.amount, item.currency); err != nil {
			w.log.Warn("financial reconciliation failed", "payment_id", item.id, "error", err)
		}
	}
	return nil
}

func (w *Worker) reconcileFinancialRecord(ctx context.Context, paymentID, accountID uuid.UUID, orderID, paymentRef, purpose string, amount int64, currency string) error {
	provider, err := w.provider.FetchPayment(ctx, checkout.FetchRequest{ObjectReference: paymentRef})
	if err != nil {
		if issueType, permanent := reconciliationAdapterIssue(err); permanent {
			return w.recordFinanceIssue(ctx, paymentID, accountID, orderID, paymentRef, issueType,
				"provider payment lookup requires operator attention")
		}
		_, _ = w.pool.Exec(ctx, `UPDATE payments SET finance_reconciled_at=now(),finance_reconciliation_outcome='provider_unavailable' WHERE id=$1`, paymentID)
		return reconciliationAdapterError(err)
	}
	if provider.Identity != w.providerIdentity() || provider.PaymentReference != paymentRef || provider.ObjectReference != orderID ||
		provider.Money != (checkout.Money{AmountMinor: amount, Currency: currency}) ||
		(provider.Outcome != checkout.OutcomeCaptured && provider.Outcome != checkout.OutcomeRefunded &&
			provider.Outcome != checkout.OutcomePartiallyRefunded) {
		return w.recordFinanceIssue(ctx, paymentID, accountID, orderID, paymentRef, "capture_mismatch", "captured provider payment does not match Billmesh")
	}
	var invoiceCount, fulfillmentCount, ledgerCount int
	if err := w.pool.QueryRow(ctx, `SELECT count(*) FROM invoices WHERE payment_id=$1 AND status IN ('paid','refunded')
		AND total_minor=$2 AND currency=$3`, paymentID, amount, currency).Scan(&invoiceCount); err != nil {
		return err
	}
	if purpose == "subscription_transition" {
		err = w.pool.QueryRow(ctx, `SELECT count(*) FROM subscription_transitions WHERE payment_id=$1 AND status IN ('completed','processing')`, paymentID).Scan(&fulfillmentCount)
		ledgerCount = 1
	} else {
		err = w.pool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM credit_grants WHERE operation_ref=$1),
			(SELECT count(*) FROM credit_ledger WHERE operation_ref=$2)`,
			"payment:"+paymentID.String(), "grant:payment:"+paymentID.String()).Scan(&fulfillmentCount, &ledgerCount)
	}
	if err != nil {
		return err
	}
	if invoiceCount != 1 {
		return w.recordFinanceIssue(ctx, paymentID, accountID, orderID, paymentRef, "invoice_mismatch", "captured payment does not have exactly one matching invoice")
	}
	if fulfillmentCount != 1 || ledgerCount != 1 {
		return w.recordFinanceIssue(ctx, paymentID, accountID, orderID, paymentRef, "ledger_mismatch", "captured payment is absent from the fulfilled ledger")
	}
	refunds, err := w.provider.ListProviderRefunds(ctx, paymentRef)
	if err != nil {
		if issueType, permanent := reconciliationAdapterIssue(err); permanent {
			return w.recordFinanceIssue(ctx, paymentID, accountID, orderID, paymentRef, issueType,
				"provider refund inventory requires operator attention")
		}
		return reconciliationAdapterError(err)
	}
	providerRefunds := make(map[string]checkout.ProviderRefundSnapshot, len(refunds))
	for _, refund := range refunds {
		if refund.Outcome != checkout.OutcomeRefunded {
			continue
		}
		providerRefunds[refund.RefundReference] = refund
		var matches int
		if err := w.pool.QueryRow(ctx, `SELECT count(*) FROM refunds r JOIN credit_notes cn ON cn.refund_id=r.id
			WHERE r.payment_id=$1 AND r.provider_refund_id=$2 AND r.amount_minor=$3 AND cn.amount_minor=$3 AND cn.currency=$4`,
			paymentID, refund.RefundReference, refund.Money.AmountMinor, refund.Money.Currency).Scan(&matches); err != nil {
			return err
		}
		if matches != 1 {
			return w.recordFinanceIssueWithRefund(ctx, paymentID, accountID, orderID, paymentRef, refund.RefundReference, "refund_mismatch", "provider refund does not match one Billmesh refund and credit note")
		}
	}
	rows, err := w.pool.Query(ctx, `SELECT provider_refund_id,amount_minor FROM refunds WHERE payment_id=$1`, paymentID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var refundID string
		var refundAmount int64
		if err := rows.Scan(&refundID, &refundAmount); err != nil {
			return err
		}
		providerRefund, found := providerRefunds[refundID]
		if !found || providerRefund.Money.AmountMinor != refundAmount || providerRefund.Money.Currency != currency {
			rows.Close()
			return w.recordFinanceIssueWithRefund(ctx, paymentID, accountID, orderID, paymentRef, refundID, "refund_mismatch", "Billmesh refund is absent or different in the provider records")
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = w.pool.Exec(ctx, `UPDATE payments SET finance_reconciled_at=now(),finance_reconciliation_outcome='matched' WHERE id=$1`, paymentID)
	return err
}

func reconciliationAdapterIssue(err error) (string, bool) {
	failure := classifyProviderReconciliationError(reconciliationAdapterError(err))
	if !failure.permanent {
		return "", false
	}
	if failure.code == "authentication" {
		return "provider_authentication", true
	}
	return "provider_response_invalid", true
}

func (w *Worker) recordFinanceIssue(ctx context.Context, paymentID, accountID uuid.UUID, orderID, paymentRef, issueType, summary string) error {
	return w.recordFinanceIssueWithRefund(ctx, paymentID, accountID, orderID, paymentRef, "", issueType, summary)
}

func (w *Worker) recordFinanceIssueWithRefund(ctx context.Context, paymentID, accountID uuid.UUID, orderID, paymentRef, refundRef, issueType, summary string) error {
	return pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE payments SET finance_reconciled_at=now(),finance_reconciliation_outcome='mismatch' WHERE id=$1`, paymentID); err != nil {
			return err
		}
		identity := w.providerIdentity()
		return upsertReconciliationIssue(ctx, tx, reconciliationIssue{
			Provider: identity.Provider, Environment: identity.Environment, MerchantAccount: identity.MerchantAccount,
			AccountID: &accountID, PaymentID: &paymentID,
			Type: issueType, OrderID: orderID, PaymentRef: paymentRef, RefundRef: refundRef, Summary: summary,
		})
	})
}

func safeResolutionNote(value string) (string, bool) {
	value = strings.TrimSpace(value)
	return value, len(value) >= 3 && len(value) <= 1000
}
