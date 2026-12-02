package app

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tociva/billmesh/internal/auth"
	"github.com/tociva/billmesh/internal/checkout"
	"github.com/tociva/billmesh/internal/config"
)

type hostedCheckoutRuntime struct {
	baseURL              string
	tokens               *checkout.TokenManager
	provider             checkout.ProviderAdapter
	returnURLs           map[string]*checkout.ReturnURLPolicy
	fallbackURL          string
	emitResponses        bool
	serveUI              bool
	genericOrchestration bool
	selectedProvider     string
	cohorts              []config.HostedCheckoutCohortConfig
}

type issuedHostedSession struct {
	id        uuid.UUID
	token     string
	tokenHash [32]byte
	checkout  checkout.HostedCheckout
}

// hostedSessionPersistence is the provider-neutral persistence contract used by
// every paid resource. Purpose-specific handlers create their payable resource
// and payment snapshot, then delegate the checkout-session row to this service.
type hostedSessionPersistence struct {
	purpose                  checkout.Purpose
	transitionID, purchaseID *uuid.UUID
	accountID, productID     uuid.UUID
	paymentID                uuid.UUID
	amountMinor              int64
	currency                 string
	branding                 map[string]any
	idempotencyKey           string
	requestHash              string
}

func (spec hostedSessionPersistence) validate() error {
	if !spec.purpose.Valid() || spec.accountID == uuid.Nil || spec.productID == uuid.Nil || spec.paymentID == uuid.Nil ||
		spec.amountMinor <= 0 || spec.currency == "" || spec.idempotencyKey == "" || spec.requestHash == "" {
		return errors.New("hosted checkout session persistence is incomplete")
	}
	if spec.purpose == checkout.PurposeSubscriptionTransition && (spec.transitionID == nil || spec.purchaseID != nil) {
		return errors.New("subscription checkout requires only a transition subject")
	}
	if spec.purpose == checkout.PurposeCreditPackPurchase && (spec.purchaseID == nil || spec.transitionID != nil) {
		return errors.New("credit-pack checkout requires only a purchase subject")
	}
	return nil
}

func (a *API) hostedCheckoutEnabled() bool {
	return a.hostedCheckoutConfigured() && a.hostedCheckout.emitResponses &&
		a.hostedCheckout.serveUI && a.hostedCheckout.genericOrchestration
}

func (a *API) hostedCheckoutConfigured() bool {
	return a.hostedCheckout != nil && a.hostedCheckout.tokens != nil && a.hostedCheckout.provider != nil
}

func (a *API) hostedCheckoutUIEnabled() bool {
	return a.hostedCheckoutConfigured() && a.hostedCheckout.serveUI
}

func (a *API) hostedCheckoutEnabledFor(claims *auth.Claims, accountID uuid.UUID, purpose checkout.Purpose, currency string) bool {
	if !a.hostedCheckoutEnabled() || claims == nil || accountID == uuid.Nil || !purpose.Valid() {
		return false
	}
	if a.hostedCheckout.cohorts == nil {
		return true
	}
	bucketKey := claims.App + "\x00" + claims.Environment + "\x00" + accountID.String()
	digest := sha256.Sum256([]byte(bucketKey))
	bucket := int(binary.BigEndian.Uint64(digest[:8]) % 10_000)
	for _, cohort := range a.hostedCheckout.cohorts {
		if cohort.Application != claims.App || cohort.Environment != claims.Environment ||
			cohort.Provider != a.hostedCheckout.selectedProvider || bucket >= cohort.CohortBasisPoints ||
			!containsHostedRolloutValue(cohort.Purposes, string(purpose)) {
			continue
		}
		if len(cohort.Currencies) == 0 || containsHostedRolloutValue(cohort.Currencies, currency) {
			return true
		}
	}
	return false
}

func containsHostedRolloutValue(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func (a *API) issueHostedSession(claims *auth.Claims, accountID uuid.UUID, expiresAt time.Time, successURL, cancelURL string) (issuedHostedSession, error) {
	if !a.hostedCheckoutEnabled() || claims == nil {
		return issuedHostedSession{}, errors.New("hosted checkout is not configured")
	}
	if err := a.validateHostedReturnURLs(claims.App, claims.Environment, successURL, cancelURL); err != nil {
		return issuedHostedSession{}, err
	}
	sessionID := uuid.New()
	issued, err := a.hostedCheckout.tokens.Issue(checkout.TokenBinding{
		Application: claims.App, Environment: claims.Environment, AccountID: accountID,
		SessionID: sessionID, ExpiresAt: expiresAt.UTC(), Version: checkout.CheckoutTokenVersion,
	})
	if err != nil {
		return issuedHostedSession{}, err
	}
	public := checkout.NewHostedCheckout(a.hostedCheckout.baseURL+"/session/"+issued.Value, expiresAt.UTC(), successURL, cancelURL)
	if err := public.Validate(); err != nil {
		return issuedHostedSession{}, err
	}
	return issuedHostedSession{id: sessionID, token: issued.Value, tokenHash: issued.Record.Hash, checkout: public}, nil
}

func returnURLPolicyKey(application, environment string) string {
	return application + "\x00" + environment
}

func (a *API) hostedReturnURLPolicy(application, environment string) *checkout.ReturnURLPolicy {
	if a.hostedCheckout == nil {
		return nil
	}
	return a.hostedCheckout.returnURLs[returnURLPolicyKey(application, environment)]
}

func (a *API) validateHostedReturnURLs(application, environment, successURL, cancelURL string) error {
	policy := a.hostedReturnURLPolicy(application, environment)
	if policy == nil {
		return fmt.Errorf("no hosted checkout return URLs registered for application %q environment %q", application, environment)
	}
	return policy.ValidateCreation(successURL, cancelURL)
}

func (a *API) insertHostedTransitionPayment(ctx context.Context, tx pgx.Tx, claims *auth.Claims, session issuedHostedSession,
	transitionID, paymentID, accountID uuid.UUID, plan transitionPlan, idempotencyKey, requestHash, requestID string) error {
	identity := a.hostedCheckout.provider.Identity()
	if err := identity.Validate(); err != nil {
		return err
	}
	operationRef := "transition:" + transitionID.String()
	if _, err := tx.Exec(ctx, `INSERT INTO payments(id,account_id,provider,status,amount_minor,currency,operation_ref,purpose,transition_id,
		checkout_expires_at,provider_environment,provider_merchant_account,checkout_contract,request_id)
		VALUES($1,$2,$3,'created',$4,$5,$6,'subscription_transition',$7,$8,$9,$10,'hosted_v1',$11)`,
		paymentID, accountID, identity.Provider, plan.PriceMinor, plan.Currency, operationRef, transitionID,
		session.checkout.ExpiresAt, identity.Environment, identity.MerchantAccount, requestID); err != nil {
		return err
	}
	branding := map[string]any{
		"merchant":     map[string]any{"display_name": "Billmesh", "logo_url": nil, "accent_color": "#2563EB"},
		"product_name": plan.Product, "item_name": plan.Name, "item_description": plan.Description,
		"amount_minor": fmt.Sprint(plan.PriceMinor), "currency": plan.Currency,
	}
	return a.insertHostedCheckoutSession(ctx, tx, claims, identity, session, hostedSessionPersistence{
		purpose: checkout.PurposeSubscriptionTransition, transitionID: &transitionID,
		accountID: accountID, productID: plan.ProductID, paymentID: paymentID,
		amountMinor: plan.PriceMinor, currency: plan.Currency, branding: branding,
		idempotencyKey: idempotencyKey, requestHash: requestHash,
	})
}

func (a *API) insertHostedCreditPackPayment(ctx context.Context, tx pgx.Tx, claims *auth.Claims, session issuedHostedSession,
	purchaseID, paymentID, accountID uuid.UUID, pack creditPackCheckoutSpec, idempotencyKey, requestHash, requestID string) error {
	identity := a.hostedCheckout.provider.Identity()
	if err := identity.Validate(); err != nil {
		return err
	}
	operationRef := "credit-pack-purchase:" + purchaseID.String()
	if _, err := tx.Exec(ctx, `INSERT INTO payments(id,account_id,provider,status,amount_minor,currency,credit_pack_id,credits,
		operation_ref,purpose,checkout_expires_at,provider_environment,provider_merchant_account,checkout_contract,request_id)
		VALUES($1,$2,$3,'created',$4,$5,$6,$7,$8,'credit_pack_purchase',$9,$10,$11,'hosted_v1',$12)`,
		paymentID, accountID, identity.Provider, pack.AmountMinor, pack.Currency, pack.ID, pack.Credits, operationRef,
		session.checkout.ExpiresAt, identity.Environment, identity.MerchantAccount, requestID); err != nil {
		return err
	}
	branding := map[string]any{
		"merchant":     map[string]any{"display_name": "Billmesh", "logo_url": nil, "accent_color": "#2563EB"},
		"product_name": pack.ProductName, "item_name": pack.Name, "item_description": "Credit pack",
		"amount_minor": fmt.Sprint(pack.AmountMinor), "currency": pack.Currency,
	}
	return a.insertHostedCheckoutSession(ctx, tx, claims, identity, session, hostedSessionPersistence{
		purpose: checkout.PurposeCreditPackPurchase, purchaseID: &purchaseID,
		accountID: accountID, productID: pack.ProductID, paymentID: paymentID,
		amountMinor: pack.AmountMinor, currency: pack.Currency, branding: branding,
		idempotencyKey: idempotencyKey, requestHash: requestHash,
	})
}

func (a *API) insertHostedCheckoutSession(ctx context.Context, tx pgx.Tx, claims *auth.Claims, identity checkout.AdapterIdentity,
	session issuedHostedSession, spec hostedSessionPersistence) error {
	if claims == nil {
		return errors.New("hosted checkout session persistence is incomplete")
	}
	if err := spec.validate(); err != nil {
		return err
	}
	processingDeadline := session.checkout.ExpiresAt.Add(24 * time.Hour)
	_, err := tx.Exec(ctx, `INSERT INTO checkout_sessions(
		id,purpose,subscription_transition_id,credit_pack_purchase_id,account_id,product_id,application,environment,payment_id,
		amount_minor,currency,state,token_hash,token_version,success_url,cancel_url,branding_snapshot,
		provider,provider_environment,provider_merchant_account,adapter_contract_version,operation,
		idempotency_key,request_hash,expires_at,processing_deadline_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,'open',$12,$13,$14,$15,$16,
		$17,$18,$19,$20,'create',$21,$22,$23,$24)`,
		session.id, spec.purpose, spec.transitionID, spec.purchaseID, spec.accountID, spec.productID,
		claims.App, claims.Environment, spec.paymentID, spec.amountMinor, spec.currency,
		session.tokenHash[:], checkout.CheckoutTokenVersion, session.checkout.SuccessURL, session.checkout.CancelURL,
		spec.branding, identity.Provider, identity.Environment, identity.MerchantAccount, identity.ContractVersion,
		spec.idempotencyKey, spec.requestHash, session.checkout.ExpiresAt, processingDeadline)
	return err
}

func (a *API) ensureHostedProviderObject(ctx context.Context, paymentID uuid.UUID) (checkout.ProviderObject, error) {
	if !a.hostedCheckoutConfigured() {
		return checkout.ProviderObject{}, errProviderOrderUnavailable
	}
	conn, err := a.pool.Acquire(ctx)
	if err != nil {
		return checkout.ProviderObject{}, err
	}
	defer conn.Release()
	lockKey := "provider-object:" + paymentID.String()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtextextended($1,0))`, lockKey); err != nil {
		return checkout.ProviderObject{}, err
	}
	defer func() {
		unlock, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_, _ = conn.Exec(unlock, `SELECT pg_advisory_unlock(hashtextextended($1,0))`, lockKey)
	}()

	var request checkout.ProviderObjectRequest
	var identity checkout.AdapterIdentity
	var existing, receipt *string
	var sessionState string
	var sessionExpiresAt time.Time
	err = conn.QueryRow(ctx, `SELECT p.id,p.account_id,p.amount_minor,p.currency,p.operation_ref,p.purpose,
		cs.product_id,COALESCE(p.transition_id,cs.credit_pack_purchase_id),cs.id,
		p.provider,p.provider_environment,p.provider_merchant_account,cs.adapter_contract_version,
		p.provider_object_id,p.provider_receipt,cs.state,cs.expires_at
		FROM payments p
		JOIN checkout_sessions cs ON cs.payment_id=p.id
		WHERE p.id=$1 AND p.checkout_contract='hosted_v1'`, paymentID).Scan(
		&request.PaymentID, &request.AccountID, &request.Money.AmountMinor, &request.Money.Currency,
		&request.OperationReference, &request.Purpose, &request.ProductID, &request.SubjectID, &request.SessionID,
		&identity.Provider, &identity.Environment, &identity.MerchantAccount, &identity.ContractVersion, &existing, &receipt,
		&sessionState, &sessionExpiresAt)
	if err != nil {
		return checkout.ProviderObject{}, err
	}
	if !hostedProviderRecoveryEligible(request.Purpose, sessionState, sessionExpiresAt, time.Now().UTC()) {
		// An idempotent replay of an expired or terminal session returns the
		// original payable resource without creating another provider object.
		return checkout.ProviderObject{}, nil
	}
	if identity != a.hostedCheckout.provider.Identity() || request.Validate() != nil {
		return checkout.ProviderObject{}, fmt.Errorf("%w: persisted provider pin is invalid", errInvalidProviderOrder)
	}
	if existing != nil && *existing != "" {
		return checkout.ProviderObject{ObjectReference: *existing, IdempotencyReference: valueOrEmpty(receipt), Outcome: checkout.OutcomeCreated}, nil
	}
	created, err := a.hostedCheckout.provider.CreateOrRecover(ctx, request)
	if err != nil {
		mapped := mapProviderOrderError(err)
		_, _ = conn.Exec(ctx, `UPDATE payments SET failure_reason=$2,updated_at=now() WHERE id=$1`, paymentID, hostedProviderFailure(mapped))
		return checkout.ProviderObject{}, mapped
	}
	if created.ObjectReference == "" || created.IdempotencyReference == "" {
		return checkout.ProviderObject{}, fmt.Errorf("%w: provider object references are incomplete", errInvalidProviderOrder)
	}
	tag, err := conn.Exec(ctx, `UPDATE payments SET provider_object_id=$2,provider_order_id=$2,provider_receipt=$3,
		failure_reason=NULL,updated_at=now() WHERE id=$1 AND provider_object_id IS NULL`,
		paymentID, created.ObjectReference, created.IdempotencyReference)
	if err != nil {
		return checkout.ProviderObject{}, err
	}
	if tag.RowsAffected() != 1 {
		var attached string
		if err := conn.QueryRow(ctx, `SELECT provider_object_id FROM payments WHERE id=$1`, paymentID).Scan(&attached); err != nil {
			return checkout.ProviderObject{}, err
		}
		if attached != created.ObjectReference {
			return checkout.ProviderObject{}, errors.New("payment is already attached to a different provider object")
		}
	}
	return created, nil
}

func hostedProviderRecoveryEligible(purpose checkout.Purpose, state string, expiresAt, now time.Time) bool {
	return purpose.Valid() && (state == "open" || state == "launched" || state == "abandoned") && now.Before(expiresAt)
}

func hostedProviderFailure(err error) string {
	if errors.Is(err, errInvalidProviderOrder) || errors.Is(err, errProviderOrderRejected) {
		return "provider_invalid_response"
	}
	return "provider_unavailable"
}

func valueOrEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func (a *API) ensureTransitionPaymentObject(ctx context.Context, transitionID uuid.UUID) error {
	var paymentID uuid.UUID
	var contract string
	err := a.pool.QueryRow(ctx, `SELECT id,checkout_contract FROM payments WHERE transition_id=$1`, transitionID).Scan(&paymentID, &contract)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if contract == "hosted_v1" {
		_, err = a.ensureHostedProviderObject(ctx, paymentID)
		return err
	}
	return a.ensureTransitionRazorpayOrder(ctx, transitionID)
}

func (a *API) ensureCreditPackPurchasePaymentObject(ctx context.Context, purchaseID uuid.UUID) error {
	var paymentID uuid.UUID
	err := a.pool.QueryRow(ctx, `SELECT payment_id FROM checkout_sessions WHERE credit_pack_purchase_id=$1`, purchaseID).Scan(&paymentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = a.ensureHostedProviderObject(ctx, paymentID)
	return err
}

func (a *API) reissueHostedTransitionToken(ctx context.Context, transitionID uuid.UUID, claims *auth.Claims) (string, error) {
	if !a.hostedCheckoutUIEnabled() || claims == nil {
		return "", nil
	}
	var token string
	err := pgx.BeginFunc(ctx, a.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "checkout-token:"+transitionID.String()); err != nil {
			return err
		}
		var sessionID, accountID uuid.UUID
		var application, environment, state string
		var expiresAt time.Time
		err := tx.QueryRow(ctx, `SELECT id,account_id,application,environment,state,expires_at FROM checkout_sessions
			WHERE subscription_transition_id=$1 ORDER BY created_at DESC LIMIT 1 FOR UPDATE`, transitionID).
			Scan(&sessionID, &accountID, &application, &environment, &state, &expiresAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if application != claims.App || environment != claims.Environment ||
			(state != "open" && state != "launched" && state != "abandoned") || !time.Now().UTC().Before(expiresAt) {
			return nil
		}
		issued, err := a.hostedCheckout.tokens.Issue(checkout.TokenBinding{
			Application: application, Environment: environment, AccountID: accountID,
			SessionID: sessionID, ExpiresAt: expiresAt.UTC(), Version: checkout.CheckoutTokenVersion,
		})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE checkout_sessions SET token_hash=$2,version=version+1,updated_at=now() WHERE id=$1`,
			sessionID, issued.Record.Hash[:]); err != nil {
			return err
		}
		token = issued.Value
		return nil
	})
	return token, err
}

func (a *API) reissueHostedCreditPackToken(ctx context.Context, purchaseID uuid.UUID, claims *auth.Claims) (string, error) {
	if !a.hostedCheckoutUIEnabled() || claims == nil {
		return "", nil
	}
	var token string
	err := pgx.BeginFunc(ctx, a.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "checkout-token:"+purchaseID.String()); err != nil {
			return err
		}
		var sessionID, accountID uuid.UUID
		var application, environment, state string
		var expiresAt time.Time
		err := tx.QueryRow(ctx, `SELECT id,account_id,application,environment,state,expires_at FROM checkout_sessions
			WHERE credit_pack_purchase_id=$1 ORDER BY created_at DESC LIMIT 1 FOR UPDATE`, purchaseID).
			Scan(&sessionID, &accountID, &application, &environment, &state, &expiresAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if application != claims.App || environment != claims.Environment ||
			(state != "open" && state != "launched" && state != "abandoned") || !time.Now().UTC().Before(expiresAt) {
			return nil
		}
		issued, err := a.hostedCheckout.tokens.Issue(checkout.TokenBinding{
			Application: application, Environment: environment, AccountID: accountID,
			SessionID: sessionID, ExpiresAt: expiresAt.UTC(), Version: checkout.CheckoutTokenVersion,
		})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE checkout_sessions SET token_hash=$2,version=version+1,updated_at=now() WHERE id=$1`,
			sessionID, issued.Record.Hash[:]); err != nil {
			return err
		}
		token = issued.Value
		return nil
	})
	return token, err
}
