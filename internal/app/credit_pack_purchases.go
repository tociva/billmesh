package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/tociva/billmesh/internal/auth"
	"github.com/tociva/billmesh/internal/checkout"
	"github.com/tociva/billmesh/internal/products"
)

type creditPackCheckoutSpec struct {
	ID           uuid.UUID
	ProductID    uuid.UUID
	ProductName  string
	Name         string
	Credits      int64
	AmountMinor  int64
	Currency     string
	ValidityDays *int
	Policy       products.BillingPolicy
}

func (a *API) createCreditPackPurchase(w http.ResponseWriter, r *http.Request) {
	if !a.hostedCheckoutConfigured() {
		writeCodedError(w, http.StatusServiceUnavailable, "checkout_not_configured", "hosted checkout is not configured")
		return
	}
	accountID, err := a.accountIDForClaims(r.Context())
	if err != nil {
		writeCodedError(w, http.StatusNotFound, "billing_account_not_found", "billing account not found")
		return
	}
	claims, _ := auth.FromContext(r.Context())
	if claims == nil {
		writeCodedError(w, http.StatusUnauthorized, "authentication_required", "authentication is required")
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" || len(key) > 200 {
		writeCodedError(w, http.StatusBadRequest, "idempotency_key_required", "a valid Idempotency-Key header is required")
		return
	}
	var in struct {
		CreditPackID uuid.UUID `json:"credit_pack_id"`
		SuccessURL   string    `json:"success_url"`
		CancelURL    string    `json:"cancel_url"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.CreditPackID == uuid.Nil {
		writeCodedError(w, http.StatusBadRequest, "credit_pack_id_required", "credit_pack_id is required")
		return
	}
	if in.SuccessURL == "" || in.CancelURL == "" {
		writeCodedError(w, http.StatusBadRequest, "checkout_redirect_required", "hosted checkout requires success_url and cancel_url")
		return
	}

	var pack creditPackCheckoutSpec
	err = a.pool.QueryRow(r.Context(), `SELECT cp.id,cp.product_id,p.name,cp.name,cp.credits,cp.price_minor,cp.currency,cp.validity_days,p.billing_policy
		FROM credit_packs cp JOIN products p ON p.id=cp.product_id
		WHERE cp.id=$1 AND cp.active AND p.active`, in.CreditPackID).Scan(
		&pack.ID, &pack.ProductID, &pack.ProductName, &pack.Name, &pack.Credits, &pack.AmountMinor,
		&pack.Currency, &pack.ValidityDays, &pack.Policy)
	if err != nil {
		writeCodedError(w, http.StatusBadRequest, "credit_pack_unavailable", "credit pack is not available")
		return
	}
	if !a.canAccessProduct(r, pack.ProductID) {
		writeError(w, http.StatusForbidden, "product not accessible")
		return
	}
	if pack.AmountMinor <= 0 {
		writeCodedError(w, http.StatusConflict, "credit_pack_not_payable", "credit pack does not require a paid checkout")
		return
	}
	if !pack.Policy.AllowsCheckoutRedirect(in.SuccessURL) || !pack.Policy.AllowsCheckoutRedirect(in.CancelURL) {
		writeCodedError(w, http.StatusBadRequest, "checkout_redirect_not_allowed", "checkout redirect URL is not allowed by the product billing policy")
		return
	}
	if err := a.validateHostedReturnURLs(r.Context(), claims.App, claims.Environment, in.SuccessURL, in.CancelURL); err != nil {
		if errors.Is(err, errHostedReturnURLNotAllowed) {
			writeCodedError(w, http.StatusBadRequest, "checkout_redirect_not_allowed", "checkout redirect URL is not registered for the product and environment")
		} else {
			writeDBError(w, err)
		}
		return
	}
	digest := sha256.Sum256([]byte(in.CreditPackID.String() + "\n" + in.SuccessURL + "\n" + in.CancelURL))
	requestHash := hex.EncodeToString(digest[:])

	var existingID uuid.UUID
	var existingHash string
	err = a.pool.QueryRow(r.Context(), `SELECT id,request_hash FROM credit_pack_purchases
		WHERE application=$1 AND environment=$2 AND account_id=$3 AND product_id=$4 AND idempotency_key=$5`,
		claims.App, claims.Environment, accountID, pack.ProductID, key).Scan(&existingID, &existingHash)
	if err == nil {
		if _, err := resolvePayableReplay(checkout.PurposeCreditPackPurchase, existingID, existingHash, requestHash); err != nil {
			writeCodedError(w, http.StatusConflict, "idempotency_conflict", "idempotency key was reused with a different request")
			return
		}
		if err := a.ensureCreditPackPurchasePaymentObject(r.Context(), existingID); err != nil {
			if isProviderObjectError(err) {
				writeProviderObjectError(w, err)
			} else {
				writeDBError(w, err)
			}
			return
		}
		token, err := a.reissueHostedCreditPackToken(r.Context(), existingID, claims)
		if err != nil {
			writeDBError(w, err)
			return
		}
		a.writeCreditPackPurchaseWithToken(w, r, existingID, http.StatusOK, token)
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		writeDBError(w, err)
		return
	}
	if !a.hostedCheckoutConfigured() || !a.paymentProviderConfigured() {
		writeCodedError(w, http.StatusServiceUnavailable, "checkout_not_configured", "hosted checkout is not configured")
		return
	}

	expiresAt := time.Now().UTC().Add(30 * time.Minute)
	session, err := a.issueHostedSession(r.Context(), claims, accountID, expiresAt, in.SuccessURL, in.CancelURL)
	if err != nil {
		writeCodedError(w, http.StatusServiceUnavailable, "checkout_unavailable", "hosted checkout is unavailable")
		return
	}
	purchaseID, paymentID := uuid.New(), uuid.New()
	err = retryCheckoutDatabaseOperation(r.Context(), func() error {
		return pgx.BeginFunc(r.Context(), a.pool, func(tx pgx.Tx) error {
			lockKey := "credit-pack-purchase:" + claims.App + ":" + claims.Environment + ":" + accountID.String() + ":" + pack.ProductID.String() + ":" + key
			if _, err := tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, lockKey); err != nil {
				return err
			}
			var replayID uuid.UUID
			var replayHash string
			err := tx.QueryRow(r.Context(), `SELECT id,request_hash FROM credit_pack_purchases
			WHERE application=$1 AND environment=$2 AND account_id=$3 AND product_id=$4 AND idempotency_key=$5`,
				claims.App, claims.Environment, accountID, pack.ProductID, key).Scan(&replayID, &replayHash)
			if err == nil {
				resolvedID, replayErr := resolvePayableReplay(checkout.PurposeCreditPackPurchase, replayID, replayHash, requestHash)
				if replayErr != nil {
					return replayErr
				}
				purchaseID = resolvedID
				return errTransitionReplay
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if _, err := tx.Exec(r.Context(), `INSERT INTO credit_pack_purchases(
			id,account_id,product_id,credit_pack_id,application,environment,credits,amount_minor,currency,
			status,idempotency_key,request_hash,checkout_expires_at)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,'requires_payment',$10,$11,$12)`, purchaseID, accountID,
				pack.ProductID, pack.ID, claims.App, claims.Environment, pack.Credits, pack.AmountMinor, pack.Currency,
				key, requestHash, expiresAt); err != nil {
				return err
			}
			return a.insertHostedCreditPackPayment(r.Context(), tx, claims, session, purchaseID, paymentID, accountID,
				pack, key, requestHash, w.Header().Get("X-Request-ID"))
		})
	})
	if errors.Is(err, errIdempotencyConflict) {
		writeCodedError(w, http.StatusConflict, "idempotency_conflict", err.Error())
		return
	}
	if errors.Is(err, errTransitionReplay) {
		if err := a.ensureCreditPackPurchasePaymentObject(r.Context(), purchaseID); err != nil {
			if isProviderObjectError(err) {
				writeProviderObjectError(w, err)
			} else {
				writeDBError(w, err)
			}
			return
		}
		token, tokenErr := a.reissueHostedCreditPackToken(r.Context(), purchaseID, claims)
		if tokenErr != nil {
			writeDBError(w, tokenErr)
			return
		}
		a.writeCreditPackPurchaseWithToken(w, r, purchaseID, http.StatusOK, token)
		return
	}
	if err != nil {
		a.logHostedCreditPackDatabaseFailure(w.Header().Get("X-Request-ID"), "persist_session", err)
		writeDBError(w, err)
		return
	}
	a.metrics.checkoutSession(string(checkout.PurposeCreditPackPurchase), "created")
	a.traceHostedCheckout(r.Context(), "created", hostedCheckoutSessionRow{
		id: session.id, accountID: accountID, paymentID: paymentID, purchaseID: &purchaseID,
		purpose: string(checkout.PurposeCreditPackPurchase),
	}, "", "", w.Header().Get("X-Request-ID"))
	if _, err := a.ensureHostedProviderObject(r.Context(), paymentID); err != nil {
		if isProviderObjectError(err) {
			writeProviderObjectError(w, err)
		} else {
			a.logHostedCreditPackDatabaseFailure(w.Header().Get("X-Request-ID"), "attach_provider_object", err)
			writeDBError(w, err)
		}
		return
	}
	a.writeCreditPackPurchaseWithToken(w, r, purchaseID, http.StatusCreated, session.token)
}

func (a *API) logHostedCreditPackDatabaseFailure(requestID, stage string, err error) {
	if a == nil || a.log == nil || err == nil {
		return
	}
	code, constraint := "non_postgres", ""
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		code, constraint = pgErr.Code, pgErr.ConstraintName
	}
	a.log.Error("hosted credit-pack database failure",
		"request_id", requestID,
		"stage", stage,
		"sqlstate", code,
		"constraint", constraint,
	)
}

func (a *API) getCreditPackPurchase(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeCodedError(w, http.StatusBadRequest, "invalid_credit_pack_purchase_id", "invalid credit-pack purchase id")
		return
	}
	a.writeCreditPackPurchaseWithToken(w, r, id, http.StatusOK, "")
}

func (a *API) writeCreditPackPurchaseWithToken(w http.ResponseWriter, r *http.Request, id uuid.UUID, statusCode int, token string) {
	accountID, err := a.accountIDForClaims(r.Context())
	if err != nil {
		writeCodedError(w, http.StatusNotFound, "billing_account_not_found", "billing account not found")
		return
	}
	var result creditPackPurchaseResponse
	var expiresAt time.Time
	var checkoutBaseURL, successURL, cancelURL string
	err = a.pool.QueryRow(r.Context(), `SELECT cp.id,cp.credit_pack_id,cp.credits,cp.status,cp.failure_code,cp.revision,
		cs.expires_at,cs.checkout_base_url,cs.success_url,cs.cancel_url
		FROM credit_pack_purchases cp JOIN checkout_sessions cs ON cs.credit_pack_purchase_id=cp.id
		WHERE cp.id=$1 AND cp.account_id=$2`, id, accountID).Scan(&result.ID, &result.CreditPackID, &result.Credits,
		&result.Status, &result.FailureCode, &result.Revision, &expiresAt, &checkoutBaseURL, &successURL, &cancelURL)
	if err != nil {
		a.logHostedCreditPackDatabaseFailure(w.Header().Get("X-Request-ID"), "read_purchase", err)
		writeDBError(w, err)
		return
	}
	if token != "" && result.Status == string(checkout.StatusRequiresPayment) && time.Now().UTC().Before(expiresAt) {
		hosted := checkout.NewHostedCheckout(checkoutBaseURL+"/session/"+token, expiresAt, successURL, cancelURL)
		result.Checkout = &hosted
	}
	if etag, err := checkout.ResourceETag("credit-pack-purchase", result.ID, result.Revision); err == nil {
		w.Header().Set("ETag", etag)
		if r.Method == http.MethodGet && checkout.IfNoneMatch(r.Header.Get("If-None-Match"), etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	writeJSON(w, statusCode, result)
}
