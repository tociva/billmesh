package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tociva/billmesh/internal/auth"
	"github.com/tociva/billmesh/internal/checkout"
)

type hostedCheckoutRuntime struct {
	tokens   *checkout.TokenManager
	provider checkout.ProviderAdapter
}

var errHostedReturnURLNotAllowed = errors.New("hosted checkout return URL is not allowed")

type issuedHostedSession struct {
	id        uuid.UUID
	token     string
	tokenHash [32]byte
	baseURL   string
	checkout  checkout.HostedCheckout
}

type catalogueCheckoutConfiguration struct {
	baseURL    string
	returnURLs []string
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

func (a *API) hostedCheckoutConfigured() bool {
	return a.hostedCheckout != nil && a.hostedCheckout.tokens != nil && a.hostedCheckout.provider != nil
}

func (a *API) issueHostedSession(ctx context.Context, claims *auth.Claims, accountID uuid.UUID, expiresAt time.Time, successURL, cancelURL string) (issuedHostedSession, error) {
	if !a.hostedCheckoutConfigured() || claims == nil {
		return issuedHostedSession{}, errors.New("hosted checkout is not configured")
	}
	configuration, err := a.loadCatalogueCheckoutConfiguration(ctx, claims.App, claims.Environment)
	if err != nil {
		return issuedHostedSession{}, err
	}
	policy, err := configuration.returnURLPolicy(claims.App, claims.Environment)
	if err != nil {
		return issuedHostedSession{}, err
	}
	if err := policy.ValidateCreation(successURL, cancelURL); err != nil {
		return issuedHostedSession{}, fmt.Errorf("%w: %v", errHostedReturnURLNotAllowed, err)
	}
	sessionID := uuid.New()
	issued, err := a.hostedCheckout.tokens.Issue(checkout.TokenBinding{
		Application: claims.App, Environment: claims.Environment, AccountID: accountID,
		SessionID: sessionID, ExpiresAt: expiresAt.UTC(), Version: checkout.CheckoutTokenVersion,
	})
	if err != nil {
		return issuedHostedSession{}, err
	}
	public := checkout.NewHostedCheckout(configuration.baseURL+"/session/"+issued.Value, expiresAt.UTC(), successURL, cancelURL)
	if err := public.Validate(); err != nil {
		return issuedHostedSession{}, err
	}
	return issuedHostedSession{id: sessionID, token: issued.Value, tokenHash: issued.Record.Hash, baseURL: configuration.baseURL, checkout: public}, nil
}

func (a *API) loadCatalogueCheckoutConfiguration(ctx context.Context, application, environment string) (catalogueCheckoutConfiguration, error) {
	var configuration catalogueCheckoutConfiguration
	var raw []byte
	err := a.pool.QueryRow(ctx, `SELECT configuration.base_url,configuration.return_urls
		FROM product_checkout_configurations configuration
		JOIN products product ON product.id=configuration.product_id
		WHERE product.slug=$1 AND product.active AND configuration.environment=$2`, application, environment).Scan(&configuration.baseURL, &raw)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return configuration, fmt.Errorf("%w: no checkout configuration registered for product %q environment %q", errHostedReturnURLNotAllowed, application, environment)
		}
		return configuration, err
	}
	if err := json.Unmarshal(raw, &configuration.returnURLs); err != nil {
		return configuration, fmt.Errorf("decode hosted checkout return URLs: %w", err)
	}
	return configuration, nil
}

func (configuration catalogueCheckoutConfiguration) returnURLPolicy(application, environment string) (*checkout.ReturnURLPolicy, error) {
	registrations := make([]checkout.ReturnURLRegistration, 0, len(configuration.returnURLs))
	for _, template := range configuration.returnURLs {
		registrations = append(registrations, checkout.ReturnURLRegistration{Template: template})
	}
	policy, err := checkout.NewReturnURLPolicy(application, environment, registrations, configuration.baseURL+"/return-unavailable")
	if err != nil {
		return nil, fmt.Errorf("compile hosted checkout return URLs: %w", err)
	}
	return policy, nil
}

func (a *API) hostedReturnURLPolicy(ctx context.Context, application, environment string) (*checkout.ReturnURLPolicy, error) {
	configuration, err := a.loadCatalogueCheckoutConfiguration(ctx, application, environment)
	if err != nil {
		return nil, err
	}
	return configuration.returnURLPolicy(application, environment)
}

func (a *API) validateHostedReturnURLs(ctx context.Context, application, environment, successURL, cancelURL string) error {
	policy, err := a.hostedReturnURLPolicy(ctx, application, environment)
	if err != nil {
		return err
	}
	if err := policy.ValidateCreation(successURL, cancelURL); err != nil {
		return fmt.Errorf("%w: %v", errHostedReturnURLNotAllowed, err)
	}
	return nil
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
		amount_minor,currency,state,token_hash,token_version,checkout_base_url,success_url,cancel_url,branding_snapshot,
		provider,provider_environment,provider_merchant_account,adapter_contract_version,operation,
		idempotency_key,request_hash,expires_at,processing_deadline_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,'open',$12,$13,$14,$15,$16,$17,
		$18,$19,$20,$21,'create',$22,$23,$24,$25)`,
		session.id, spec.purpose, spec.transitionID, spec.purchaseID, spec.accountID, spec.productID,
		claims.App, claims.Environment, spec.paymentID, spec.amountMinor, spec.currency,
		session.tokenHash[:], checkout.CheckoutTokenVersion, session.baseURL, session.checkout.SuccessURL, session.checkout.CancelURL,
		spec.branding, identity.Provider, identity.Environment, identity.MerchantAccount, identity.ContractVersion,
		spec.idempotencyKey, spec.requestHash, session.checkout.ExpiresAt, processingDeadline)
	return err
}

func (a *API) ensureHostedProviderObject(ctx context.Context, paymentID uuid.UUID) (checkout.ProviderObject, error) {
	if !a.hostedCheckoutConfigured() {
		return checkout.ProviderObject{}, errProviderObjectUnavailable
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
		p.provider_object_id,p.provider_idempotency_reference,cs.state,cs.expires_at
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
		return checkout.ProviderObject{}, fmt.Errorf("%w: persisted provider pin is invalid", errInvalidProviderObject)
	}
	if existing != nil && *existing != "" {
		return checkout.ProviderObject{ObjectReference: *existing, IdempotencyReference: valueOrEmpty(receipt), Outcome: checkout.OutcomeCreated}, nil
	}
	created, err := a.hostedCheckout.provider.CreateOrRecover(ctx, request)
	if err != nil {
		mapped := mapProviderObjectError(err)
		_, _ = conn.Exec(ctx, `UPDATE payments SET failure_reason=$2,updated_at=now() WHERE id=$1`, paymentID, hostedProviderFailure(mapped))
		return checkout.ProviderObject{}, mapped
	}
	if created.ObjectReference == "" || created.IdempotencyReference == "" {
		return checkout.ProviderObject{}, fmt.Errorf("%w: provider object references are incomplete", errInvalidProviderObject)
	}
	tag, err := conn.Exec(ctx, `UPDATE payments SET provider_object_id=$2,provider_idempotency_reference=$3,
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
	if errors.Is(err, errInvalidProviderObject) || errors.Is(err, errProviderObjectRejected) {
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
	err := a.pool.QueryRow(ctx, `SELECT id FROM payments WHERE transition_id=$1`, transitionID).Scan(&paymentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = a.ensureHostedProviderObject(ctx, paymentID)
	return err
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
	if !a.hostedCheckoutConfigured() || claims == nil {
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
	if !a.hostedCheckoutConfigured() || claims == nil {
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
