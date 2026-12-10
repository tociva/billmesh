package app

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/tociva/billmesh/internal/checkout"
)

func (a *API) observeHostedCheckoutByProviderObject(ctx context.Context, identity checkout.AdapterIdentity,
	objectReference string, outcome checkout.PaymentOutcome) {
	var row hostedCheckoutSessionRow
	err := a.pool.QueryRow(ctx, `SELECT cs.id,cs.account_id,cs.payment_id,cs.subscription_transition_id,
		cs.credit_pack_purchase_id,cs.purpose,cs.state FROM checkout_sessions cs JOIN payments p ON p.id=cs.payment_id
		WHERE p.provider=$1 AND p.provider_environment=$2 AND p.provider_merchant_account=$3
		AND p.provider_object_id=$4`, identity.Provider, identity.Environment,
		identity.MerchantAccount, objectReference).Scan(&row.id, &row.accountID, &row.paymentID, &row.transitionID, &row.purchaseID, &row.purpose, &row.state)
	if err == pgx.ErrNoRows {
		return
	}
	if err != nil {
		a.log.Warn("hosted checkout observation correlation failed", "error", err)
		return
	}
	event := boundedMetricValue(row.state, "processing", "completed", "failed", "cancelled", "expired")
	if event != "other" {
		a.metrics.checkoutSession(row.purpose, event)
	}
	if outcome == checkout.OutcomeCaptured && row.state == "expired" {
		a.metrics.lateCapture(identity.Provider, "detected")
	}
}
