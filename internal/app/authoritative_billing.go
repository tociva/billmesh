package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/tociva/billmesh/internal/auth"
	"github.com/tociva/billmesh/internal/checkout"
	"github.com/tociva/billmesh/internal/products"
)

var (
	errIdempotencyConflict       = errors.New("idempotency key was reused with a different request")
	errTransitionConflict        = errors.New("another subscription transition is already pending")
	errTransitionRevisionChanged = errors.New("billing state changed while creating the transition")
	errTransitionReplay          = errors.New("subscription transition idempotent replay")
	errTransitionNotPayable      = errors.New("subscription transition no longer accepts payment")
	errTransitionPaymentMissing  = errors.New("paid subscription transition requires a verified captured payment")
	errOnboardingPlan            = errors.New("product policy requires an active default Free plan")
	errOnboardingEligibility     = errors.New("customer is not eligible for the product default Free plan")
)

func resolvePayableReplay(purpose checkout.Purpose, resourceID uuid.UUID, storedHash, requestHash string) (uuid.UUID, error) {
	if !purpose.Valid() || resourceID == uuid.Nil || storedHash == "" || requestHash == "" {
		return uuid.Nil, errors.New("payable idempotency replay is incomplete")
	}
	if storedHash != requestHash {
		return uuid.Nil, errIdempotencyConflict
	}
	return resourceID, nil
}

type transitionPlan struct {
	ID                       uuid.UUID
	ProductID                uuid.UUID
	Product                  string
	PlanFamilyID             string
	Version                  int64
	Name                     string
	Description              string
	BillingModel             string
	PriceMinor               int64
	Currency                 string
	BillingInterval          string
	IncludedCredits          int64
	Entitlements             map[string]any
	EntitlementSchemaVersion int64
	EntitlementSchema        products.EntitlementSchema
	CheckoutEnabled          bool
	BillingPolicy            products.BillingPolicy
	PolicyVersion            int64
}

type currentSubscriptionState struct {
	ID               uuid.UUID
	PlanID           uuid.UUID
	Status           string
	BillingModel     string
	PriceMinor       int64
	CurrentPeriodEnd *time.Time
}

func billingETag(revision int64) string {
	return fmt.Sprintf(`"billing-%d"`, revision)
}

func catalogueETag(revision int64) string {
	return fmt.Sprintf(`"catalogue-%d"`, revision)
}

func nullIfEmpty(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func (a *API) catalogue(w http.ResponseWriter, r *http.Request) {
	product := r.URL.Query().Get("product")
	if product == "" {
		claims, _ := auth.FromContext(r.Context())
		product = claims.App
	}
	if !canReadProductSlug(r, product) {
		writeError(w, http.StatusForbidden, "product not accessible")
		return
	}
	a.writeCatalogue(w, r, product)
}

func (a *API) publicCatalogue(w http.ResponseWriter, r *http.Request) {
	product := strings.TrimSpace(r.URL.Query().Get("product"))
	if product == "" {
		writeError(w, http.StatusBadRequest, "product is required")
		return
	}
	var access string
	if err := a.pool.QueryRow(r.Context(), `SELECT billing_policy->'catalogue'->>'access' FROM products WHERE slug=$1 AND active`, product).Scan(&access); err != nil {
		writeError(w, http.StatusNotFound, "public catalogue not found")
		return
	}
	if access != "public" {
		writeError(w, http.StatusNotFound, "public catalogue not found")
		return
	}
	a.writeCatalogue(w, r, product)
}

func (a *API) writeCatalogue(w http.ResponseWriter, r *http.Request, product string) {
	var productID uuid.UUID
	var productName, description string
	var revision int64
	var policy products.BillingPolicy
	var entitlementSchema products.EntitlementSchema
	var policyVersion, entitlementSchemaVersion int64
	err := a.pool.QueryRow(r.Context(), `SELECT p.id,p.name,p.description,COALESCE(cr.revision,1),p.billing_policy,p.billing_policy_version,p.entitlement_schema_version,p.entitlement_schema
		FROM products p LEFT JOIN catalogue_revisions cr ON cr.product_id=p.id
		WHERE p.slug=$1 AND p.active`, product).Scan(&productID, &productName, &description, &revision, &policy, &policyVersion, &entitlementSchemaVersion, &entitlementSchema)
	if err != nil {
		writeDBError(w, err)
		return
	}
	etag := catalogueETag(revision)
	w.Header().Set("ETag", etag)
	cacheScope := "private"
	if policy.Catalogue.Access == "public" {
		cacheScope = "public"
	}
	w.Header().Set("Cache-Control", fmt.Sprintf("%s, max-age=%d", cacheScope, policy.Projection.RefreshSeconds))
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	rows, err := a.pool.Query(r.Context(), `SELECT id,plan_family_id,name,description,price_minor,currency,included_credits,entitlements,billing_interval,
		billing_model,default_for_product,checkout_enabled,effective_from,effective_to,version
		FROM plans WHERE product_id=$1 AND active AND selectable AND effective_from<=now()
		AND (effective_to IS NULL OR effective_to>now()) ORDER BY default_for_product DESC,price_minor,name,id`, productID)
	if err != nil {
		writeDBError(w, err)
		return
	}
	plans := []map[string]any{}
	for rows.Next() {
		var id uuid.UUID
		var familyID, name, planDescription, currency, interval, model string
		var price, credits, version int64
		var entitlements map[string]any
		var isDefault, checkout bool
		var from time.Time
		var to *time.Time
		if err := rows.Scan(&id, &familyID, &name, &planDescription, &price, &currency, &credits, &entitlements, &interval, &model,
			&isDefault, &checkout, &from, &to, &version); err != nil {
			rows.Close()
			writeDBError(w, err)
			return
		}
		plans = append(plans, map[string]any{
			"id": id, "plan_family_id": familyID, "name": name, "description": planDescription, "price_minor": price, "currency": currency,
			"included_credits": credits, "entitlements": entitlements, "billing_interval": interval,
			"billing_model": model, "selectable": true, "default_for_product": isDefault,
			"checkout_enabled": checkout, "effective_from": from, "effective_to": to, "version": version,
		})
	}
	rows.Close()

	packs, err := a.creditPacksForProduct(r.Context(), productID)
	if err != nil {
		writeDBError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"product": map[string]any{"id": productID, "slug": product, "name": productName, "description": description,
			"billing_policy": policy, "billing_policy_version": policyVersion, "entitlement_schema_version": entitlementSchemaVersion, "entitlement_schema": entitlementSchema},
		"revision": revision, "plans": plans, "credit_packs": packs,
	})
}

func (a *API) listCreditPacks(w http.ResponseWriter, r *http.Request) {
	product := r.URL.Query().Get("product")
	if product == "" {
		claims, _ := auth.FromContext(r.Context())
		product = claims.App
	}
	if !canReadProductSlug(r, product) {
		writeError(w, http.StatusForbidden, "product not accessible")
		return
	}
	var productID uuid.UUID
	if err := a.pool.QueryRow(r.Context(), `SELECT id FROM products WHERE slug=$1 AND active`, product).Scan(&productID); err != nil {
		writeDBError(w, err)
		return
	}
	packs, err := a.creditPacksForProduct(r.Context(), productID)
	if err != nil {
		writeDBError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, packs)
}

func (a *API) creditPacksForProduct(ctx context.Context, productID uuid.UUID) ([]map[string]any, error) {
	rows, err := a.pool.Query(ctx, `SELECT id,name,credits,price_minor,currency,validity_days FROM credit_packs
		WHERE product_id=$1 AND active ORDER BY price_minor,credits,id`, productID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id uuid.UUID
		var name, currency string
		var credits, price int64
		var validity *int
		if err := rows.Scan(&id, &name, &credits, &price, &currency, &validity); err != nil {
			return nil, err
		}
		items = append(items, map[string]any{"id": id, "name": name, "credits": credits, "price_minor": price, "currency": currency, "validity_days": validity})
	}
	return items, rows.Err()
}

func (a *API) createSubscriptionTransition(w http.ResponseWriter, r *http.Request) {
	accountID, err := a.accountIDForClaims(r.Context())
	if err != nil {
		writeError(w, http.StatusNotFound, "billing account not found")
		return
	}
	claims, _ := auth.FromContext(r.Context())
	idempotencyKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if idempotencyKey == "" || len(idempotencyKey) > 200 {
		writeError(w, http.StatusBadRequest, "a valid Idempotency-Key header is required")
		return
	}
	var in struct {
		PlanID     uuid.UUID `json:"plan_id"`
		Effective  string    `json:"effective"`
		SuccessURL string    `json:"success_url"`
		CancelURL  string    `json:"cancel_url"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.PlanID == uuid.Nil {
		writeError(w, http.StatusBadRequest, "plan_id is required")
		return
	}
	if in.Effective != "" && in.Effective != "immediate" && in.Effective != "period_end" {
		writeError(w, http.StatusBadRequest, "effective must be immediate or period_end")
		return
	}

	plan, err := a.transitionPlan(r.Context(), in.PlanID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "plan is not available")
		return
	}
	if !a.canAccessProduct(r, plan.ProductID) {
		writeError(w, http.StatusForbidden, "product not accessible")
		return
	}
	if !plan.BillingPolicy.AllowsCheckoutRedirect(in.SuccessURL) || !plan.BillingPolicy.AllowsCheckoutRedirect(in.CancelURL) {
		writeCodedError(w, http.StatusBadRequest, "checkout_redirect_not_allowed", "checkout redirect URL is not allowed by the product billing policy")
		return
	}

	requestDigest := sha256.Sum256([]byte(in.PlanID.String() + "\n" + in.Effective + "\n" + in.SuccessURL + "\n" + in.CancelURL))
	requestHash := hex.EncodeToString(requestDigest[:])
	if existing, found, err := a.findTransitionByKey(r.Context(), accountID, plan.ProductID, idempotencyKey); err != nil {
		writeDBError(w, err)
		return
	} else if found {
		if _, err := resolvePayableReplay(checkout.PurposeSubscriptionTransition, existing.id, existing.requestHash, requestHash); err != nil {
			writeCodedError(w, http.StatusConflict, "idempotency_conflict", errIdempotencyConflict.Error())
			return
		}
		if err := a.ensureTransitionPaymentObject(r.Context(), existing.id); err != nil {
			if isProviderOrderError(err) {
				writeProviderOrderError(w, err)
			} else {
				writeDBError(w, err)
			}
			return
		}
		token, err := a.reissueHostedTransitionToken(r.Context(), existing.id, claims)
		if err != nil {
			writeDBError(w, err)
			return
		}
		a.writeTransitionWithToken(w, r, existing.id, http.StatusOK, token)
		return
	}

	revision, err := ensureBillingRevision(r.Context(), a.pool, accountID, plan.ProductID)
	if err != nil {
		writeDBError(w, err)
		return
	}
	if match := strings.TrimSpace(r.Header.Get("If-Match")); match != "" && match != billingETag(revision) {
		writeError(w, http.StatusPreconditionFailed, "billing state changed; refresh the billing snapshot")
		return
	}

	current, err := a.currentSubscriptionState(r.Context(), accountID, plan.ProductID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeDBError(w, err)
		return
	}
	hasCurrent := err == nil
	if hasCurrent && current.PlanID == plan.ID && (current.Status == "pending" || current.Status == "active" || current.Status == "past_due") {
		writeCodedError(w, http.StatusConflict, "subscription_already_active", "the requested plan is already active")
		return
	}
	operation := transitionOperation(current, hasCurrent, plan)
	effective := plan.BillingPolicy.TransitionTiming(operation)
	if hasCurrent && current.BillingModel == "free" && plan.BillingModel == "paid" {
		effective = "immediate"
	}
	if hasCurrent && current.BillingModel == "paid" && plan.BillingModel == "free" {
		effective = plan.BillingPolicy.Lifecycle.Downgrade
	}
	if in.Effective != "" && in.Effective != effective {
		writeCodedError(w, http.StatusConflict, "transition_timing_not_allowed", "requested timing is not allowed by the product billing policy")
		return
	}
	if effective == "period_end" && !hasCurrent {
		writeError(w, http.StatusBadRequest, "period_end requires an existing subscription")
		return
	}
	requiresPayment := plan.BillingModel == "paid" && (!hasCurrent || current.BillingModel == "free" || operation == "upgrade" || operation == "reactivate")
	// During the rollout window, callers that supply the registered return URLs
	// opt into hosted checkout. Legacy callers remain on their existing checkout
	// contract until Phase 13 removes that compatibility path.
	useHostedCheckout := requiresPayment &&
		a.hostedCheckoutEnabledFor(claims, accountID, checkout.PurposeSubscriptionTransition, plan.Currency) &&
		(in.SuccessURL != "" || in.CancelURL != "")
	if requiresPayment && !plan.CheckoutEnabled {
		writeError(w, http.StatusConflict, "checkout is not available for this plan")
		return
	}
	if requiresPayment && !a.paymentProviderConfigured() {
		writeCodedError(w, http.StatusServiceUnavailable, "checkout_not_configured", "payment checkout is not configured")
		return
	}
	if requiresPayment && !useHostedCheckout && plan.BillingPolicy.Checkout.Presentation == "provider_hosted" && (a.provider == nil || a.provider.CheckoutURL() == "") {
		writeCodedError(w, http.StatusServiceUnavailable, "checkout_not_configured", "provider-hosted checkout is not configured")
		return
	}
	if useHostedCheckout && (in.SuccessURL == "" || in.CancelURL == "") {
		writeCodedError(w, http.StatusBadRequest, "checkout_redirect_required", "hosted checkout requires success_url and cancel_url")
		return
	}
	if useHostedCheckout && (claims == nil || a.validateHostedReturnURLs(claims.App, claims.Environment, in.SuccessURL, in.CancelURL) != nil) {
		writeCodedError(w, http.StatusBadRequest, "checkout_redirect_not_allowed", "checkout redirect URL is not registered for the application and environment")
		return
	}

	transitionID := uuid.New()
	paymentID := uuid.New()
	status := "processing"
	var checkoutExpiresAt *time.Time
	if requiresPayment {
		status = "requires_payment"
		expires := time.Now().UTC().Add(30 * time.Minute)
		checkoutExpiresAt = &expires
	}
	var hostedSession issuedHostedSession
	if useHostedCheckout {
		hostedSession, err = a.issueHostedSession(claims, accountID, *checkoutExpiresAt, in.SuccessURL, in.CancelURL)
		if err != nil {
			writeCodedError(w, http.StatusServiceUnavailable, "checkout_unavailable", "hosted checkout is unavailable")
			return
		}
	}
	var effectiveAt *time.Time
	if effective == "period_end" && current.CurrentPeriodEnd != nil {
		effectiveAt = current.CurrentPeriodEnd
	}
	var subscriptionID *uuid.UUID
	if hasCurrent {
		subscriptionID = &current.ID
	}
	err = retryCheckoutDatabaseOperation(r.Context(), func() error {
		return pgx.BeginFunc(r.Context(), a.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, accountID.String()+":"+plan.ProductID.String()); err != nil {
				return err
			}
			var replayID uuid.UUID
			var replayHash string
			err := tx.QueryRow(r.Context(), `SELECT id,request_hash FROM subscription_transitions
			WHERE account_id=$1 AND product_id=$2 AND idempotency_key=$3`, accountID, plan.ProductID, idempotencyKey).Scan(&replayID, &replayHash)
			if err == nil {
				resolvedID, replayErr := resolvePayableReplay(checkout.PurposeSubscriptionTransition, replayID, replayHash, requestHash)
				if replayErr != nil {
					return replayErr
				}
				transitionID = resolvedID
				return errTransitionReplay
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			var lockedRevision int64
			if err := tx.QueryRow(r.Context(), `SELECT revision FROM billing_state_revisions WHERE account_id=$1 AND product_id=$2 FOR UPDATE`, accountID, plan.ProductID).Scan(&lockedRevision); err != nil {
				return err
			}
			if lockedRevision != revision {
				return errTransitionRevisionChanged
			}
			if plan.BillingModel == "free" {
				var customerID *uuid.UUID
				if err := tx.QueryRow(r.Context(), `SELECT customer_id FROM billing_accounts WHERE id=$1`, accountID).Scan(&customerID); err != nil {
					return err
				}
				if customerID != nil {
					if _, err := tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "free-customer:"+customerID.String()); err != nil {
						return err
					}
				}
				eligible, err := freePlanEligible(r.Context(), tx, accountID, plan.ProductID, plan.BillingPolicy.Customer.FreeAllowance)
				if err != nil {
					return err
				}
				if !eligible {
					return errFreePlanIneligible
				}
			}
			var pending bool
			if err := tx.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM subscription_transitions WHERE account_id=$1 AND product_id=$2 AND status IN ('requires_payment','processing'))`, accountID, plan.ProductID).Scan(&pending); err != nil {
				return err
			}
			if pending {
				return errTransitionConflict
			}
			_, err = tx.Exec(r.Context(), `INSERT INTO subscription_transitions(id,account_id,product_id,subscription_id,target_plan_id,target_plan_family_id,target_plan_version,
			target_plan_name,target_plan_description,billing_model,price_minor,currency,billing_interval,included_credits,entitlements,
			entitlement_schema_version,entitlement_schema,operation,effective,status,idempotency_key,request_hash,checkout_expires_at,effective_at,billing_policy,billing_policy_version,success_url,cancel_url)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28)`, transitionID, accountID,
				plan.ProductID, subscriptionID, plan.ID, plan.PlanFamilyID, plan.Version, plan.Name, plan.Description, plan.BillingModel, plan.PriceMinor, plan.Currency,
				plan.BillingInterval, plan.IncludedCredits, plan.Entitlements, plan.EntitlementSchemaVersion, plan.EntitlementSchema, operation, effective, status, idempotencyKey, requestHash,
				checkoutExpiresAt, effectiveAt, plan.BillingPolicy, plan.PolicyVersion, nullIfEmpty(in.SuccessURL), nullIfEmpty(in.CancelURL))
			if err != nil {
				return err
			}
			if requiresPayment {
				if useHostedCheckout {
					if err := a.insertHostedTransitionPayment(r.Context(), tx, claims, hostedSession, transitionID, paymentID,
						accountID, plan, idempotencyKey, requestHash, w.Header().Get("X-Request-ID")); err != nil {
						return err
					}
				} else {
					operationRef := "transition:" + transitionID.String()
					receipt := razorpayReceipt(a.providerEnvironment, operationRef)
					if _, err := tx.Exec(r.Context(), `INSERT INTO payments(id,account_id,provider,status,amount_minor,currency,operation_ref,purpose,transition_id,
					checkout_expires_at,provider_receipt,provider_environment,provider_merchant_account,request_id)
					VALUES($1,$2,'razorpay','created',$3,$4,$5,'subscription_transition',$6,$7,$8,$9,$10,$11)`, paymentID, accountID, plan.PriceMinor, plan.Currency,
						operationRef, transitionID, checkoutExpiresAt, receipt, a.providerEnvironment, a.provider.Identity().MerchantAccount, w.Header().Get("X-Request-ID")); err != nil {
						return err
					}
				}
			}
			if requiresPayment || effective == "period_end" {
				return nil
			}
			return applySubscriptionTransition(r.Context(), tx, transitionID, "")
		})
	})
	if errors.Is(err, errTransitionConflict) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if errors.Is(err, errTransitionReplay) {
		if err := a.ensureTransitionPaymentObject(r.Context(), transitionID); err != nil {
			if isProviderOrderError(err) {
				writeProviderOrderError(w, err)
			} else {
				writeDBError(w, err)
			}
			return
		}
		token, tokenErr := a.reissueHostedTransitionToken(r.Context(), transitionID, claims)
		if tokenErr != nil {
			writeDBError(w, tokenErr)
			return
		}
		a.writeTransitionWithToken(w, r, transitionID, http.StatusOK, token)
		return
	}
	if errors.Is(err, errIdempotencyConflict) {
		writeCodedError(w, http.StatusConflict, "idempotency_conflict", errIdempotencyConflict.Error())
		return
	}
	if errors.Is(err, errTransitionRevisionChanged) {
		writeCodedError(w, http.StatusPreconditionFailed, "stale_revision", "billing state changed; refresh the billing snapshot")
		return
	}
	if errors.Is(err, errFreePlanIneligible) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		writeDBError(w, err)
		return
	}
	if requiresPayment && useHostedCheckout {
		a.metrics.checkoutSession(string(checkout.PurposeSubscriptionTransition), "created")
		a.traceHostedCheckout(r.Context(), "created", hostedCheckoutSessionRow{
			id: hostedSession.id, accountID: accountID, paymentID: paymentID, transitionID: &transitionID,
			purpose: string(checkout.PurposeSubscriptionTransition),
		}, "", "", w.Header().Get("X-Request-ID"))
	}

	if requiresPayment {
		var providerErr error
		if useHostedCheckout {
			_, providerErr = a.ensureHostedProviderObject(r.Context(), paymentID)
		} else {
			_, providerErr = a.ensureStoredRazorpayOrder(r.Context(), paymentID)
		}
		if providerErr != nil {
			failureCode := "provider_unavailable"
			if errors.Is(providerErr, errInvalidProviderOrder) || errors.Is(providerErr, errProviderOrderRejected) {
				failureCode = "provider_invalid_response"
			}
			_, _ = a.pool.Exec(r.Context(), `UPDATE subscription_transitions SET failure_code=$2,updated_at=now() WHERE id=$1`, transitionID, failureCode)
			if isProviderOrderError(providerErr) {
				writeProviderOrderError(w, providerErr)
			} else {
				writeDBError(w, providerErr)
			}
			return
		}
		_, _ = a.pool.Exec(r.Context(), `UPDATE subscription_transitions SET failure_code=NULL,updated_at=now() WHERE id=$1`, transitionID)
	}
	a.writeTransitionWithToken(w, r, transitionID, http.StatusCreated, hostedSession.token)
}

func (a *API) transitionPlan(ctx context.Context, planID uuid.UUID) (transitionPlan, error) {
	var plan transitionPlan
	err := a.pool.QueryRow(ctx, `SELECT p.id,p.product_id,pr.slug,p.plan_family_id,p.version,p.name,p.description,p.billing_model,p.price_minor,p.currency,
		p.billing_interval,p.included_credits,p.entitlements,pr.entitlement_schema_version,pr.entitlement_schema,p.checkout_enabled,pr.billing_policy,pr.billing_policy_version
		FROM plans p JOIN products pr ON pr.id=p.product_id
		WHERE p.id=$1 AND p.active AND p.selectable AND pr.active AND p.effective_from<=now() AND (p.effective_to IS NULL OR p.effective_to>now())`, planID).
		Scan(&plan.ID, &plan.ProductID, &plan.Product, &plan.PlanFamilyID, &plan.Version, &plan.Name, &plan.Description, &plan.BillingModel, &plan.PriceMinor,
			&plan.Currency, &plan.BillingInterval, &plan.IncludedCredits, &plan.Entitlements, &plan.EntitlementSchemaVersion, &plan.EntitlementSchema, &plan.CheckoutEnabled, &plan.BillingPolicy, &plan.PolicyVersion)
	return plan, err
}

func (a *API) currentSubscriptionState(ctx context.Context, accountID, productID uuid.UUID) (currentSubscriptionState, error) {
	var current currentSubscriptionState
	err := a.pool.QueryRow(ctx, `SELECT id,plan_id,status,billing_model,price_minor,current_period_end FROM subscriptions
		WHERE account_id=$1 AND product_id=$2 ORDER BY created_at DESC LIMIT 1`, accountID, productID).
		Scan(&current.ID, &current.PlanID, &current.Status, &current.BillingModel, &current.PriceMinor, &current.CurrentPeriodEnd)
	return current, err
}

func transitionOperation(current currentSubscriptionState, hasCurrent bool, target transitionPlan) string {
	if !hasCurrent {
		return "activate"
	}
	if current.Status == "cancelled" || current.Status == "expired" {
		return "reactivate"
	}
	if target.PriceMinor > current.PriceMinor {
		return "upgrade"
	}
	if target.PriceMinor < current.PriceMinor {
		return "downgrade"
	}
	return "change"
}

type billingQueryRower interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

var errFreePlanIneligible = errors.New("free plan eligibility has already been used")

func ensureProductOnboarding(ctx context.Context, tx pgx.Tx, accountID, productID uuid.UUID, policy products.BillingPolicy, policyVersion int64) error {
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM subscriptions WHERE account_id=$1 AND product_id=$2 AND status IN ('pending','active','past_due'))`, accountID, productID).Scan(&exists); err != nil || exists {
		return err
	}
	if policy.Onboarding.InitialPlan != "automatic_default" {
		if !policy.Onboarding.AllowWithoutSubscription && policy.Onboarding.IneligibleAction == "reject" {
			return errors.New("product policy requires a subscription during account onboarding")
		}
		return nil
	}
	var plan transitionPlan
	err := tx.QueryRow(ctx, `SELECT p.id,p.plan_family_id,p.version,p.name,p.description,p.billing_model,p.price_minor,p.currency,p.billing_interval,
		p.included_credits,p.entitlements,pr.entitlement_schema_version,pr.entitlement_schema,p.checkout_enabled FROM plans p JOIN products pr ON pr.id=p.product_id
		WHERE p.product_id=$1 AND p.active AND p.selectable AND p.default_for_product
		AND p.effective_from<=now() AND (p.effective_to IS NULL OR p.effective_to>now())`, productID).
		Scan(&plan.ID, &plan.PlanFamilyID, &plan.Version, &plan.Name, &plan.Description, &plan.BillingModel, &plan.PriceMinor, &plan.Currency,
			&plan.BillingInterval, &plan.IncludedCredits, &plan.Entitlements, &plan.EntitlementSchemaVersion, &plan.EntitlementSchema, &plan.CheckoutEnabled)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && plan.BillingModel != "free" {
		if policy.Onboarding.AllowWithoutSubscription || policy.Onboarding.IneligibleAction != "reject" {
			return nil
		}
		return errOnboardingPlan
	}
	if err != nil {
		return err
	}
	var customerID *uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT customer_id FROM billing_accounts WHERE id=$1`, accountID).Scan(&customerID); err != nil {
		return err
	}
	if customerID != nil {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "free-customer:"+customerID.String()); err != nil {
			return err
		}
	}
	eligible, err := freePlanEligible(ctx, tx, accountID, productID, policy.Customer.FreeAllowance)
	if err != nil {
		return err
	}
	if !eligible {
		if policy.Onboarding.AllowWithoutSubscription || policy.Onboarding.IneligibleAction != "reject" {
			return nil
		}
		return errOnboardingEligibility
	}
	transitionID := uuid.New()
	digest := sha256.Sum256([]byte("onboarding:" + accountID.String() + ":" + plan.ID.String()))
	requestHash := hex.EncodeToString(digest[:])
	if _, err := tx.Exec(ctx, `INSERT INTO subscription_transitions(id,account_id,product_id,target_plan_id,target_plan_family_id,target_plan_version,target_plan_name,
		target_plan_description,billing_model,price_minor,currency,billing_interval,included_credits,entitlements,entitlement_schema_version,entitlement_schema,operation,effective,status,
		idempotency_key,request_hash,billing_policy,billing_policy_version)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,'activate','immediate','processing',$17,$18,$19,$20)`, transitionID,
		accountID, productID, plan.ID, plan.PlanFamilyID, plan.Version, plan.Name, plan.Description, plan.BillingModel, plan.PriceMinor, plan.Currency,
		plan.BillingInterval, plan.IncludedCredits, plan.Entitlements, plan.EntitlementSchemaVersion, plan.EntitlementSchema, "onboarding:"+accountID.String(), requestHash, policy, policyVersion); err != nil {
		return err
	}
	return applySubscriptionTransition(ctx, tx, transitionID, "")
}

func freePlanEligible(ctx context.Context, q billingQueryRower, accountID, productID uuid.UUID, allowance int) (bool, error) {
	if allowance <= 0 {
		return false, nil
	}
	var eligible bool
	err := q.QueryRow(ctx, `SELECT count(*) < $3
		FROM billing_accounts current
		JOIN billing_accounts other ON other.customer_id=current.customer_id AND other.id<>current.id
		JOIN subscriptions s ON s.account_id=other.id
		WHERE current.id=$1 AND current.customer_id IS NOT NULL AND s.billing_model='free'
		AND s.product_id=$2 AND s.status IN ('pending','active','past_due')`, accountID, productID, allowance).Scan(&eligible)
	return eligible, err
}

type foundTransition struct {
	id          uuid.UUID
	requestHash string
}

func (a *API) findTransitionByKey(ctx context.Context, accountID, productID uuid.UUID, key string) (foundTransition, bool, error) {
	var found foundTransition
	err := a.pool.QueryRow(ctx, `SELECT id,request_hash FROM subscription_transitions WHERE account_id=$1 AND product_id=$2 AND idempotency_key=$3`, accountID, productID, key).
		Scan(&found.id, &found.requestHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return found, false, nil
	}
	return found, err == nil, err
}

func (a *API) getSubscriptionTransition(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid transition id")
		return
	}
	a.writeTransition(w, r, id, http.StatusOK)
}

func (a *API) writeTransition(w http.ResponseWriter, r *http.Request, id uuid.UUID, statusCode int) {
	a.writeTransitionWithToken(w, r, id, statusCode, "")
}

func (a *API) writeTransitionWithToken(w http.ResponseWriter, r *http.Request, id uuid.UUID, statusCode int, checkoutToken string) {
	accountID, err := a.accountIDForClaims(r.Context())
	if err != nil {
		writeError(w, http.StatusNotFound, "billing account not found")
		return
	}
	var transitionID, productID, planID uuid.UUID
	var subscriptionID, paymentID *uuid.UUID
	var operation, effective, status, planFamilyID, planName, billingModel, currency, productSlug string
	var failureCode, providerOrderID, successURL, cancelURL, checkoutContract *string
	var price, revision, policyVersion int64
	var checkoutExpiryPtr, effectiveAtPtr *time.Time
	var policy products.BillingPolicy
	err = a.pool.QueryRow(r.Context(), `SELECT t.id,t.product_id,t.subscription_id,t.target_plan_id,t.target_plan_family_id,t.operation,t.effective,t.status,t.target_plan_name,
		t.billing_model,t.price_minor,t.currency,t.checkout_expires_at,t.effective_at,t.failure_code,p.id,p.provider_order_id,p.checkout_contract,
		COALESCE(br.revision,1),pr.slug,t.billing_policy_version,t.success_url,t.cancel_url,t.billing_policy
		FROM subscription_transitions t
		JOIN products pr ON pr.id=t.product_id
		LEFT JOIN payments p ON p.transition_id=t.id
		LEFT JOIN billing_state_revisions br ON br.account_id=t.account_id AND br.product_id=t.product_id
		WHERE t.id=$1 AND t.account_id=$2`, id, accountID).Scan(&transitionID, &productID, &subscriptionID, &planID, &planFamilyID, &operation, &effective,
		&status, &planName, &billingModel, &price, &currency, &checkoutExpiryPtr, &effectiveAtPtr, &failureCode, &paymentID, &providerOrderID, &checkoutContract, &revision, &productSlug,
		&policyVersion, &successURL, &cancelURL, &policy)
	if err != nil {
		writeDBError(w, err)
		return
	}
	result := subscriptionTransitionResponse{
		ID: transitionID, SubscriptionID: subscriptionID, PlanID: planID, PlanFamilyID: planFamilyID, PlanName: planName,
		Operation: operation, Effective: effective, Status: status, EffectiveAt: effectiveAtPtr,
		FailureCode: failureCode, PaymentID: paymentID, Revision: revision,
		BillingPolicyVersion: policyVersion,
		SnapshotURL:          "/v1/billing-snapshot?product=" + productSlug,
	}
	if paymentID != nil {
		if checkoutContract != nil && *checkoutContract == "hosted_v1" {
			if checkoutToken != "" && status == string(checkout.StatusRequiresPayment) && checkoutExpiryPtr != nil &&
				successURL != nil && cancelURL != nil && time.Now().UTC().Before(*checkoutExpiryPtr) {
				hosted := checkout.NewHostedCheckout(a.hostedCheckout.baseURL+"/session/"+checkoutToken, *checkoutExpiryPtr, *successURL, *cancelURL)
				result.Checkout = &hosted
			}
		} else {
			legacy := &checkoutResponse{Provider: "razorpay", Presentation: policy.Checkout.Presentation, ExpiresAt: checkoutExpiryPtr, SuccessURL: successURL, CancelURL: cancelURL}
			if policy.Checkout.Presentation == "provider_hosted" && providerOrderID != nil {
				value := a.provider.CheckoutURL() + "?order_id=" + url.QueryEscape(*providerOrderID)
				legacy.CheckoutURL = &value
			} else if providerOrderID != nil {
				legacy.ClientConfig = &checkoutClientConfig{PublicKey: a.provider.PublicKey(), OrderID: *providerOrderID, AmountMinor: price, Currency: currency}
			}
			result.Checkout = legacy
		}
	}
	w.Header().Set("ETag", billingETag(revision))
	if r.Method == http.MethodGet && checkout.IfNoneMatch(r.Header.Get("If-None-Match"), billingETag(revision)) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	writeJSON(w, statusCode, result)
}

func (a *API) cancelSubscriptionTransition(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid transition id")
		return
	}
	accountID, err := a.accountIDForClaims(r.Context())
	if err != nil {
		writeError(w, http.StatusNotFound, "billing account not found")
		return
	}
	if key := strings.TrimSpace(r.Header.Get("Idempotency-Key")); key == "" || len(key) > 200 {
		writeCodedError(w, http.StatusBadRequest, "idempotency_key_required", "a valid Idempotency-Key header is required")
		return
	}
	var affected int64
	err = pgx.BeginFunc(r.Context(), a.pool, func(tx pgx.Tx) error {
		var paymentStatus string
		err := tx.QueryRow(r.Context(), `SELECT status FROM payments WHERE transition_id=$1 FOR UPDATE`, id).Scan(&paymentStatus)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil && (paymentStatus == "authorized" || paymentStatus == "captured" || paymentStatus == "refunded") {
			return nil
		}
		var transitionStatus string
		err = tx.QueryRow(r.Context(), `SELECT status FROM subscription_transitions WHERE id=$1 AND account_id=$2 FOR UPDATE`, id, accountID).
			Scan(&transitionStatus)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if transitionStatus != "requires_payment" && transitionStatus != "processing" {
			return nil
		}
		var sessionState string
		err = tx.QueryRow(r.Context(), `SELECT state FROM checkout_sessions WHERE subscription_transition_id=$1 FOR UPDATE`, id).
			Scan(&sessionState)
		sessionExists := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		err = nil
		if sessionExists && (sessionState == "processing" || sessionState == "completed") {
			return nil
		}
		failureCode := any(nil)
		if sessionExists {
			failureCode = "checkout_cancelled"
		}
		tag, err := tx.Exec(r.Context(), `UPDATE subscription_transitions SET status='cancelled',
			failure_code=COALESCE($3,failure_code),updated_at=now() WHERE id=$1 AND account_id=$2`, id, accountID, failureCode)
		if err != nil {
			return err
		}
		affected = tag.RowsAffected()
		if sessionExists {
			_, err = tx.Exec(r.Context(), `UPDATE checkout_sessions SET state='cancelled',failure_code='checkout_cancelled',
				cancelled_at=COALESCE(cancelled_at,now()),version=version+1,updated_at=now()
				WHERE subscription_transition_id=$1 AND state IN ('open','launched','abandoned')`, id)
		}
		return err
	})
	if err != nil {
		writeDBError(w, err)
		return
	}
	if affected != 1 {
		var status string
		if err := a.pool.QueryRow(r.Context(), `SELECT status FROM subscription_transitions WHERE id=$1 AND account_id=$2`, id, accountID).Scan(&status); err != nil {
			writeDBError(w, err)
			return
		}
		if status != "cancelled" {
			writeCodedError(w, http.StatusConflict, "transition_not_cancellable", "transition cannot be cancelled")
			return
		}
	}
	a.writeTransition(w, r, id, http.StatusOK)
}

type billingRevisionQuerier interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

func ensureBillingRevision(ctx context.Context, q billingRevisionQuerier, accountID, productID uuid.UUID) (int64, error) {
	if _, err := q.Exec(ctx, `INSERT INTO billing_state_revisions(account_id,product_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, accountID, productID); err != nil {
		return 0, err
	}
	var revision int64
	err := q.QueryRow(ctx, `SELECT revision FROM billing_state_revisions WHERE account_id=$1 AND product_id=$2`, accountID, productID).Scan(&revision)
	return revision, err
}

func (a *API) billingSnapshot(w http.ResponseWriter, r *http.Request) {
	accountID, err := a.accountIDForClaims(r.Context())
	if err != nil {
		writeError(w, http.StatusNotFound, "billing account not found")
		return
	}
	product := r.URL.Query().Get("product")
	if product == "" {
		claims, _ := auth.FromContext(r.Context())
		product = claims.App
	}
	if !canReadProductSlug(r, product) {
		writeError(w, http.StatusForbidden, "product not accessible")
		return
	}
	var productID uuid.UUID
	var productPolicy products.BillingPolicy
	var productPolicyVersion int64
	if err := a.pool.QueryRow(r.Context(), `SELECT id,billing_policy,billing_policy_version FROM products WHERE slug=$1`, product).
		Scan(&productID, &productPolicy, &productPolicyVersion); err != nil {
		writeDBError(w, err)
		return
	}
	if _, err := ensureBillingRevision(r.Context(), a.pool, accountID, productID); err != nil {
		writeDBError(w, err)
		return
	}
	tx, err := a.pool.BeginTx(r.Context(), pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		writeDBError(w, err)
		return
	}
	defer tx.Rollback(r.Context())
	var revision int64
	var revisionUpdated time.Time
	if err := tx.QueryRow(r.Context(), `SELECT revision,updated_at FROM billing_state_revisions WHERE account_id=$1 AND product_id=$2`, accountID, productID).Scan(&revision, &revisionUpdated); err != nil {
		writeDBError(w, err)
		return
	}
	etag := billingETag(revision)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", fmt.Sprintf("private, max-age=%d, must-revalidate", productPolicy.Projection.FreshSeconds))
	if r.Header.Get("If-None-Match") == etag {
		_ = tx.Commit(r.Context())
		w.WriteHeader(http.StatusNotModified)
		return
	}
	var accountName string
	var customerID *uuid.UUID
	if err := tx.QueryRow(r.Context(), `SELECT name,customer_id FROM billing_accounts WHERE id=$1`, accountID).Scan(&accountName, &customerID); err != nil {
		writeDBError(w, err)
		return
	}

	var subscription *billingSnapshotSubscription
	entitlements := map[string]any{}
	var subID, planID uuid.UUID
	var status, planFamilyID, planName, planDescription, model, currency, interval string
	var start, end, graceEnd *time.Time
	var cancelAtPeriodEnd bool
	var price, credits, planVersion, subscriptionPolicyVersion, entitlementSchemaVersion int64
	var rawEntitlements map[string]any
	var snapshottedEntitlementSchema products.EntitlementSchema
	var subscriptionPolicy products.BillingPolicy
	err = tx.QueryRow(r.Context(), `SELECT id,plan_id,plan_family_id,status,current_period_start,current_period_end,grace_period_end,cancel_at_period_end,plan_name,plan_description,
		billing_model,price_minor,currency,billing_interval,included_credits,entitlements,entitlement_schema_version,entitlement_schema,plan_version,billing_policy,billing_policy_version
		FROM subscriptions WHERE account_id=$1 AND product_id=$2 ORDER BY created_at DESC LIMIT 1`, accountID, productID).
		Scan(&subID, &planID, &planFamilyID, &status, &start, &end, &graceEnd, &cancelAtPeriodEnd, &planName, &planDescription, &model, &price, &currency,
			&interval, &credits, &rawEntitlements, &entitlementSchemaVersion, &snapshottedEntitlementSchema, &planVersion, &subscriptionPolicy, &subscriptionPolicyVersion)
	if err == nil {
		subscription = &billingSnapshotSubscription{
			ID: subID, Status: status, CurrentPeriodStart: start, CurrentPeriodEnd: end, GracePeriodEnd: graceEnd,
			CancelAtPeriodEnd: cancelAtPeriodEnd,
			BillingPolicy:     subscriptionPolicy, BillingPolicyVersion: subscriptionPolicyVersion,
			EffectivePlan: billingSnapshotEffectivePlan{ID: planID, PlanFamilyID: planFamilyID, Version: planVersion, Name: planName, Description: planDescription,
				BillingModel: model, PriceMinor: price, Currency: currency, BillingInterval: interval,
				IncludedCredits: credits, EntitlementSchemaVersion: entitlementSchemaVersion, EntitlementSchema: snapshottedEntitlementSchema, Entitlements: rawEntitlements},
		}
		if status == "active" || (status == "past_due" && graceEnd != nil && graceEnd.After(time.Now().UTC())) {
			entitlements = rawEntitlements
		}
	} else if errors.Is(err, pgx.ErrNoRows) {
	} else {
		writeDBError(w, err)
		return
	}

	var creditBalance *billingSnapshotCreditBalance
	var walletID uuid.UUID
	var available, reserved, totalGranted int64
	err = tx.QueryRow(r.Context(), `SELECT w.id,w.available,w.reserved,COALESCE((SELECT sum(amount) FROM credit_grants g WHERE g.wallet_id=w.id),0)
		FROM wallets w WHERE w.account_id=$1 AND w.product_id=$2`, accountID, productID).Scan(&walletID, &available, &reserved, &totalGranted)
	if err == nil {
		creditBalance = &billingSnapshotCreditBalance{WalletID: walletID, Available: available, Reserved: reserved, TotalGranted: totalGranted}
	} else if errors.Is(err, pgx.ErrNoRows) {
	} else {
		writeDBError(w, err)
		return
	}

	var pending *billingSnapshotPendingTransition
	var transitionID, targetPlanID uuid.UUID
	var pendingPlanFamilyID, transitionStatus, operation, effective string
	var transitionPolicyVersion int64
	var transitionEffectiveAt, checkoutExpires *time.Time
	err = tx.QueryRow(r.Context(), `SELECT id,target_plan_id,target_plan_family_id,status,operation,effective,effective_at,checkout_expires_at,billing_policy_version
		FROM subscription_transitions WHERE account_id=$1 AND product_id=$2 AND status IN ('requires_payment','processing')
		ORDER BY created_at DESC LIMIT 1`, accountID, productID).Scan(&transitionID, &targetPlanID, &pendingPlanFamilyID, &transitionStatus, &operation, &effective,
		&transitionEffectiveAt, &checkoutExpires, &transitionPolicyVersion)
	if err == nil {
		pending = &billingSnapshotPendingTransition{ID: transitionID, TargetPlanID: targetPlanID, PlanFamilyID: pendingPlanFamilyID, Status: transitionStatus, Operation: operation,
			Effective: effective, EffectiveAt: transitionEffectiveAt, CheckoutExpiresAt: checkoutExpires,
			BillingPolicyVersion: transitionPolicyVersion}
	} else if errors.Is(err, pgx.ErrNoRows) {
	} else {
		writeDBError(w, err)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeDBError(w, err)
		return
	}
	now := time.Now().UTC()
	var degradedUntil *time.Time
	if productPolicy.Projection.DegradedSeconds > 0 {
		value := now.Add(time.Duration(productPolicy.Projection.DegradedSeconds) * time.Second)
		degradedUntil = &value
	}
	writeJSON(w, http.StatusOK, billingSnapshotResponse{
		Revision: revision, GeneratedAt: now, EffectiveAt: revisionUpdated, VerifiedAt: now,
		ExpiresAt: now.Add(time.Duration(productPolicy.SnapshotMaxAgeSeconds()) * time.Second), DegradedUntil: degradedUntil,
		ProductPolicy: billingSnapshotProductPolicy{Version: productPolicyVersion, Policy: productPolicy},
		Account:       billingSnapshotAccount{ID: accountID, CustomerID: customerID, Name: accountName},
		Subscription:  subscription, Entitlements: entitlements, CreditBalance: creditBalance,
		ResourceLimits: resourceLimitsFromEntitlements(snapshottedEntitlementSchema, entitlements), PendingTransition: pending,
	})
}

func resourceLimitsFromEntitlements(schema products.EntitlementSchema, values map[string]any) []billingSnapshotResourceLimit {
	limits := make([]billingSnapshotResourceLimit, 0)
	for _, field := range schema.Fields {
		value, ok := values[field.Key]
		if !ok || field.Enforcement != "limit" {
			continue
		}
		limits = append(limits, billingSnapshotResourceLimit{Key: field.Key, Resource: field.Resource, Unit: field.Unit, Enforcement: field.Enforcement, Value: value})
	}
	return limits
}

func (a *API) requestCurrentCancellation(w http.ResponseWriter, r *http.Request) {
	accountID, err := a.accountIDForClaims(r.Context())
	if err != nil {
		writeError(w, http.StatusNotFound, "billing account not found")
		return
	}
	claims, _ := auth.FromContext(r.Context())
	var in struct {
		Effective string `json:"effective"`
	}
	if !decode(w, r, &in) {
		return
	}
	idempotencyKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if idempotencyKey == "" || len(idempotencyKey) > 200 {
		writeError(w, http.StatusBadRequest, "a valid Idempotency-Key header is required")
		return
	}
	var subscriptionID, planID uuid.UUID
	var currentStatus string
	var periodEnd *time.Time
	var cancelAtPeriodEnd bool
	var policy products.BillingPolicy
	err = a.pool.QueryRow(r.Context(), `SELECT s.id,s.plan_id,s.status,s.current_period_end,s.cancel_at_period_end,p.billing_policy
		FROM subscriptions s JOIN products p ON p.id=s.product_id
		WHERE s.account_id=$1 AND p.slug=$2 ORDER BY s.created_at DESC LIMIT 1`, accountID, claims.App).
		Scan(&subscriptionID, &planID, &currentStatus, &periodEnd, &cancelAtPeriodEnd, &policy)
	if err != nil {
		writeDBError(w, err)
		return
	}
	if in.Effective == "" {
		in.Effective = policy.Lifecycle.CancellationDefault
	}
	if in.Effective != "immediate" && in.Effective != "period_end" && in.Effective != "withdraw" {
		writeError(w, http.StatusBadRequest, "effective must be immediate, period_end, or withdraw")
		return
	}
	if in.Effective == "immediate" && !policy.Lifecycle.AllowImmediateCancel {
		writeCodedError(w, http.StatusConflict, "immediate_cancellation_disabled", "immediate cancellation is disabled by the product billing policy")
		return
	}
	if in.Effective == "withdraw" && !policy.Lifecycle.AllowCancellationWithdraw {
		writeCodedError(w, http.StatusConflict, "cancellation_withdrawal_disabled", "cancellation withdrawal is disabled by the product billing policy")
		return
	}
	if in.Effective == "withdraw" && !cancelAtPeriodEnd {
		writeError(w, http.StatusConflict, "there is no scheduled cancellation to withdraw")
		return
	}
	operationRef := "subscription:cancel:" + accountID.String() + ":" + idempotencyKey
	duplicate := false
	err = pgx.BeginFunc(r.Context(), a.pool, func(tx pgx.Tx) error {
		var existingEffective string
		err := tx.QueryRow(r.Context(), `SELECT COALESCE(metadata->>'effective','') FROM subscription_history WHERE operation_ref=$1`, operationRef).Scan(&existingEffective)
		if err == nil {
			if existingEffective != in.Effective {
				return errIdempotencyConflict
			}
			duplicate = true
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if in.Effective == "period_end" {
			if _, err := tx.Exec(r.Context(), `UPDATE subscriptions SET cancel_at_period_end=true,updated_at=now(),version=version+1 WHERE id=$1`, subscriptionID); err != nil {
				return err
			}
		} else if in.Effective == "withdraw" {
			if _, err := tx.Exec(r.Context(), `UPDATE subscriptions SET cancel_at_period_end=false,updated_at=now(),version=version+1 WHERE id=$1`, subscriptionID); err != nil {
				return err
			}
		} else {
			if _, err := tx.Exec(r.Context(), `UPDATE subscriptions SET status='cancelled',cancelled_at=now(),cancel_at_period_end=false,updated_at=now(),version=version+1 WHERE id=$1`, subscriptionID); err != nil {
				return err
			}
		}
		historyStatus := currentStatus
		if in.Effective == "immediate" {
			historyStatus = "cancelled"
		}
		if _, err := tx.Exec(r.Context(), `INSERT INTO subscription_history(subscription_id,status,plan_id,operation_ref,metadata)
			VALUES($1,$2,$3,$4,$5)`, subscriptionID, historyStatus, planID, operationRef, map[string]any{"effective": in.Effective}); err != nil {
			return err
		}
		eventType := "subscription.cancellation_scheduled"
		if in.Effective == "immediate" {
			eventType = "subscription.cancelled"
		} else if in.Effective == "withdraw" {
			eventType = "subscription.cancellation_withdrawn"
		}
		return accountEvent(r.Context(), tx, accountID, "subscription", subscriptionID, eventType, map[string]any{
			"subscription_id": subscriptionID, "effective": in.Effective, "refund_policy": policy.Lifecycle.ImmediateCancelRefund,
		})
	})
	if errors.Is(err, errIdempotencyConflict) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		writeDBError(w, err)
		return
	}
	var revision int64
	var productID uuid.UUID
	if err := a.pool.QueryRow(r.Context(), `SELECT product_id FROM subscriptions WHERE id=$1`, subscriptionID).Scan(&productID); err == nil {
		revision, _ = ensureBillingRevision(r.Context(), a.pool, accountID, productID)
	}
	status := "active"
	var effectiveAt any = periodEnd
	if in.Effective == "immediate" {
		status = "cancelled"
		effectiveAt = time.Now().UTC()
	} else if in.Effective == "withdraw" {
		effectiveAt = nil
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": subscriptionID, "status": status, "cancel_at_period_end": in.Effective == "period_end",
		"effective_at": effectiveAt, "revision": revision, "duplicate": duplicate})
}

func applySubscriptionTransition(ctx context.Context, tx pgx.Tx, transitionID uuid.UUID, providerPaymentID string) error {
	var expectedModel string
	if err := tx.QueryRow(ctx, `SELECT billing_model FROM subscription_transitions WHERE id=$1`, transitionID).Scan(&expectedModel); err != nil {
		return err
	}
	var paymentStatus string
	var capturedPaymentID *string
	if expectedModel == "paid" {
		err := tx.QueryRow(ctx, `SELECT status,provider_payment_id FROM payments WHERE transition_id=$1 FOR UPDATE`, transitionID).
			Scan(&paymentStatus, &capturedPaymentID)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && (paymentStatus != "captured" || capturedPaymentID == nil || *capturedPaymentID == "") {
			return errTransitionPaymentMissing
		}
		if err != nil {
			return err
		}
		if providerPaymentID != "" && providerPaymentID != *capturedPaymentID {
			return errProviderEvidenceMismatch
		}
	}
	var accountID, productID, targetPlanID uuid.UUID
	var subscriptionID *uuid.UUID
	var targetVersion, price, credits, policyVersion, entitlementSchemaVersion int64
	var planFamilyID, name, description, model, currency, interval, operation, effective, status string
	var entitlements map[string]any
	var entitlementSchema products.EntitlementSchema
	var policy products.BillingPolicy
	var effectiveAt *time.Time
	err := tx.QueryRow(ctx, `SELECT account_id,product_id,subscription_id,target_plan_id,target_plan_family_id,target_plan_version,target_plan_name,target_plan_description,
		billing_model,price_minor,currency,billing_interval,included_credits,entitlements,entitlement_schema_version,entitlement_schema,operation,effective,status,effective_at,billing_policy,billing_policy_version
		FROM subscription_transitions WHERE id=$1 FOR UPDATE`, transitionID).Scan(&accountID, &productID, &subscriptionID, &targetPlanID,
		&planFamilyID, &targetVersion, &name, &description, &model, &price, &currency, &interval, &credits, &entitlements, &entitlementSchemaVersion, &entitlementSchema, &operation, &effective, &status, &effectiveAt,
		&policy, &policyVersion)
	if err != nil {
		return err
	}
	if status == "completed" {
		return nil
	}
	if status == "cancelled" || status == "failed" || status == "expired" {
		return errTransitionNotPayable
	}
	if model != expectedModel {
		return errors.New("subscription transition billing model changed during fulfilment")
	}
	if effective == "period_end" && (effectiveAt == nil || effectiveAt.After(time.Now().UTC())) {
		return errors.New("subscription transition is not yet effective")
	}
	now := time.Now().UTC()
	periodEnd := billingPeriod(now, interval)
	var resultingSubscription uuid.UUID
	activateNewPeriod := subscriptionID == nil || operation == "activate" || operation == "reactivate"
	if subscriptionID == nil {
		err = tx.QueryRow(ctx, `INSERT INTO subscriptions(account_id,plan_id,product_id,plan_family_id,status,current_period_start,current_period_end,price_minor,currency,
			billing_interval,included_credits,entitlements,entitlement_schema_version,entitlement_schema,plan_version,plan_name,plan_description,billing_model,billing_policy,billing_policy_version)
			VALUES($1,$2,$3,$4,'active',$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19) RETURNING id`, accountID, targetPlanID, productID, planFamilyID,
			now, periodEnd, price, currency, interval, credits, entitlements, entitlementSchemaVersion, entitlementSchema, targetVersion, name, description, model, policy, policyVersion).Scan(&resultingSubscription)
	} else {
		resultingSubscription = *subscriptionID
		if activateNewPeriod {
			_, err = tx.Exec(ctx, `UPDATE subscriptions SET plan_id=$2,plan_family_id=$3,status='active',current_period_start=$4,current_period_end=$5,cancel_at_period_end=false,
				cancelled_at=NULL,grace_period_end=NULL,price_minor=$6,currency=$7,billing_interval=$8,included_credits=$9,entitlements=$10,entitlement_schema_version=$11,entitlement_schema=$12,
				plan_version=$13,plan_name=$14,plan_description=$15,billing_model=$16,billing_policy=$17,billing_policy_version=$18,
				version=version+1,updated_at=now() WHERE id=$1`,
				resultingSubscription, targetPlanID, planFamilyID, now, periodEnd, price, currency, interval, credits, entitlements, entitlementSchemaVersion, entitlementSchema, targetVersion, name, description, model, policy, policyVersion)
		} else {
			_, err = tx.Exec(ctx, `UPDATE subscriptions SET plan_id=$2,plan_family_id=$3,price_minor=$4,currency=$5,billing_interval=$6,included_credits=$7,entitlements=$8,entitlement_schema_version=$9,entitlement_schema=$10,
				plan_version=$11,plan_name=$12,plan_description=$13,billing_model=$14,billing_policy=$15,billing_policy_version=$16,
				version=version+1,updated_at=now() WHERE id=$1`,
				resultingSubscription, targetPlanID, planFamilyID, price, currency, interval, credits, entitlements, entitlementSchemaVersion, entitlementSchema, targetVersion, name, description, model, policy, policyVersion)
		}
	}
	if err != nil {
		return err
	}
	if activateNewPeriod && credits > 0 {
		if err := allocateCredits(ctx, tx, accountID, productID, resultingSubscription, credits, periodEnd); err != nil {
			return err
		}
	}
	operationRef := "transition:" + transitionID.String()
	if providerPaymentID != "" {
		operationRef += ":payment:" + providerPaymentID
	}
	if _, err := tx.Exec(ctx, `INSERT INTO subscription_history(subscription_id,status,plan_id,operation_ref,metadata)
		VALUES($1,'active',$2,$3,$4) ON CONFLICT(operation_ref) DO NOTHING`, resultingSubscription, targetPlanID, operationRef,
		map[string]any{"transition_id": transitionID, "operation": operation}); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE subscription_transitions SET subscription_id=$2,status='completed',effective_at=COALESCE(effective_at,now()),updated_at=now()
		WHERE id=$1`, transitionID, resultingSubscription); err != nil {
		return err
	}
	return accountEvent(ctx, tx, accountID, "subscription", resultingSubscription, "subscription.transition_completed",
		map[string]any{"subscription_id": resultingSubscription, "transition_id": transitionID, "plan_id": targetPlanID, "operation": operation})
}
