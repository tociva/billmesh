package app

import (
	"context"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tociva/billmesh/internal/checkout"
)

// hostedCheckoutTrace is deliberately limited to Billmesh correlation data.
// Tokens, financial data, customer data, and raw provider references must never
// be added to this record.
type hostedCheckoutTrace struct {
	event, purpose, requestID, providerEventID, reconciliationID string
	sessionID, accountID, paymentID                              uuid.UUID
	transitionID, purchaseID                                     *uuid.UUID
}

func writeHostedCheckoutTrace(log *slog.Logger, trace hostedCheckoutTrace) {
	if log == nil {
		return
	}
	attributes := []any{
		"event", boundedCheckoutTraceEvent(trace.event),
		"purpose", boundedCheckoutPurpose(trace.purpose),
		"checkout_session_id", trace.sessionID,
		"account_id", trace.accountID,
		"payment_id", trace.paymentID,
	}
	if trace.transitionID != nil {
		attributes = append(attributes, "payable_resource_type", "subscription_transition", "payable_resource_id", *trace.transitionID)
	}
	if trace.purchaseID != nil {
		attributes = append(attributes, "payable_resource_type", "credit_pack_purchase", "payable_resource_id", *trace.purchaseID)
	}
	if trace.providerEventID != "" {
		attributes = append(attributes, "provider_event_id", trace.providerEventID)
	}
	if trace.reconciliationID != "" {
		attributes = append(attributes, "reconciliation_id", trace.reconciliationID)
	}
	if trace.requestID != "" {
		attributes = append(attributes, "request_id", trace.requestID)
	}
	log.Info("hosted checkout trace", attributes...)
}

func boundedCheckoutTraceEvent(event string) string {
	return boundedMetricValue(event, "created", "launched", "processing", "completed", "failed", "cancelled", "expired", "reconciled", "refund_processed")
}

func (a *API) traceHostedCheckout(_ context.Context, event string, row hostedCheckoutSessionRow, providerEventID, reconciliationID, requestID string) {
	writeHostedCheckoutTrace(a.log, hostedCheckoutTrace{
		event: event, purpose: row.purpose, requestID: requestID, providerEventID: providerEventID, reconciliationID: reconciliationID,
		sessionID: row.id, accountID: row.accountID, paymentID: row.paymentID, transitionID: row.transitionID, purchaseID: row.purchaseID,
	})
}

func (a *API) traceHostedCheckoutByProviderObject(ctx context.Context, event string, identity checkout.AdapterIdentity,
	objectReference, providerEventID, requestID string) {
	var row hostedCheckoutSessionRow
	err := a.pool.QueryRow(ctx, `SELECT cs.id,cs.account_id,cs.payment_id,cs.subscription_transition_id,
		cs.credit_pack_purchase_id,cs.purpose FROM checkout_sessions cs JOIN payments p ON p.id=cs.payment_id
		WHERE p.provider=$1 AND p.provider_environment=$2 AND p.provider_merchant_account=$3
		AND COALESCE(p.provider_object_id,p.provider_order_id)=$4`, identity.Provider, identity.Environment,
		identity.MerchantAccount, objectReference).Scan(&row.id, &row.accountID, &row.paymentID, &row.transitionID, &row.purchaseID, &row.purpose)
	if err == nil {
		a.traceHostedCheckout(ctx, event, row, providerEventID, "", requestID)
	} else if err != pgx.ErrNoRows {
		a.log.Warn("hosted checkout trace correlation failed", "event", boundedCheckoutTraceEvent(event), "error", err)
	}
}

func (a *API) observeHostedCheckoutByProviderObject(ctx context.Context, identity checkout.AdapterIdentity,
	objectReference, providerEventID, requestID string, outcome checkout.PaymentOutcome) {
	var row hostedCheckoutSessionRow
	err := a.pool.QueryRow(ctx, `SELECT cs.id,cs.account_id,cs.payment_id,cs.subscription_transition_id,
		cs.credit_pack_purchase_id,cs.purpose,cs.state FROM checkout_sessions cs JOIN payments p ON p.id=cs.payment_id
		WHERE p.provider=$1 AND p.provider_environment=$2 AND p.provider_merchant_account=$3
		AND COALESCE(p.provider_object_id,p.provider_order_id)=$4`, identity.Provider, identity.Environment,
		identity.MerchantAccount, objectReference).Scan(&row.id, &row.accountID, &row.paymentID, &row.transitionID, &row.purchaseID, &row.purpose, &row.state)
	if err == pgx.ErrNoRows {
		return
	}
	if err != nil {
		a.log.Warn("hosted checkout trace correlation failed", "event", "provider_observation", "error", err)
		return
	}
	event := boundedMetricValue(row.state, "processing", "completed", "failed", "cancelled", "expired")
	if event != "other" {
		a.metrics.checkoutSession(row.purpose, event)
		a.traceHostedCheckout(ctx, event, row, providerEventID, "", requestID)
	}
	if outcome == checkout.OutcomeCaptured && row.state == "expired" {
		a.metrics.lateCapture(identity.Provider, "detected")
	}
}

func (w *Worker) traceHostedCheckoutByPayment(ctx context.Context, event string, paymentID uuid.UUID, reconciliationID string) {
	var row hostedCheckoutSessionRow
	err := w.pool.QueryRow(ctx, `SELECT id,account_id,payment_id,subscription_transition_id,credit_pack_purchase_id,purpose
		FROM checkout_sessions WHERE payment_id=$1`, paymentID).Scan(
		&row.id, &row.accountID, &row.paymentID, &row.transitionID, &row.purchaseID, &row.purpose)
	if err == nil {
		writeHostedCheckoutTrace(w.log, hostedCheckoutTrace{
			event: event, purpose: row.purpose, reconciliationID: reconciliationID,
			sessionID: row.id, accountID: row.accountID, paymentID: row.paymentID,
			transitionID: row.transitionID, purchaseID: row.purchaseID,
		})
	} else if err != pgx.ErrNoRows {
		w.log.Warn("hosted checkout trace correlation failed", "event", boundedCheckoutTraceEvent(event), "error", err)
	}
}
