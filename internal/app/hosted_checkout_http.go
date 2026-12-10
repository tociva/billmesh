package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tociva/billmesh/internal/checkout"
)

type hostedCheckoutSessionRow struct {
	id, accountID, paymentID uuid.UUID
	transitionID, purchaseID *uuid.UUID
	application, environment string
	state, purpose           string
	failureCode              *string
	expiresAt                time.Time
	checkoutBaseURL          string
	successURL, cancelURL    string
	branding                 []byte
	providerObject           *string
	createdAt                time.Time
	completedAt              *time.Time
	tokenVersion             uint16
}

type hostedCheckoutSessionView struct {
	State       checkout.Status `json:"state"`
	ExpiresAt   time.Time       `json:"expires_at"`
	SuccessURL  string          `json:"success_url"`
	CancelURL   string          `json:"cancel_url"`
	FailureCode *string         `json:"failure_code"`
	Display     map[string]any  `json:"display"`
}

func (a *API) hostedCheckoutHTTP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		policy := checkout.AdapterBrowserPolicy{
			ScriptOrigins:  []string{"https://checkout.razorpay.com"},
			FrameOrigins:   []string{"https://api.razorpay.com", "https://checkout.razorpay.com"},
			ImageOrigins:   []string{"https://cdn.razorpay.com"},
			ConnectOrigins: []string{"https://api.razorpay.com"},
		}
		if err := checkout.ApplyHostedSecurityHeaders(w.Header(), policy); err != nil {
			http.Error(w, "secure checkout unavailable", http.StatusServiceUnavailable)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *API) hostedCheckoutPreflight(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions && strings.HasPrefix(r.URL.Path, "/v1/hosted-checkout/") {
			a.hostedCheckoutHTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			})).ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func checkoutBearer(r *http.Request) (string, bool) {
	values := r.Header.Values("Authorization")
	if len(values) != 1 || !strings.HasPrefix(values[0], "Checkout ") {
		return "", false
	}
	value := strings.TrimSpace(strings.TrimPrefix(values[0], "Checkout "))
	return value, value != "" && !strings.ContainsAny(value, " \t\r\n")
}

func (a *API) loadHostedCheckoutSession(r *http.Request, token string) (hostedCheckoutSessionRow, error) {
	if !a.hostedCheckoutConfigured() {
		return hostedCheckoutSessionRow{}, checkout.ErrCheckoutTokenInvalid
	}
	if err := checkout.ValidateTokenFormat(token, checkout.CheckoutTokenVersion); err != nil {
		return hostedCheckoutSessionRow{}, checkout.ErrCheckoutTokenInvalid
	}
	hash := sha256.Sum256([]byte(token))
	var row hostedCheckoutSessionRow
	err := a.pool.QueryRow(r.Context(), `SELECT cs.id,cs.account_id,cs.payment_id,cs.subscription_transition_id,cs.credit_pack_purchase_id,
		cs.application,cs.environment,cs.state,cs.purpose,cs.failure_code,
		cs.expires_at,cs.checkout_base_url,cs.success_url,cs.cancel_url,cs.branding_snapshot,p.provider_object_id,cs.created_at,cs.completed_at,cs.token_version
		FROM checkout_sessions cs JOIN payments p ON p.id=cs.payment_id WHERE cs.token_hash=$1`, hash[:]).Scan(
		&row.id, &row.accountID, &row.paymentID, &row.transitionID, &row.purchaseID, &row.application, &row.environment, &row.state, &row.purpose,
		&row.failureCode, &row.expiresAt, &row.checkoutBaseURL, &row.successURL, &row.cancelURL, &row.branding, &row.providerObject,
		&row.createdAt, &row.completedAt, &row.tokenVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return hostedCheckoutSessionRow{}, checkout.ErrCheckoutTokenInvalid
	}
	if err != nil {
		return hostedCheckoutSessionRow{}, err
	}
	binding := checkout.TokenBinding{
		Application: row.application, Environment: row.environment, AccountID: row.accountID,
		SessionID: row.id, ExpiresAt: row.expiresAt.UTC(), Version: row.tokenVersion,
	}
	record := checkout.TokenRecord{Hash: hash, Binding: binding, IssuedAt: row.createdAt}
	if err := a.hostedCheckout.tokens.Validate(token, record, binding, time.Now().UTC()); err != nil {
		return hostedCheckoutSessionRow{}, err
	}
	if !checkoutRequestMatchesBaseURL(r, row.checkoutBaseURL) {
		return hostedCheckoutSessionRow{}, checkout.ErrCheckoutTokenInvalid
	}
	return row, nil
}

func checkoutRequestMatchesBaseURL(r *http.Request, baseURL string) bool {
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" || !strings.EqualFold(strings.TrimSuffix(strings.TrimSpace(r.Host), "."), parsed.Host) {
		return false
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		normalized, err := normalizedCheckoutOrigin(origin)
		if err != nil || normalized != baseURL {
			return false
		}
	}
	return true
}

func (row hostedCheckoutSessionRow) view() (hostedCheckoutSessionView, error) {
	display := map[string]any{}
	if err := json.Unmarshal(row.branding, &display); err != nil {
		return hostedCheckoutSessionView{}, err
	}
	state := checkout.Status(row.state)
	switch row.state {
	case "open", "launched", "abandoned":
		state = checkout.StatusRequiresPayment
	}
	return hostedCheckoutSessionView{
		State: state, ExpiresAt: row.expiresAt.UTC(), SuccessURL: row.successURL,
		CancelURL: row.cancelURL, FailureCode: row.failureCode, Display: display,
	}, nil
}

func (a *API) hostedCheckoutSessionView(ctx context.Context, row hostedCheckoutSessionRow) (hostedCheckoutSessionView, error) {
	view, err := row.view()
	if err != nil {
		return hostedCheckoutSessionView{}, err
	}
	policy, err := a.hostedReturnURLPolicy(ctx, row.application, row.environment)
	if err != nil {
		fallback := row.checkoutBaseURL + "/return-unavailable"
		view.SuccessURL, view.CancelURL = fallback, fallback
		return view, nil
	}
	view.SuccessURL = policy.ResolveBeforeRedirect(row.successURL).URL
	view.CancelURL = policy.ResolveBeforeRedirect(row.cancelURL).URL
	return view, nil
}

func (a *API) getHostedCheckoutSession(w http.ResponseWriter, r *http.Request) {
	token, ok := checkoutBearer(r)
	if !ok {
		a.metrics.checkoutTokenRejected("missing")
		writeCodedError(w, http.StatusUnauthorized, "checkout_token_invalid", "checkout token is invalid")
		return
	}
	row, err := a.loadHostedCheckoutSession(r, token)
	if err != nil {
		status := http.StatusUnauthorized
		reason := "invalid"
		if errors.Is(err, checkout.ErrCheckoutTokenExpired) {
			status = http.StatusGone
			reason = "expired"
		}
		a.metrics.checkoutTokenRejected(reason)
		writeCodedError(w, status, "checkout_token_invalid", "checkout token is invalid or expired")
		return
	}
	view, err := a.hostedCheckoutSessionView(r.Context(), row)
	if err != nil {
		writeCodedError(w, http.StatusServiceUnavailable, "checkout_unavailable", "secure checkout is unavailable")
		return
	}
	if view.State.Final() {
		checkout.ApplyTerminalStorageClear(w.Header())
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *API) launchHostedCheckoutSession(w http.ResponseWriter, r *http.Request) {
	flowStarted := time.Now()
	requestID := w.Header().Get("X-Request-ID")
	providerName := "other"
	if a.hostedCheckout != nil && a.hostedCheckout.provider != nil {
		providerName = a.hostedCheckout.provider.Identity().Provider
	}
	result := "error"
	defer func() {
		a.logPaymentProcessingStep(requestID, providerName, "checkout_launch_total", result, flowStarted, flowStarted)
	}()

	stepStarted := time.Now()
	token, ok := checkoutBearer(r)
	if !ok {
		a.logPaymentProcessingStep(requestID, providerName, "read_checkout_token", "invalid", flowStarted, stepStarted)
		a.metrics.checkoutTokenRejected("missing")
		writeCodedError(w, http.StatusUnauthorized, "checkout_token_invalid", "checkout token is invalid")
		return
	}
	a.logPaymentProcessingStep(requestID, providerName, "read_checkout_token", "success", flowStarted, stepStarted)

	stepStarted = time.Now()
	row, err := a.loadHostedCheckoutSession(r, token)
	if err != nil {
		a.logPaymentProcessingStep(requestID, providerName, "load_checkout_session", "error", flowStarted, stepStarted)
		a.metrics.checkoutTokenRejected(checkoutTokenFailureReason(err))
		writeCodedError(w, http.StatusGone, "checkout_token_invalid", "checkout token is invalid or expired")
		return
	}
	a.logPaymentProcessingStep(requestID, providerName, "load_checkout_session", "success", flowStarted, stepStarted)

	stepStarted = time.Now()
	if row.state != "open" && row.state != "abandoned" && row.state != "launched" {
		a.logPaymentProcessingStep(requestID, providerName, "validate_launch_state", "not_launchable", flowStarted, stepStarted)
		writeCodedError(w, http.StatusConflict, "checkout_not_launchable", "checkout is not launchable")
		return
	}
	a.logPaymentProcessingStep(requestID, providerName, "validate_launch_state", "success", flowStarted, stepStarted)
	a.metrics.checkoutSession(row.purpose, "launch_attempt")

	stepStarted = time.Now()
	object, err := a.ensureHostedProviderObject(r.Context(), row.paymentID)
	a.logPaymentProcessingStep(requestID, providerName, "ensure_provider_object", paymentTimingResult(err), flowStarted, stepStarted)
	if err != nil {
		a.metrics.checkoutSession(row.purpose, "failed")
		writeCodedError(w, http.StatusServiceUnavailable, "checkout_unavailable", "payment provider is unavailable")
		return
	}

	stepStarted = time.Now()
	launch, err := a.hostedCheckout.provider.PrepareLaunch(r.Context(), checkout.LaunchRequest{SessionID: row.id, ObjectReference: object.ObjectReference})
	a.logPaymentProcessingStep(requestID, providerName, "prepare_provider_launch", paymentTimingResult(err), flowStarted, stepStarted)
	if err != nil {
		a.metrics.checkoutSession(row.purpose, "failed")
		writeCodedError(w, http.StatusServiceUnavailable, "checkout_unavailable", "payment provider is unavailable")
		return
	}

	stepStarted = time.Now()
	tag, err := a.pool.Exec(r.Context(), `UPDATE checkout_sessions SET state='launched',launched_at=COALESCE(launched_at,now()),
		version=version+1,updated_at=now() WHERE id=$1 AND state IN ('open','abandoned')`, row.id)
	a.logPaymentProcessingStep(requestID, providerName, "persist_launch_state", paymentTimingResult(err), flowStarted, stepStarted)
	if err != nil {
		writeDBError(w, err)
		return
	}
	if tag.RowsAffected() > 0 {
		a.metrics.checkoutSession(row.purpose, "launched")
		a.traceHostedCheckout(r.Context(), "launched", row, "", "", w.Header().Get("X-Request-ID"))
	}
	response := map[string]any{
		"adapter": a.hostedCheckout.provider.Identity().Provider,
		"mode":    "sdk", "sdk_url": "https://checkout.razorpay.com/v1/checkout.js", "config": launch.Payload,
	}
	writeJSON(w, http.StatusOK, response)
	result = "success"
}

func (a *API) cancelHostedCheckoutSession(w http.ResponseWriter, r *http.Request) {
	token, ok := checkoutBearer(r)
	if !ok {
		a.metrics.checkoutTokenRejected("missing")
		writeCodedError(w, http.StatusUnauthorized, "checkout_token_invalid", "checkout token is invalid")
		return
	}
	row, err := a.loadHostedCheckoutSession(r, token)
	if err != nil {
		a.metrics.checkoutTokenRejected(checkoutTokenFailureReason(err))
		writeCodedError(w, http.StatusGone, "checkout_token_invalid", "checkout token is invalid or expired")
		return
	}
	err = pgx.BeginFunc(r.Context(), a.pool, func(tx pgx.Tx) error {
		var paymentStatus string
		if err := tx.QueryRow(r.Context(), `SELECT status FROM payments WHERE id=$1 FOR UPDATE`, row.paymentID).Scan(&paymentStatus); err != nil {
			return err
		}
		var subjectStatus string
		if row.purpose == string(checkout.PurposeSubscriptionTransition) {
			if row.transitionID == nil {
				return errors.New("checkout transition is missing")
			}
			if err := tx.QueryRow(r.Context(), `SELECT status FROM subscription_transitions WHERE id=$1 FOR UPDATE`, *row.transitionID).Scan(&subjectStatus); err != nil {
				return err
			}
		} else {
			if row.purchaseID == nil {
				return errors.New("checkout purchase is missing")
			}
			if err := tx.QueryRow(r.Context(), `SELECT status FROM credit_pack_purchases WHERE id=$1 FOR UPDATE`, *row.purchaseID).Scan(&subjectStatus); err != nil {
				return err
			}
		}
		var state string
		if err := tx.QueryRow(r.Context(), `SELECT state FROM checkout_sessions WHERE id=$1 FOR UPDATE`, row.id).Scan(&state); err != nil {
			return err
		}
		if state == "cancelled" {
			return nil
		}
		if subjectStatus != "requires_payment" || (state != "open" && state != "launched" && state != "abandoned") ||
			(paymentStatus != "created" && paymentStatus != "failed") {
			return errors.New("checkout is not cancellable")
		}
		if _, err := tx.Exec(r.Context(), `UPDATE checkout_sessions SET state='cancelled',failure_code='checkout_cancelled',
			cancelled_at=now(),version=version+1,updated_at=now() WHERE id=$1`, row.id); err != nil {
			return err
		}
		if row.purpose == string(checkout.PurposeSubscriptionTransition) {
			_, err = tx.Exec(r.Context(), `UPDATE subscription_transitions SET status='cancelled',failure_code='checkout_cancelled',updated_at=now()
				WHERE id=$1 AND status='requires_payment'`, *row.transitionID)
		} else {
			_, err = tx.Exec(r.Context(), `UPDATE credit_pack_purchases SET status='cancelled',failure_code='checkout_cancelled',revision=revision+1,updated_at=now()
				WHERE id=$1 AND status='requires_payment'`, *row.purchaseID)
		}
		return err
	})
	if err != nil {
		writeCodedError(w, http.StatusConflict, "checkout_not_cancellable", "checkout is not cancellable")
		return
	}
	a.metrics.checkoutSession(row.purpose, "cancelled")
	a.traceHostedCheckout(r.Context(), "cancelled", row, "", "", w.Header().Get("X-Request-ID"))
	row.state, row.failureCode = "cancelled", pointerTo("checkout_cancelled")
	view, err := a.hostedCheckoutSessionView(r.Context(), row)
	if err != nil {
		writeDBError(w, err)
		return
	}
	checkout.ApplyTerminalStorageClear(w.Header())
	writeJSON(w, http.StatusOK, view)
}

func pointerTo(value string) *string { return &value }

func checkoutTokenFailureReason(err error) string {
	if errors.Is(err, checkout.ErrCheckoutTokenExpired) {
		return "expired"
	}
	return "invalid"
}
