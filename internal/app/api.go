package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	apidocs "github.com/tociva/billmesh/api"
	"github.com/tociva/billmesh/internal/auth"
	"github.com/tociva/billmesh/internal/checkout"
	"github.com/tociva/billmesh/internal/config"
	"github.com/tociva/billmesh/internal/httpresponse"
	"github.com/tociva/billmesh/internal/products"
	razorpayprovider "github.com/tociva/billmesh/internal/providers/razorpay"
	"github.com/tociva/billmesh/internal/wallets"
)

type API struct {
	pool                *pgxpool.Pool
	wallets             *wallets.Service
	auth                auth.TokenVerifier
	log                 *slog.Logger
	client              *http.Client
	provider            *razorpayprovider.Adapter
	providerEnvironment string
	sseMu               sync.Mutex
	sseActive           map[uuid.UUID]int
	authFailures        *failureWindow
	mutations           *keyedBuckets
	webhookRequests     *keyedBuckets
	webhookSlots        chan struct{}
	metrics             *paymentMetrics
	browser             browserAuth
	hostedCheckout      *hostedCheckoutRuntime
}

type browserAuth interface {
	AuthHandler() http.Handler
	Authenticate(*http.Request) (*auth.Claims, int, error)
	Middleware(http.Handler) http.Handler
	CORS(http.Handler) http.Handler
}

const maxSSEConnectionsPerAccount = 8

var (
	catalogueClients = []auth.ClientType{auth.ClientCatalogue, auth.ClientConsole, auth.ClientAdmin}
	billingClients   = []auth.ClientType{auth.ClientBilling, auth.ClientConsole, auth.ClientAdmin}
	runtimeClients   = []auth.ClientType{auth.ClientRuntime, auth.ClientAdmin}
)

func NewAPI(pool *pgxpool.Pool, verifier auth.TokenVerifier, log *slog.Logger) *API {
	if log == nil {
		log = slog.Default()
	}
	a := &API{pool: pool, wallets: wallets.NewService(pool, nil), auth: verifier, log: log, client: newProviderHTTPClient(), sseActive: make(map[uuid.UUID]int), metrics: newPaymentMetrics()}
	a.ConfigureRequestLimits(30, 10, 50)
	a.ConfigureWebhookLimits(50, 200, 64)
	return a
}

func (a *API) MetricsHandler() http.Handler { return a.metrics.handler() }

func (a *API) ConfigureRazorpay(provider config.RazorpayConfig) {
	a.provider = newRazorpayProvider(provider, a.client)
	a.provider.SetRequestObserver(func(operation string, response *http.Response, err error, duration time.Duration) {
		if a.metrics != nil {
			a.metrics.providerCall(operation, response, err, duration)
		}
	})
	a.providerEnvironment = provider.Environment
}

func (a *API) ConfigureHostedCheckout(hosted config.HostedCheckoutConfig) error {
	if !hosted.Enabled {
		a.hostedCheckout = nil
		return nil
	}
	if a.provider == nil || !a.provider.Readiness(context.Background()).Healthy {
		return errors.New("hosted checkout requires a healthy payment provider")
	}
	rollout := hosted.EffectiveRollout()
	if err := rollout.Validate(); err != nil {
		return err
	}
	providerIdentity := a.provider.Identity()
	if rollout.GenericOrchestration && rollout.Provider != providerIdentity.Provider {
		return fmt.Errorf("hosted checkout provider %q is not registered", rollout.Provider)
	}
	tokens, err := checkout.NewTokenManager(hosted.TokenKey)
	if err != nil {
		return err
	}
	fallbackURL := hosted.BaseURL + "/return-unavailable"
	returnURLs := make(map[string]*checkout.ReturnURLPolicy, len(hosted.ReturnURLs))
	for _, registered := range hosted.ReturnURLs {
		if registered.Application != strings.TrimSpace(registered.Application) || registered.Environment != strings.TrimSpace(registered.Environment) {
			return errors.New("hosted checkout return URL application and environment must be normalized")
		}
		key := returnURLPolicyKey(registered.Application, registered.Environment)
		if _, exists := returnURLs[key]; exists {
			return fmt.Errorf("duplicate hosted checkout return URL registration for application %q environment %q", registered.Application, registered.Environment)
		}
		templates := make([]checkout.ReturnURLRegistration, 0, len(registered.URLs))
		for _, template := range registered.URLs {
			templates = append(templates, checkout.ReturnURLRegistration{Template: template})
		}
		policy, err := checkout.NewReturnURLPolicy(registered.Application, registered.Environment, templates, fallbackURL)
		if err != nil {
			return fmt.Errorf("configure hosted checkout return URLs: %w", err)
		}
		returnURLs[key] = policy
	}
	if len(returnURLs) == 0 {
		return errors.New("hosted checkout requires registered return URLs")
	}
	a.hostedCheckout = &hostedCheckoutRuntime{
		baseURL: hosted.BaseURL, tokens: tokens, provider: a.provider,
		returnURLs: returnURLs, fallbackURL: fallbackURL,
		emitResponses: rollout.EmitResponses, serveUI: rollout.ServeUI,
		genericOrchestration: rollout.GenericOrchestration, selectedProvider: rollout.Provider,
		cohorts: rollout.Cohorts,
	}
	return nil
}

func newRazorpayProvider(provider config.RazorpayConfig, client *http.Client) *razorpayprovider.Adapter {
	return razorpayprovider.New(razorpayprovider.Config{
		Enabled: provider.Enabled, Environment: provider.Environment, BaseURL: provider.BaseURL,
		KeyID: provider.KeyID, KeySecret: provider.KeySecret, CheckoutURL: provider.CheckoutURL,
		WebhookSecret: provider.WebhookSecret, AccountID: provider.AccountID,
		PreviousWebhookSecret:          provider.PreviousWebhookSecret,
		PreviousWebhookSecretExpiresAt: provider.PreviousWebhookSecretExpiresAt,
	}, client)
}

func (a *API) ConfigureBrowserAuth(browser browserAuth) {
	a.browser = browser
}

func (a *API) paymentProviderConfigured() bool {
	return a.provider != nil && a.provider.Readiness(context.Background()).Healthy
}

func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	docs := apidocs.SwaggerHandler()
	mux.Handle("GET /openapi.yaml", a.documentationGate(http.HandlerFunc(apidocs.SpecificationHandler)))
	mux.Handle("GET /docs/{$}", a.documentationGate(docs))
	mux.Handle("GET /docs/access", http.HandlerFunc(apidocs.AccessHandler))
	// Swagger's versioned browser assets contain no API contract or credentials
	// and must remain public so the bearer-token launcher can render the UI.
	mux.Handle("GET /docs/", docs)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", a.ready)
	mux.HandleFunc("POST /v1/providers/razorpay/webhook", a.paymentWebhook)
	// Retain the legacy callback while provider dashboards migrate to the
	// adapter-isolated route above.
	mux.HandleFunc("POST /v1/payments/webhook", a.paymentWebhook)
	mux.Handle("GET /v1/hosted-checkout/session", a.hostedCheckoutHTTP(http.HandlerFunc(a.getHostedCheckoutSession)))
	mux.Handle("GET /v1/hosted-checkout/session/status", a.hostedCheckoutHTTP(http.HandlerFunc(a.getHostedCheckoutSession)))
	mux.Handle("POST /v1/hosted-checkout/session/launch", a.hostedCheckoutHTTP(http.HandlerFunc(a.launchHostedCheckoutSession)))
	mux.Handle("POST /v1/hosted-checkout/session/cancel", a.hostedCheckoutHTTP(http.HandlerFunc(a.cancelHostedCheckoutSession)))
	mux.HandleFunc("GET /v1/public/catalog", a.publicCatalogue)
	protected := http.NewServeMux()
	protected.HandleFunc("POST /v1/accounts", auth.RequireClient(billingClients, true, a.createAccount))
	protected.HandleFunc("GET /v1/accounts/current", auth.RequireClient(billingClients, true, a.getCurrentAccount))
	protected.HandleFunc("POST /v1/account-ownership-transfers", auth.RequireClient(billingClients, true, a.createOwnershipTransfer))
	protected.HandleFunc("GET /v1/account-ownership-transfers/{id}", auth.RequireClient(billingClients, true, a.getOwnershipTransfer))
	protected.HandleFunc("POST /v1/account-ownership-transfers/{id}/confirm", auth.RequireClient(billingClients, true, a.confirmOwnershipTransfer))
	protected.HandleFunc("POST /v1/account-ownership-transfers/{id}/cancel", auth.RequireClient(billingClients, true, a.cancelOwnershipTransfer))
	protected.HandleFunc("GET /v1/catalog", auth.RequireClient(catalogueClients, false, a.catalogue))
	protected.HandleFunc("GET /v1/admin/products", a.requireCatalogueAdmin("product.list", "product", a.listAdminProducts))
	protected.HandleFunc("GET /v1/admin/catalogue/export", a.requireCatalogueAdmin("catalogue.export", "catalogue", a.exportCatalogueTransfer))
	protected.HandleFunc("POST /v1/admin/catalogue/import/validate", a.requireCatalogueAdmin("catalogue.import.validate", "catalogue", a.validateCatalogueTransfer))
	protected.HandleFunc("POST /v1/admin/catalogue/import", a.requireCatalogueAdmin("catalogue.import", "catalogue", a.importCatalogueTransfer))
	protected.HandleFunc("GET /v1/admin/product-policy-metadata", a.requireCatalogueAdmin("product.read", "product", a.productPolicyMetadata))
	protected.HandleFunc("POST /v1/admin/products", a.requireCatalogueAdmin("product.create", "product", a.createProduct))
	protected.HandleFunc("GET /v1/admin/products/{id}", a.requireCatalogueAdmin("product.read", "product", a.getAdminProduct))
	protected.HandleFunc("PATCH /v1/admin/products/{id}", a.requireCatalogueAdmin("product.update", "product", a.updateAdminProduct))
	protected.HandleFunc("GET /v1/admin/products/{id}/delegated-access", a.requireCatalogueAdmin("delegation_profile.list", "delegation_profile", a.listProductDelegationConfigurations))
	protected.HandleFunc("PUT /v1/admin/products/{id}/delegated-access/{environment}", a.requireCatalogueAdmin("delegation_profile.update", "delegation_profile", a.putProductDelegationConfiguration))
	protected.HandleFunc("GET /v1/admin/products/{id}/plans", a.requireCatalogueAdmin("plan.list", "plan", a.listAdminPlans))
	protected.HandleFunc("POST /v1/admin/products/{id}/plans", a.requireCatalogueAdmin("plan.create", "plan", a.createPlan))
	protected.HandleFunc("GET /v1/admin/plans/{id}", a.requireCatalogueAdmin("plan.read", "plan", a.getAdminPlan))
	protected.HandleFunc("PATCH /v1/admin/plans/{id}", a.requireCatalogueAdmin("plan.update", "plan", a.updatePlan))
	protected.HandleFunc("POST /v1/admin/credit-packs", a.requireAdmin("credit_pack.create", "credit_pack", a.createCreditPack))
	protected.HandleFunc("GET /v1/credit-packs", auth.RequireClient(catalogueClients, false, a.listCreditPacks))
	protected.HandleFunc("POST /v1/credit-pack-purchases", auth.RequireClient(billingClients, true, a.createCreditPackPurchase))
	protected.HandleFunc("GET /v1/credit-pack-purchases/{id}", auth.RequireClient(billingClients, true, a.getCreditPackPurchase))
	protected.HandleFunc("POST /v1/subscriptions/current/cancellation", auth.RequireClient(billingClients, true, a.requestCurrentCancellation))
	protected.HandleFunc("POST /v1/subscription-transitions", auth.RequireClient(billingClients, true, a.createSubscriptionTransition))
	protected.HandleFunc("GET /v1/subscription-transitions/{id}", auth.RequireClient(billingClients, true, a.getSubscriptionTransition))
	protected.HandleFunc("POST /v1/subscription-transitions/{id}/cancel", auth.RequireClient(billingClients, true, a.cancelSubscriptionTransition))
	protected.HandleFunc("GET /v1/billing-snapshot", auth.RequireClient(billingClients, true, a.billingSnapshot))
	protected.HandleFunc("GET /v1/entitlements", auth.RequireClient(billingClients, true, a.getEntitlements))
	protected.HandleFunc("GET /v1/entitlements/check", auth.RequireClient(billingClients, true, a.checkEntitlement))
	protected.HandleFunc("POST /v1/wallets", auth.RequireClient(billingClients, true, a.createWallet))
	protected.HandleFunc("GET /v1/wallets/{id}", auth.RequireClient(billingClients, true, a.getWallet))
	protected.HandleFunc("GET /v1/wallets/{id}/ledger", auth.RequireClient(billingClients, true, a.walletLedger))
	protected.HandleFunc("POST /v1/wallets/{id}/grants", auth.RequireClient([]auth.ClientType{auth.ClientAdmin}, true, a.grant))
	protected.HandleFunc("POST /v1/wallets/{id}/reservations", auth.RequireClient(runtimeClients, true, a.reserve))
	protected.HandleFunc("POST /v1/reservations/{id}/settle", auth.RequireClient(runtimeClients, true, a.settle))
	protected.HandleFunc("POST /v1/reservations/{id}/release", auth.RequireClient(runtimeClients, true, a.releaseReservation))
	protected.HandleFunc("POST /v1/reservations/{id}/extend", auth.RequireClient(runtimeClients, true, a.extendReservation))
	protected.HandleFunc("POST /v1/executions/authorize", auth.RequireClient(runtimeClients, true, a.authorizeExecution))
	protected.HandleFunc("POST /v1/accounts/{id}/installations", auth.RequireClient(billingClients, true, a.createInstallation))
	protected.HandleFunc("POST /v1/installations/{id}/revoke", auth.RequireClient(billingClients, true, a.revokeInstallation))
	protected.HandleFunc("POST /v1/installations/{id}/settle-active", auth.RequireClient(runtimeClients, true, a.settleInstallationExecution))
	protected.HandleFunc("POST /v1/usage-events", auth.RequireClient(runtimeClients, true, a.recordUsage))
	protected.HandleFunc("GET /v1/usage-events", auth.RequireClient(billingClients, true, a.listUsage))
	protected.HandleFunc("POST /v1/payments/orders", auth.RequireClient(billingClients, true, a.createPaymentOrder))
	protected.HandleFunc("POST /v1/payments/{id}/confirm", auth.RequireClient(billingClients, true, a.confirmRazorpayCheckout))
	protected.HandleFunc("GET /v1/payments", auth.RequireClient(billingClients, true, a.listPayments))
	protected.HandleFunc("GET /v1/invoices", auth.RequireClient(billingClients, true, a.listInvoices))
	protected.HandleFunc("POST /v1/webhooks", auth.RequireClient(billingClients, true, a.registerWebhook))
	protected.HandleFunc("GET /v1/webhooks", auth.RequireClient(billingClients, true, a.listWebhooks))
	protected.HandleFunc("PATCH /v1/webhooks/{id}", auth.RequireClient(billingClients, true, a.updateWebhook))
	protected.HandleFunc("DELETE /v1/webhooks/{id}", auth.RequireClient(billingClients, true, a.deleteWebhook))
	protected.HandleFunc("POST /v1/webhooks/{id}/rotate-secret", auth.RequireClient(billingClients, true, a.rotateWebhookSecret))
	protected.HandleFunc("GET /v1/limits", auth.RequireClient(billingClients, true, a.getLimits))
	protected.HandleFunc("POST /v1/admin/adjustments", a.requireAdmin("credit.adjust", "wallet", a.adminAdjustment))
	protected.HandleFunc("GET /v1/admin/audit", a.requireAdmin("audit.read", "audit_log", a.listAudit))
	protected.HandleFunc("POST /v1/admin/webhooks/{id}/replay", a.requireAdmin("webhook.replay", "webhook_delivery", a.replayWebhook))
	protected.HandleFunc("GET /v1/admin/reconciliation/issues", a.requireAdmin("reconciliation.issue.list", "reconciliation_issue", a.listReconciliationIssues))
	protected.HandleFunc("POST /v1/admin/reconciliation/issues/{id}/actions", a.requireAdmin("reconciliation.issue.action", "reconciliation_issue", a.actOnReconciliationIssue))
	protected.HandleFunc("GET /v1/admin/payments/lookup", a.requireAdmin("payment.support.lookup", "payment", a.lookupPaymentSupport))
	protected.HandleFunc("GET /v1/events", auth.RequireClient(billingClients, true, a.events))
	protectedAPI := httpresponse.JSONFallbacks(protected)
	if a.auth != nil {
		mux.Handle("/v1/", auth.MiddlewareWithHooks(a.auth, a.requestLimitHooks())(protectedAPI))
	}
	if a.browser != nil {
		mux.Handle("/api/v1/auth/", a.browser.AuthHandler())
		hooks := a.requestLimitHooks()
		browserProtected := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims, _ := auth.FromContext(r.Context())
			if hooks.Authenticated != nil && !hooks.Authenticated(w, r, claims) {
				return
			}
			protectedAPI.ServeHTTP(w, r)
		})
		mux.Handle("/api/v1/", a.browser.Middleware(http.StripPrefix("/api", browserProtected)))
	}
	handler := http.Handler(requestID(requestLog(a.log, recoverer(httpresponse.JSONFallbacks(mux)))))
	handler = a.hostedCheckoutPreflight(handler)
	if a.browser != nil {
		handler = a.browser.CORS(handler)
	}
	return handler
}

func (a *API) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	if err := a.pool.Ping(ctx); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	writeJSON(w, http.StatusOK, a.readinessPayload())
}

func (a *API) readinessPayload() map[string]any {
	paymentCapability := "disabled"
	if a.paymentProviderConfigured() && a.provider.WebhookConfigured() {
		paymentCapability = "enabled"
	}
	payload := map[string]any{
		"status":       "ready",
		"capabilities": map[string]string{"hosted_checkout": paymentCapability},
	}
	adapters := make([]map[string]any, 0, 1)
	if a.provider != nil {
		identity := a.provider.Identity()
		readiness := a.provider.Readiness(context.Background())
		diagnostic := map[string]any{
			"provider": identity.Provider, "environment": identity.Environment,
			"contract_version": fmt.Sprintf("v%d", identity.ContractVersion), "enabled": a.provider.Capabilities().Enabled,
			"healthy": readiness.Healthy,
		}
		if readiness.Code != "" {
			diagnostic["failure_code"] = readiness.Code
		}
		adapters = append(adapters, diagnostic)
	}
	payload["payment_adapters"] = adapters
	return payload
}

func (a *API) createAccount(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name        string `json:"name"`
		ExternalRef string `json:"external_ref"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Name == "" {
		writeCodedError(w, http.StatusBadRequest, "account_name_required", "name is required")
		return
	}
	claims, _ := auth.FromContext(r.Context())
	application := claims.App
	organizationID := claims.OrgID
	tx, err := a.pool.Begin(r.Context())
	if err != nil {
		writeError(w, 500, "database error")
		return
	}
	defer tx.Rollback(r.Context())
	environment := claims.Environment
	if environment == "" {
		environment = "production"
	}
	policy := products.DefaultBillingPolicy()
	var productID uuid.UUID
	var policyVersion, catalogueRevision int64
	if err = tx.QueryRow(r.Context(), `SELECT p.id,p.billing_policy,p.billing_policy_version,COALESCE(cr.revision,1)
		FROM products p LEFT JOIN catalogue_revisions cr ON cr.product_id=p.id WHERE p.slug=$1 AND p.active`, application).
		Scan(&productID, &policy, &policyVersion, &catalogueRevision); err != nil {
		writeError(w, http.StatusBadRequest, "application does not identify an active billing product")
		return
	}
	if policy.Catalogue.RequiredBeforeAccount && r.Header.Get("If-Match") != catalogueETag(catalogueRevision) {
		writeError(w, http.StatusPreconditionRequired, "the current catalogue ETag is required by product policy")
		return
	}
	issuer := claims.Issuer
	authorizerClientID := claims.AuthorizerClientID
	if authorizerClientID == "" {
		// Browser BFF sessions are outside Delegated Access and are isolated by
		// their confidential client instead of an authorizer client.
		authorizerClientID = claims.ClientID
	}
	subject := claims.Subject
	switch policy.Customer.Scope {
	case "identity":
		if claims.ActorType != "user" {
			writeCodedError(w, http.StatusForbidden, "delegated_owner_identity_required", "a delegated user identity is required by product policy")
			return
		}
	case "organization":
		issuer = "urn:billmesh:organization:" + application + ":" + environment
		authorizerClientID = ""
		subject = organizationID
	case "external_customer":
		issuer = "urn:billmesh:external-customer:" + application + ":" + environment
		authorizerClientID = ""
		subject = strings.TrimSpace(claims.BillingCustomerID)
		if subject == "" {
			writeError(w, http.StatusForbidden, "billing_customer_id claim is required by product policy")
			return
		}
	}
	if issuer == "" {
		issuer = "unknown"
	}
	if subject == "" {
		writeError(w, http.StatusForbidden, "stable customer identity is required by product policy")
		return
	}
	// Serialize this identity key so a repeated create returns the same account.
	identityKey := application + ":" + organizationID + ":" + environment
	if _, err = tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, identityKey); err != nil {
		writeDBError(w, err)
		return
	}
	var customerID uuid.UUID
	if err = tx.QueryRow(r.Context(), `INSERT INTO billing_customers(issuer,authorizer_client_id,external_subject)
		VALUES($1,$2,$3) ON CONFLICT(issuer,authorizer_client_id,external_subject) DO UPDATE SET updated_at=now() RETURNING id`, issuer, authorizerClientID, subject).Scan(&customerID); err != nil {
		writeDBError(w, err)
		return
	}
	var id uuid.UUID
	var created time.Time
	var name string
	var ref *string
	err = tx.QueryRow(r.Context(), `SELECT b.id,b.name,b.external_ref,b.created_at FROM account_links l JOIN billing_accounts b ON b.id=l.account_id WHERE l.application=$1 AND l.organization_id=$2 AND l.environment=$3`, application, organizationID, environment).Scan(&id, &name, &ref, &created)
	if err == nil {
		if _, err = tx.Exec(r.Context(), `UPDATE billing_accounts SET customer_id=COALESCE(customer_id,$2),updated_at=now() WHERE id=$1`, id, customerID); err != nil {
			writeDBError(w, err)
			return
		}
		if err = ensureProductOnboarding(r.Context(), tx, id, productID, policy, policyVersion); err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		if err = tx.Commit(r.Context()); err != nil {
			writeDBError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"id": id, "name": name, "external_ref": ref, "created_at": created})
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		writeDBError(w, err)
		return
	}
	if err = tx.QueryRow(r.Context(), `INSERT INTO billing_accounts(name,external_ref,customer_id) VALUES($1,NULLIF($2,''),$3) RETURNING id,created_at`, in.Name, in.ExternalRef, customerID).Scan(&id, &created); err != nil {
		writeDBError(w, err)
		return
	}
	if _, err = tx.Exec(r.Context(), `INSERT INTO account_links(account_id,application,organization_id,environment) VALUES($1,$2,$3,$4)`, id, application, organizationID, environment); err != nil {
		writeDBError(w, err)
		return
	}
	if err = ensureProductOnboarding(r.Context(), tx, id, productID, policy, policyVersion); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err = tx.Commit(r.Context()); err != nil {
		writeError(w, 500, "database error")
		return
	}
	writeJSON(w, 201, map[string]any{"id": id, "name": in.Name, "external_ref": in.ExternalRef, "created_at": created})
}

func (a *API) createWallet(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AccountID uuid.UUID `json:"account_id"`
		ProductID uuid.UUID `json:"product_id"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !a.canAccessAccount(r, in.AccountID) {
		writeError(w, 403, "account not accessible")
		return
	}
	if !a.canAccessProduct(r, in.ProductID) {
		writeError(w, 403, "product not accessible")
		return
	}
	v, err := a.wallets.CreateWallet(r.Context(), in.AccountID, in.ProductID)
	if err != nil {
		writeDBError(w, err)
		return
	}
	writeJSON(w, 201, v)
}

func (a *API) getWallet(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, 400, "invalid wallet id")
		return
	}
	v, err := a.wallets.Get(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "wallet not found")
		return
	}
	if err != nil {
		writeDBError(w, err)
		return
	}
	if !a.canAccessWallet(r, id) {
		writeError(w, 403, "wallet not accessible")
		return
	}
	writeJSON(w, 200, v)
}

func (a *API) grant(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, 400, "invalid wallet id")
		return
	}
	if !a.canAccessWallet(r, id) {
		writeError(w, 403, "wallet not accessible")
		return
	}
	var in struct {
		Source       string     `json:"source"`
		OperationRef string     `json:"operation_ref"`
		Amount       int64      `json:"amount"`
		ExpiresAt    *time.Time `json:"expires_at"`
	}
	if !decode(w, r, &in) {
		return
	}
	if err = a.wallets.Grant(r.Context(), id, in.Source, in.OperationRef, in.Amount, in.ExpiresAt); err != nil {
		writeDBError(w, err)
		return
	}
	v, _ := a.wallets.Get(r.Context(), id)
	writeJSON(w, 200, v)
}

func (a *API) reserve(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, 400, "invalid wallet id")
		return
	}
	if !a.canAccessWallet(r, id) {
		writeError(w, 403, "wallet not accessible")
		return
	}
	var in struct {
		ExecutionID  string `json:"execution_id"`
		OperationSeq int    `json:"operation_seq"`
		Amount       int64  `json:"amount"`
		TTLSeconds   int    `json:"ttl_seconds"`
	}
	if !decode(w, r, &in) {
		return
	}
	ttl := 15 * time.Minute
	if in.TTLSeconds > 0 {
		ttl = time.Duration(in.TTLSeconds) * time.Second
	}
	v, err := a.wallets.Reserve(r.Context(), id, in.ExecutionID, in.OperationSeq, in.Amount, ttl)
	if errors.Is(err, wallets.ErrInsufficientCredits) {
		writeError(w, 409, err.Error())
		return
	}
	if err != nil {
		writeDBError(w, err)
		return
	}
	writeJSON(w, 201, v)
}

func (a *API) settle(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, 400, "invalid reservation id")
		return
	}
	var in struct {
		Actual int64 `json:"actual"`
	}
	if !decode(w, r, &in) {
		return
	}
	var walletID uuid.UUID
	if err = a.pool.QueryRow(r.Context(), `SELECT wallet_id FROM reservations WHERE id=$1`, id).Scan(&walletID); err != nil {
		writeDBError(w, err)
		return
	}
	if !a.canAccessWallet(r, walletID) {
		writeError(w, 403, "reservation not accessible")
		return
	}
	v, err := a.wallets.Settle(r.Context(), id, in.Actual)
	if errors.Is(err, wallets.ErrInvalidSettlement) || errors.Is(err, wallets.ErrFinalized) {
		writeError(w, 409, err.Error())
		return
	}
	if err != nil {
		writeDBError(w, err)
		return
	}
	writeJSON(w, 200, v)
}

func (a *API) canAccessAccount(r *http.Request, accountID uuid.UUID) bool {
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		return false
	}
	environment := claims.Environment
	if environment == "" {
		environment = "production"
	}
	var found bool
	err := a.pool.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM account_links WHERE account_id=$1 AND application=$2 AND organization_id=$3 AND environment=$4)`, accountID, claims.App, claims.OrgID, environment).Scan(&found)
	return err == nil && found
}
func (a *API) canAccessWallet(r *http.Request, walletID uuid.UUID) bool {
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		return false
	}
	environment := claims.Environment
	if environment == "" {
		environment = "production"
	}
	var found bool
	err := a.pool.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM wallets w JOIN products p ON p.id=w.product_id JOIN account_links l ON l.account_id=w.account_id WHERE w.id=$1 AND l.application=$2 AND l.organization_id=$3 AND l.environment=$4 AND p.slug=$2)`, walletID, claims.App, claims.OrgID, environment).Scan(&found)
	return err == nil && found
}

func (a *API) canAccessProduct(r *http.Request, productID uuid.UUID) bool {
	_, ok := auth.FromContext(r.Context())
	if !ok {
		return false
	}
	var slug string
	if err := a.pool.QueryRow(r.Context(), `SELECT slug FROM products WHERE id=$1`, productID).Scan(&slug); err != nil {
		return false
	}
	return canReadProductSlug(r, slug)
}

func canReadProductSlug(r *http.Request, slug string) bool {
	claims, ok := auth.FromContext(r.Context())
	return ok && (slug == claims.App || claims.CanLinkProducts())
}

func (a *API) events(w http.ResponseWriter, r *http.Request) {
	claims, _ := auth.FromContext(r.Context())
	accountID, err := a.accountIDForClaims(r.Context())
	if err != nil {
		writeError(w, http.StatusForbidden, "billing account not accessible")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, 500, "streaming unsupported")
		return
	}
	after := int64(0)
	if h := r.Header.Get("Last-Event-ID"); h != "" {
		var parseErr error
		after, parseErr = strconv.ParseInt(h, 10, 64)
		if parseErr != nil || after <= 0 {
			writeError(w, http.StatusBadRequest, "invalid event cursor")
			return
		}
		var exists, owned bool
		if err := a.pool.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM outbox_events WHERE sequence=$1), EXISTS(SELECT 1 FROM outbox_events e WHERE e.sequence=$1 AND ((e.aggregate_type='wallet' AND EXISTS(SELECT 1 FROM wallets w JOIN products p ON p.id=w.product_id WHERE w.id=e.aggregate_id AND w.account_id=$2 AND (p.slug=$3 OR $4))) OR (e.aggregate_type='account' AND e.aggregate_id=$2) OR (e.aggregate_type='subscription' AND EXISTS(SELECT 1 FROM subscriptions s JOIN products p ON p.id=s.product_id WHERE s.id=e.aggregate_id AND s.account_id=$2 AND (p.slug=$3 OR $4)))))`, after, accountID, claims.App, claims.CanLinkProducts()).Scan(&exists, &owned); err != nil {
			writeDBError(w, err)
			return
		}
		if exists && !owned {
			writeError(w, http.StatusForbidden, "event cursor not accessible")
			return
		}
		if !exists {
			writeError(w, http.StatusGone, "event history is no longer available; resynchronization required")
			return
		}
	}
	if !a.acquireSSE(accountID) {
		writeError(w, http.StatusTooManyRequests, "too many event streams for billing account")
		return
	}
	defer a.releaseSSE(accountID)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if claims.ExpiresAt != nil && !time.Now().Before(claims.ExpiresAt.Time) {
			return
		}
		rows, err := a.pool.Query(r.Context(), `SELECT e.sequence,e.event_type,e.payload FROM outbox_events e WHERE e.sequence>$1 AND ((e.aggregate_type='wallet' AND EXISTS(SELECT 1 FROM wallets w JOIN products p ON p.id=w.product_id WHERE w.id=e.aggregate_id AND w.account_id=$2 AND (p.slug=$3 OR $4))) OR (e.aggregate_type='account' AND e.aggregate_id=$2) OR (e.aggregate_type='subscription' AND EXISTS(SELECT 1 FROM subscriptions s JOIN products p ON p.id=s.product_id WHERE s.id=e.aggregate_id AND s.account_id=$2 AND (p.slug=$3 OR $4)))) ORDER BY e.sequence LIMIT 100`, after, accountID, claims.App, claims.CanLinkProducts())
		if err != nil {
			return
		}
		for rows.Next() {
			var seq int64
			var event string
			var payload []byte
			if rows.Scan(&seq, &event, &payload) != nil {
				continue
			}
			fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", seq, event, payload)
			after = seq
		}
		rows.Close()
		flusher.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
		}
	}
}

func (a *API) acquireSSE(accountID uuid.UUID) bool {
	a.sseMu.Lock()
	defer a.sseMu.Unlock()
	if a.sseActive[accountID] >= maxSSEConnectionsPerAccount {
		return false
	}
	a.sseActive[accountID]++
	return true
}

func (a *API) releaseSSE(accountID uuid.UUID) {
	a.sseMu.Lock()
	defer a.sseMu.Unlock()
	a.sseActive[accountID]--
	if a.sseActive[accountID] == 0 {
		delete(a.sseActive, accountID)
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(w, 415, "Content-Type must be application/json")
		return false
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeError(w, 400, "invalid JSON body")
		return false
	}
	check := json.NewDecoder(bytes.NewReader(raw))
	if err := rejectDuplicateJSONKeys(check, 0); err != nil {
		writeError(w, 400, "invalid JSON body")
		return false
	}
	if _, err := check.Token(); err != io.EOF {
		writeError(w, 400, "invalid JSON body")
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		writeError(w, 400, "invalid JSON body")
		return false
	}
	return true
}

func rejectDuplicateJSONKeys(d *json.Decoder, depth int) error {
	if depth > 100 {
		return errors.New("JSON nesting limit exceeded")
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	start, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch start {
	case '{':
		seen := map[string]bool{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok || seen[name] {
				return errors.New("duplicate or invalid JSON key")
			}
			seen[name] = true
			if err := rejectDuplicateJSONKeys(d, depth+1); err != nil {
				return err
			}
		}
	case '[':
		for d.More() {
			if err := rejectDuplicateJSONKeys(d, depth+1); err != nil {
				return err
			}
		}
	default:
		return errors.New("unexpected JSON delimiter")
	}
	_, err = d.Token()
	return err
}
func writeJSON(w http.ResponseWriter, status int, v any) {
	httpresponse.JSON(w, status, v)
}
func writeError(w http.ResponseWriter, status int, message string) {
	httpresponse.Error(w, status, message)
}
func writeCodedError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": message, "code": code, "request_id": w.Header().Get("X-Request-ID")})
}
func writeNoContent(w http.ResponseWriter) {
	httpresponse.NoContent(w)
}
func writeDBError(w http.ResponseWriter, err error) {
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "not found")
		return
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505", "23P01":
			writeError(w, 409, "resource already exists")
			return
		case "23502", "23503", "23514", "22P02":
			writeError(w, 400, "request violates a data constraint")
			return
		}
	}
	writeError(w, 500, "database operation failed")
}
func recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recover() != nil {
				writeError(w, 500, "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}
func requestLog(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		if !strings.HasSuffix(r.URL.Path, "healthz") {
			log.Info("request", "request_id", w.Header().Get("X-Request-ID"), "method", r.Method, "path", r.URL.Path, "duration", time.Since(start))
		}
	})
}

func requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.Header.Get("X-Request-ID"))
		if !validRequestID(id) {
			id = uuid.NewString()
		}
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, r)
	})
}

func validRequestID(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for _, character := range value {
		if character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' || character >= '0' && character <= '9' || strings.ContainsRune("._:-", character) {
			continue
		}
		return false
	}
	return true
}
