package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tociva/billmesh/internal/checkout"
	razorpayprovider "github.com/tociva/billmesh/internal/providers/razorpay"
)

var (
	errInvalidProviderOrder     = errors.New("invalid provider order response")
	errProviderOrderRejected    = errors.New("provider rejected order")
	errProviderOrderUnavailable = errors.New("payment provider unavailable")
)

const (
	razorpayRecoveryPages = 5
	razorpayRecoveryCount = 100
)

// Provider wire snapshots remain only for inventory reconciliation. Order
// creation and deterministic recovery are owned by the Razorpay adapter.
type razorpayOrder struct {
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

type razorpayOrderExpectation struct {
	PaymentID    uuid.UUID
	AccountID    uuid.UUID
	Amount       int64
	Currency     string
	Receipt      string
	Environment  string
	OperationRef string
	CreatedAt    time.Time
}

func (e razorpayOrderExpectation) notes() map[string]string {
	return map[string]string{
		"billmesh_payment_id": e.PaymentID.String(), "billmesh_account_id": e.AccountID.String(),
		"billmesh_environment": e.Environment, "billmesh_operation_ref": e.OperationRef,
	}
}

type razorpayHTTPError struct{ Status int }

func (e *razorpayHTTPError) Error() string { return fmt.Sprintf("provider order status %d", e.Status) }
func razorpayReceipt(environment, operationRef string) string {
	return razorpayprovider.Receipt(environment, operationRef)
}

func (a *API) ensureStoredRazorpayOrder(ctx context.Context, paymentID uuid.UUID) (razorpayOrder, error) {
	conn, err := a.pool.Acquire(ctx)
	if err != nil {
		return razorpayOrder{}, err
	}
	defer conn.Release()
	lockKey := "razorpay-order:" + paymentID.String()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtextextended($1,0))`, lockKey); err != nil {
		return razorpayOrder{}, err
	}
	defer func() {
		unlock, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_, _ = conn.Exec(unlock, `SELECT pg_advisory_unlock(hashtextextended($1,0))`, lockKey)
	}()

	var expected razorpayOrderExpectation
	var productID, subjectID uuid.UUID
	var purpose string
	var existing, priorFailure *string
	err = conn.QueryRow(ctx, `SELECT p.id,p.account_id,p.amount_minor,p.currency,p.operation_ref,p.provider_receipt,p.provider_environment,
		p.created_at,p.provider_order_id,p.failure_reason,p.purpose,COALESCE(cp.product_id,st.product_id),COALESCE(p.transition_id,p.credit_pack_id)
		FROM payments p LEFT JOIN credit_packs cp ON cp.id=p.credit_pack_id LEFT JOIN subscription_transitions st ON st.id=p.transition_id
		WHERE p.id=$1 AND p.provider='razorpay'`, paymentID).Scan(&expected.PaymentID, &expected.AccountID, &expected.Amount, &expected.Currency,
		&expected.OperationRef, &expected.Receipt, &expected.Environment, &expected.CreatedAt, &existing, &priorFailure, &purpose, &productID, &subjectID)
	if err != nil {
		return razorpayOrder{}, err
	}
	if existing != nil && *existing != "" {
		return razorpayOrder{ID: *existing}, nil
	}
	if a.provider == nil {
		return razorpayOrder{}, errProviderOrderUnavailable
	}
	started := time.Now()
	if a.metrics != nil {
		a.metrics.orderCreate("attempt", 0)
	}
	request := checkout.ProviderObjectRequest{
		SessionID: paymentID, PaymentID: paymentID, AccountID: expected.AccountID, ProductID: productID, SubjectID: subjectID,
		Purpose: checkout.Purpose(purpose), Money: checkout.Money{AmountMinor: expected.Amount, Currency: expected.Currency}, OperationReference: expected.OperationRef,
	}
	var created checkout.ProviderObject
	if priorFailure != nil && *priorFailure != "" {
		created, err = a.provider.RecoverOrCreateAt(ctx, request, expected.CreatedAt)
	} else {
		created, err = a.provider.CreateOrRecoverAt(ctx, request, expected.CreatedAt)
	}
	if err != nil {
		mapped := mapProviderOrderError(err)
		reason, outcome := "provider_unavailable", "ambiguous"
		if errors.Is(mapped, errInvalidProviderOrder) {
			reason, outcome = "provider_response_invalid", "failure"
		}
		if errors.Is(mapped, errProviderOrderRejected) {
			reason, outcome = "provider_rejected_order", "failure"
		}
		if a.metrics != nil {
			a.metrics.orderCreate(outcome, time.Since(started))
		}
		_, _ = conn.Exec(ctx, `UPDATE payments SET failure_reason=$2,updated_at=now() WHERE id=$1`, paymentID, reason)
		return razorpayOrder{}, mapped
	}
	if a.metrics != nil {
		a.metrics.orderCreate("success", time.Since(started))
	}
	attached, err := a.attachRazorpayOrder(ctx, conn, expected, razorpayOrder{ID: created.ObjectReference})
	if err != nil {
		_, _ = conn.Exec(ctx, `UPDATE payments SET failure_reason='provider_attach_failed',updated_at=now() WHERE id=$1`, paymentID)
		return razorpayOrder{}, err
	}
	return attached, nil
}

func mapProviderOrderError(err error) error {
	var failure *checkout.AdapterError
	if !errors.As(err, &failure) {
		return fmt.Errorf("%w: %v", errProviderOrderUnavailable, err)
	}
	switch failure.Code() {
	case checkout.ProviderFailureMalformedResponse, checkout.ProviderFailureAuthentication, checkout.ProviderFailureUnsupportedCurrency:
		return fmt.Errorf("%w: %s", errInvalidProviderOrder, failure.Code())
	default:
		return fmt.Errorf("%w: %s", errProviderOrderUnavailable, failure.Code())
	}
}

func (a *API) ensureTransitionRazorpayOrder(ctx context.Context, transitionID uuid.UUID) error {
	var paymentID uuid.UUID
	err := a.pool.QueryRow(ctx, `SELECT id FROM payments WHERE transition_id=$1`, transitionID).Scan(&paymentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := a.ensureStoredRazorpayOrder(ctx, paymentID); err != nil {
		return err
	}
	_, err = a.pool.Exec(ctx, `UPDATE subscription_transitions SET failure_code=NULL,updated_at=now() WHERE id=$1`, transitionID)
	return err
}

func (a *API) attachRazorpayOrder(ctx context.Context, conn *pgxpool.Conn, expected razorpayOrderExpectation, order razorpayOrder) (razorpayOrder, error) {
	tag, err := conn.Exec(ctx, `UPDATE payments SET provider_order_id=$2,provider_object_id=$2,failure_reason=NULL,updated_at=now() WHERE id=$1 AND provider_order_id IS NULL`, expected.PaymentID, order.ID)
	if err != nil {
		return razorpayOrder{}, err
	}
	if tag.RowsAffected() != 1 {
		var existing string
		if err := conn.QueryRow(ctx, `SELECT provider_order_id FROM payments WHERE id=$1`, expected.PaymentID).Scan(&existing); err != nil {
			return razorpayOrder{}, err
		}
		if existing != order.ID {
			return razorpayOrder{}, errors.New("payment is already attached to a different provider order")
		}
	}
	return order, nil
}

func writeProviderOrderError(w http.ResponseWriter, err error) {
	if errors.Is(err, errInvalidProviderOrder) || errors.Is(err, errProviderOrderRejected) {
		writeCodedError(w, http.StatusBadGateway, "invalid_provider_response", "payment provider returned an invalid order")
		return
	}
	writeCodedError(w, http.StatusServiceUnavailable, "payment_provider_unavailable", "payment provider unavailable")
}
func isProviderOrderError(err error) bool {
	return errors.Is(err, errInvalidProviderOrder) || errors.Is(err, errProviderOrderRejected) || errors.Is(err, errProviderOrderUnavailable)
}
