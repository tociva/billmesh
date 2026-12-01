package checkout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

var (
	adapterTestMoney = Money{AmountMinor: 500, Currency: "INR"}
	adapterTestTime  = time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
)

func TestProviderAdapterConformance(t *testing.T) {
	factories := []struct {
		name string
		new  func() ProviderAdapter
	}{
		{name: "fake", new: func() ProviderAdapter { return newFakeProviderAdapter("fake", "test") }},
		{name: "ledger double", new: func() ProviderAdapter { return newLedgerAdapterDouble() }},
		{name: "remote double", new: func() ProviderAdapter { return remoteAdapterDouble{} }},
	}
	for _, factory := range factories {
		t.Run(factory.name, func(t *testing.T) {
			runAdapterConformance(t, factory.new())
		})
	}
}

func runAdapterConformance(t *testing.T, adapter ProviderAdapter) {
	t.Helper()
	ctx := context.Background()
	identity := adapter.Identity()
	if err := identity.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := adapter.Capabilities().Validate(); err != nil {
		t.Fatal(err)
	}
	if health := adapter.Readiness(ctx); !health.Healthy || health.Validate() != nil {
		t.Fatalf("adapter is not ready: %+v", health)
	}

	request := validProviderObjectRequest()
	object, err := adapter.CreateOrRecover(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if object.ObjectReference == "" || object.IdempotencyReference == "" || !object.Outcome.Valid() {
		t.Fatalf("invalid provider object: %+v", object)
	}
	recovered, err := adapter.CreateOrRecover(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.ObjectReference != object.ObjectReference {
		t.Fatalf("idempotent recovery changed object: %+v != %+v", recovered, object)
	}

	launch, err := adapter.PrepareLaunch(ctx, LaunchRequest{SessionID: request.SessionID, ObjectReference: object.ObjectReference})
	if err != nil || launch.Mode == "" || launch.Payload == nil {
		t.Fatalf("invalid hosted launch data: %+v err=%v", launch, err)
	}

	webhook, err := adapter.ParseAndVerifyWebhook(ctx, WebhookRequest{
		Headers: map[string][]string{"X-Test-Signature": {"valid"}}, Body: []byte(`{"captured":true}`), ReceivedAt: adapterTestTime,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := webhook.Validate(identity, adapterTestMoney); err != nil {
		t.Fatalf("webhook observation: %v", err)
	}
	if webhook.Verification != VerificationWebhookSignature {
		t.Fatalf("webhook verification = %q", webhook.Verification)
	}

	fetched, err := adapter.FetchPayment(ctx, FetchRequest{ObjectReference: object.ObjectReference})
	if err != nil {
		t.Fatal(err)
	}
	if err := fetched.Validate(identity, adapterTestMoney); err != nil {
		t.Fatalf("fetch observation: %v", err)
	}
	if fetched.Verification != VerificationProviderFetch {
		t.Fatalf("fetch verification = %q", fetched.Verification)
	}

	cancelled, err := adapter.Cancel(ctx, CancelRequest{ObjectReference: object.ObjectReference, IdempotencyReference: "cancel-1"})
	if err != nil || cancelled.Outcome != OutcomeCancelled {
		t.Fatalf("cancel observation: %+v err=%v", cancelled, err)
	}
	refunded, err := adapter.Refund(ctx, RefundRequest{PaymentReference: "payment-1", Money: adapterTestMoney, IdempotencyReference: "refund-1"})
	if err != nil || refunded.Outcome != OutcomeRefunded {
		t.Fatalf("refund observation: %+v err=%v", refunded, err)
	}
}

func TestProviderSelectionPolicy(t *testing.T) {
	ctx := context.Background()
	productID := uuid.MustParse("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	razorpay := newFakeProviderAdapter("razorpay", "test")
	razorpay.capabilities.Features = []string{"instant"}
	stripe := newFakeProviderAdapter("stripe", "test")
	stripe.capabilities.SupportedCurrencies = []string{"INR", "USD"}
	stripe.capabilities.Features = []string{"instant"}
	disabled := newFakeProviderAdapter("disabled", "test")
	disabled.capabilities.Enabled = false
	unhealthy := newFakeProviderAdapter("unhealthy", "test")
	unhealthy.health = AdapterReadiness{Code: ProviderFailureUnavailable}
	registry, err := NewRegistry(razorpay, stripe, disabled, unhealthy)
	if err != nil {
		t.Fatal(err)
	}

	cohortKey := cohortKeyInRange(0, 5000)
	policy, err := NewSelectionPolicy(razorpay.Identity().Key(), []SelectionRule{
		{
			Name: "instant rollout", Priority: 100, Application: "daybook",
			Environment: "production", MerchantAccount: "merchant-test", ProductID: productID,
			Currency: "INR", Feature: "instant", CohortStart: 0, CohortEnd: 5000,
			Target: stripe.Identity().Key(),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	base := SelectionContext{
		Application: "other", Environment: "production", MerchantAccount: "merchant-test",
		ProductID: productID, Currency: "INR", RolloutCohortKey: "account-default",
	}
	selection, err := policy.Select(ctx, registry, base)
	if err != nil {
		t.Fatal(err)
	}
	if selection.Identity != razorpay.Identity() || selection.Rule != "default" {
		t.Fatalf("default selection = %+v", selection)
	}

	override := base
	override.Application = "daybook"
	override.Features = []string{"instant"}
	override.RolloutCohortKey = cohortKey
	selection, err = policy.Select(ctx, registry, override)
	if err != nil {
		t.Fatal(err)
	}
	if selection.Identity != stripe.Identity() || selection.Rule != "instant rollout" {
		t.Fatalf("rule selection = %+v", selection)
	}

	t.Run("consumer override rejected", func(t *testing.T) {
		input := base
		input.RequestedProvider = "stripe"
		_, err := policy.Select(ctx, registry, input)
		if !errors.Is(err, ErrProviderSelectionControlled) {
			t.Fatalf("override error = %v", err)
		}
	})
	t.Run("disabled", func(t *testing.T) {
		assertSelectionFailure(t, ctx, registry, disabled.Identity().Key(), base, ProviderFailureDisabled)
	})
	t.Run("unsupported currency", func(t *testing.T) {
		input := base
		input.Currency = "USD"
		assertSelectionFailure(t, ctx, registry, razorpay.Identity().Key(), input, ProviderFailureUnsupportedCurrency)
	})
	t.Run("unhealthy", func(t *testing.T) {
		assertSelectionFailure(t, ctx, registry, unhealthy.Identity().Key(), base, ProviderFailureUnavailable)
	})
	t.Run("outside rollout cohort uses default", func(t *testing.T) {
		input := override
		input.RolloutCohortKey = cohortKeyInRange(5000, 10000)
		selected, selectErr := policy.Select(ctx, registry, input)
		if selectErr != nil {
			t.Fatal(selectErr)
		}
		if selected.Identity != razorpay.Identity() {
			t.Fatalf("outside cohort selected %+v", selected)
		}
	})
}

func TestConfigurationSwitchDoesNotAlterExistingSession(t *testing.T) {
	razorpay := newFakeProviderAdapter("razorpay", "test")
	stripe := newFakeProviderAdapter("stripe", "test")
	registry, err := NewRegistry(razorpay, stripe)
	if err != nil {
		t.Fatal(err)
	}
	originalPolicy, err := NewSelectionPolicy(razorpay.Identity().Key(), nil)
	if err != nil {
		t.Fatal(err)
	}
	selectionContext := SelectionContext{
		Application: "daybook", Environment: "production", MerchantAccount: "merchant-test",
		ProductID: uuid.New(), Currency: "INR", RolloutCohortKey: "account-1",
	}
	original, err := originalPolicy.Select(context.Background(), registry, selectionContext)
	if err != nil {
		t.Fatal(err)
	}

	switchedPolicy, err := NewSelectionPolicy(stripe.Identity().Key(), nil)
	if err != nil {
		t.Fatal(err)
	}
	newSession, err := switchedPolicy.Select(context.Background(), registry, selectionContext)
	if err != nil {
		t.Fatal(err)
	}
	if newSession.Identity != stripe.Identity() {
		t.Fatalf("new session did not use switched policy: %+v", newSession)
	}
	existing, err := switchedPolicy.ResolveExisting(registry, original.Identity)
	if err != nil {
		t.Fatal(err)
	}
	if existing.Identity() != razorpay.Identity() {
		t.Fatalf("existing session was repinned: %+v", existing.Identity())
	}
}

func TestProviderCohortSwitchDoesNotChangeConsumerCheckoutContract(t *testing.T) {
	razorpay := newFakeProviderAdapter("razorpay", "production")
	stripe := newFakeProviderAdapter("stripe", "production")
	registry, err := NewRegistry(razorpay, stripe)
	if err != nil {
		t.Fatal(err)
	}
	productID := uuid.MustParse("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	policy, err := NewSelectionPolicy(razorpay.Identity().Key(), []SelectionRule{{
		Name: "provider migration cohort", Priority: 100, Application: "daybook", Environment: "production",
		MerchantAccount: "merchant-test", ProductID: productID, Currency: "INR",
		CohortStart: 0, CohortEnd: 5000, Target: stripe.Identity().Key(),
	}})
	if err != nil {
		t.Fatal(err)
	}
	base := SelectionContext{
		Application: "daybook", Environment: "production", MerchantAccount: "merchant-test",
		ProductID: productID, Currency: "INR",
	}
	inside, outside := base, base
	inside.RolloutCohortKey = cohortKeyInRange(0, 5000)
	outside.RolloutCohortKey = cohortKeyInRange(5000, 10000)
	insideSelection, err := policy.Select(context.Background(), registry, inside)
	if err != nil {
		t.Fatal(err)
	}
	outsideSelection, err := policy.Select(context.Background(), registry, outside)
	if err != nil {
		t.Fatal(err)
	}
	if insideSelection.Identity.Provider != "stripe" || outsideSelection.Identity.Provider != "razorpay" {
		t.Fatalf("cohort switch did not change internal adapters: inside=%+v outside=%+v", insideSelection, outsideSelection)
	}

	publicCheckout := NewHostedCheckout(
		"https://checkout.billme.sh/session/opaque-token", adapterTestTime.Add(time.Hour),
		"https://app.daybook.cloud/app/management/subscription/payment-success",
		"https://app.daybook.cloud/app/management/subscription/payment-success",
	)
	type pinnedSession struct {
		provider AdapterIdentity
		checkout HostedCheckout
	}
	sessions := []pinnedSession{
		{provider: insideSelection.Identity, checkout: publicCheckout},
		{provider: outsideSelection.Identity, checkout: publicCheckout},
	}
	var contract []byte
	for _, session := range sessions {
		encoded, marshalErr := json.Marshal(struct {
			Checkout HostedCheckout `json:"checkout"`
		}{Checkout: session.checkout})
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		if contract == nil {
			contract = encoded
		} else if string(encoded) != string(contract) {
			t.Fatalf("provider cohort changed consumer contract: %s != %s", encoded, contract)
		}
		if strings.Contains(string(encoded), session.provider.Provider) || strings.Contains(string(encoded), "provider") {
			t.Fatalf("consumer contract exposed cohort provider: %s", encoded)
		}
	}
}

func TestProviderIdentityIsPersistedBeforeMutation(t *testing.T) {
	adapter := newFakeProviderAdapter("razorpay", "test")
	registry, err := NewRegistry(adapter)
	if err != nil {
		t.Fatal(err)
	}
	order := make([]string, 0, 2)
	adapter.onCreate = func() { order = append(order, "provider") }
	persister := &recordingPinPersister{persist: func() error {
		order = append(order, "persist")
		return nil
	}}
	coordinator, err := NewMutationCoordinator(registry, persister)
	if err != nil {
		t.Fatal(err)
	}
	_, err = coordinator.CreateOrRecover(context.Background(), ProviderSelection{Identity: adapter.Identity()}, 1, validProviderObjectRequest())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, ",") != "persist,provider" {
		t.Fatalf("mutation order = %v", order)
	}

	order = order[:0]
	persister.persist = func() error { return errors.New("database unavailable") }
	_, err = coordinator.CreateOrRecover(context.Background(), ProviderSelection{Identity: adapter.Identity()}, 1, validProviderObjectRequest())
	if err == nil {
		t.Fatal("provider mutation proceeded without persisted pin")
	}
	if len(order) != 0 {
		t.Fatalf("provider was called after persistence failure: %v", order)
	}
}

func TestReadinessAndConsumerContractDoNotLeakProviderMaterial(t *testing.T) {
	const secret = "provider-secret-value"
	const rawMessage = "raw provider authentication response"
	adapter := newFakeProviderAdapter("razorpay", "test")
	adapter.secret = secret
	registry, err := NewRegistry(adapter)
	if err != nil {
		t.Fatal(err)
	}
	report, err := json.Marshal(registry.Readiness(context.Background()))
	if err != nil {
		t.Fatal(err)
	}
	checkout := NewHostedCheckout(
		"https://checkout.billme.sh/session/opaque-token", adapterTestTime.Add(time.Hour),
		"https://app.example/success", "https://app.example/cancel",
	)
	consumer, err := json.Marshal(checkout)
	if err != nil {
		t.Fatal(err)
	}
	launch, err := adapter.PrepareLaunch(context.Background(), LaunchRequest{SessionID: uuid.New(), ObjectReference: "order-private"})
	if err != nil || launch.Payload["public_key"] == nil {
		t.Fatalf("hosted launch fixture: %+v err=%v", launch, err)
	}
	providerErr := NewAdapterError("create", ProviderFailureAuthentication, false, errors.New(rawMessage))

	combined := string(report) + string(consumer) + providerErr.Error()
	for _, forbidden := range []string{secret, rawMessage, "public-key-private", "order-private", "merchant-test"} {
		if strings.Contains(combined, forbidden) {
			t.Fatalf("public material leaked %q: %s", forbidden, combined)
		}
	}
	if strings.Contains(string(consumer), "provider") || strings.Contains(string(consumer), "payload") {
		t.Fatalf("consumer checkout exposed adapter fields: %s", consumer)
	}
}

func TestAdapterFaultsUseStableSafeCategories(t *testing.T) {
	for _, test := range []struct {
		name      string
		code      ProviderFailure
		retryable bool
	}{
		{name: "timeout", code: ProviderFailureTimeout, retryable: true},
		{name: "rate limit", code: ProviderFailureRateLimited, retryable: true},
		{name: "malformed response", code: ProviderFailureMalformedResponse, retryable: false},
		{name: "uncertain commit", code: ProviderFailureUncertainCommit, retryable: true},
		{name: "authentication", code: ProviderFailureAuthentication, retryable: false},
		{name: "outage", code: ProviderFailureUnavailable, retryable: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			const rawSecret = "secret raw provider failure"
			adapter := faultingAdapter{
				fakeProviderAdapter: newFakeProviderAdapter("fault", "test"),
				failure:             NewAdapterError("create", test.code, test.retryable, errors.New(rawSecret)),
			}
			_, err := adapter.CreateOrRecover(context.Background(), validProviderObjectRequest())
			var adapterErr *AdapterError
			if !errors.As(err, &adapterErr) {
				t.Fatalf("fault error type = %T", err)
			}
			if adapterErr.Code() != test.code || adapterErr.Retryable() != test.retryable {
				t.Fatalf("fault classification = %q retryable=%t", adapterErr.Code(), adapterErr.Retryable())
			}
			if strings.Contains(err.Error(), rawSecret) || !PublicFailureForProvider(test.code).Valid() {
				t.Fatalf("unsafe or invalid mapped failure: %v", err)
			}
		})
	}
}

func TestRegistryRejectsDuplicateAdapterKeyAndReportsSafeReadiness(t *testing.T) {
	first := newFakeProviderAdapter("razorpay", "test")
	registry, err := NewRegistry(first)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(newFakeProviderAdapter("razorpay", "test")); err == nil {
		t.Fatal("duplicate adapter key was accepted")
	}
	report := registry.Readiness(context.Background())
	if !report.Ready || report.Capability != "payments" || len(report.Adapters) != 1 {
		t.Fatalf("readiness report = %+v", report)
	}
	if report.Adapters[0].Provider != "razorpay" || report.Adapters[0].Environment != "test" {
		t.Fatalf("adapter diagnostic = %+v", report.Adapters[0])
	}
}

func assertSelectionFailure(t *testing.T, ctx context.Context, registry *Registry, target ProviderKey, input SelectionContext, code ProviderFailure) {
	t.Helper()
	policy, err := NewSelectionPolicy(target, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = policy.Select(ctx, registry, input)
	var adapterErr *AdapterError
	if !errors.As(err, &adapterErr) || adapterErr.Code() != code {
		t.Fatalf("selection error = %v, want %q", err, code)
	}
}

func cohortKeyInRange(start, end uint16) string {
	for index := 0; ; index++ {
		key := fmt.Sprintf("cohort-%d", index)
		bucket := rolloutBucket(key)
		if bucket >= start && bucket < end {
			return key
		}
	}
}

func validProviderObjectRequest() ProviderObjectRequest {
	return ProviderObjectRequest{
		SessionID: uuid.New(), PaymentID: uuid.New(), AccountID: uuid.New(), ProductID: uuid.New(), SubjectID: uuid.New(),
		Purpose: PurposeCreditPackPurchase, Money: adapterTestMoney, OperationReference: "operation-1",
	}
}

type recordingPinPersister struct {
	persist func() error
}

func (p *recordingPinPersister) PersistProviderPin(context.Context, uuid.UUID, int64, AdapterIdentity) error {
	return p.persist()
}

type fakeProviderAdapter struct {
	identity     AdapterIdentity
	capabilities AdapterCapabilities
	health       AdapterReadiness
	secret       string
	onCreate     func()
}

func newFakeProviderAdapter(name, environment string) *fakeProviderAdapter {
	return &fakeProviderAdapter{
		identity: AdapterIdentity{Provider: name, Environment: environment, MerchantAccount: "merchant-test", ContractVersion: AdapterContractVersionV1},
		capabilities: AdapterCapabilities{
			Enabled: true, SupportedCurrencies: []string{"INR"}, CanCancel: true, CanRefund: true,
		},
		health: AdapterReadiness{Healthy: true},
	}
}

func (a *fakeProviderAdapter) Identity() AdapterIdentity                  { return a.identity }
func (a *fakeProviderAdapter) Capabilities() AdapterCapabilities          { return a.capabilities }
func (a *fakeProviderAdapter) Readiness(context.Context) AdapterReadiness { return a.health }
func (a *fakeProviderAdapter) CreateOrRecover(_ context.Context, request ProviderObjectRequest) (ProviderObject, error) {
	if a.onCreate != nil {
		a.onCreate()
	}
	return ProviderObject{ObjectReference: "object-" + request.OperationReference, IdempotencyReference: request.OperationReference, Outcome: OutcomeCreated, Retryable: true}, nil
}
func (a *fakeProviderAdapter) PrepareLaunch(_ context.Context, request LaunchRequest) (HostedLaunchData, error) {
	return HostedLaunchData{Mode: "sdk", Payload: map[string]any{"public_key": "public-key-private", "object": request.ObjectReference}}, nil
}
func (a *fakeProviderAdapter) ParseAndVerifyWebhook(context.Context, WebhookRequest) (ProviderObservation, error) {
	return testObservation(a.identity, OutcomeCaptured, VerificationWebhookSignature), nil
}
func (a *fakeProviderAdapter) FetchPayment(context.Context, FetchRequest) (ProviderObservation, error) {
	return testObservation(a.identity, OutcomeCaptured, VerificationProviderFetch), nil
}
func (a *fakeProviderAdapter) Cancel(context.Context, CancelRequest) (ProviderObservation, error) {
	return testObservation(a.identity, OutcomeCancelled, VerificationProviderFetch), nil
}
func (a *fakeProviderAdapter) Refund(context.Context, RefundRequest) (ProviderObservation, error) {
	return testObservation(a.identity, OutcomeRefunded, VerificationProviderFetch), nil
}

type ledgerAdapterDouble struct {
	objects map[string]ProviderObject
}

func newLedgerAdapterDouble() *ledgerAdapterDouble {
	return &ledgerAdapterDouble{objects: make(map[string]ProviderObject)}
}
func (a *ledgerAdapterDouble) Identity() AdapterIdentity {
	return AdapterIdentity{Provider: "ledger_double", Environment: "test", MerchantAccount: "ledger", ContractVersion: 1}
}
func (a *ledgerAdapterDouble) Capabilities() AdapterCapabilities {
	return AdapterCapabilities{Enabled: true, SupportedCurrencies: []string{"INR"}, CanCancel: true, CanRefund: true}
}
func (a *ledgerAdapterDouble) Readiness(context.Context) AdapterReadiness {
	return AdapterReadiness{Healthy: true}
}
func (a *ledgerAdapterDouble) CreateOrRecover(_ context.Context, request ProviderObjectRequest) (ProviderObject, error) {
	if existing, ok := a.objects[request.OperationReference]; ok {
		return existing, nil
	}
	created := ProviderObject{ObjectReference: uuid.NewString(), IdempotencyReference: request.OperationReference, Outcome: OutcomeCreated, Retryable: true}
	a.objects[request.OperationReference] = created
	return created, nil
}
func (a *ledgerAdapterDouble) PrepareLaunch(context.Context, LaunchRequest) (HostedLaunchData, error) {
	return HostedLaunchData{Mode: "redirect", Payload: map[string]any{"ready": true}}, nil
}
func (a *ledgerAdapterDouble) ParseAndVerifyWebhook(context.Context, WebhookRequest) (ProviderObservation, error) {
	return testObservation(a.Identity(), OutcomeCaptured, VerificationWebhookSignature), nil
}
func (a *ledgerAdapterDouble) FetchPayment(context.Context, FetchRequest) (ProviderObservation, error) {
	return testObservation(a.Identity(), OutcomeCaptured, VerificationProviderFetch), nil
}
func (a *ledgerAdapterDouble) Cancel(context.Context, CancelRequest) (ProviderObservation, error) {
	return testObservation(a.Identity(), OutcomeCancelled, VerificationProviderFetch), nil
}
func (a *ledgerAdapterDouble) Refund(context.Context, RefundRequest) (ProviderObservation, error) {
	return testObservation(a.Identity(), OutcomeRefunded, VerificationProviderFetch), nil
}

type remoteAdapterDouble struct{}

func (remoteAdapterDouble) Identity() AdapterIdentity {
	return AdapterIdentity{Provider: "remote_double", Environment: "sandbox", MerchantAccount: "remote", ContractVersion: 1}
}
func (remoteAdapterDouble) Capabilities() AdapterCapabilities {
	return AdapterCapabilities{Enabled: true, SupportedCurrencies: []string{"INR"}, CanCancel: true, CanRefund: true}
}
func (remoteAdapterDouble) Readiness(context.Context) AdapterReadiness {
	return AdapterReadiness{Healthy: true}
}
func (remoteAdapterDouble) CreateOrRecover(_ context.Context, request ProviderObjectRequest) (ProviderObject, error) {
	return ProviderObject{ObjectReference: "remote:" + request.OperationReference, IdempotencyReference: request.OperationReference, Outcome: OutcomePending}, nil
}
func (remoteAdapterDouble) PrepareLaunch(context.Context, LaunchRequest) (HostedLaunchData, error) {
	return HostedLaunchData{Mode: "fields", Payload: map[string]any{"version": 1}}, nil
}
func (a remoteAdapterDouble) ParseAndVerifyWebhook(context.Context, WebhookRequest) (ProviderObservation, error) {
	return testObservation(a.Identity(), OutcomeCaptured, VerificationWebhookSignature), nil
}
func (a remoteAdapterDouble) FetchPayment(context.Context, FetchRequest) (ProviderObservation, error) {
	return testObservation(a.Identity(), OutcomeCaptured, VerificationProviderFetch), nil
}
func (a remoteAdapterDouble) Cancel(context.Context, CancelRequest) (ProviderObservation, error) {
	return testObservation(a.Identity(), OutcomeCancelled, VerificationProviderFetch), nil
}
func (a remoteAdapterDouble) Refund(context.Context, RefundRequest) (ProviderObservation, error) {
	return testObservation(a.Identity(), OutcomeRefunded, VerificationProviderFetch), nil
}

type faultingAdapter struct {
	*fakeProviderAdapter
	failure error
}

func (a faultingAdapter) CreateOrRecover(context.Context, ProviderObjectRequest) (ProviderObject, error) {
	return ProviderObject{}, a.failure
}

func testObservation(identity AdapterIdentity, outcome PaymentOutcome, method VerificationMethod) ProviderObservation {
	return ProviderObservation{
		Identity: identity, ObjectReference: "object-1", PaymentReference: "payment-1",
		Outcome: outcome, Money: adapterTestMoney, OccurredAt: adapterTestTime, Verification: method,
	}
}
