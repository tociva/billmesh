package checkout

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestFakeProviderTopologyExercisesTheGenericAdapterContract(t *testing.T) {
	now := time.Date(2026, time.December, 2, 12, 0, 0, 0, time.UTC)
	adapters := []*topologyFakeAdapter{
		newTopologyFakeAdapter("alpha_fake", "merchant_alpha", "ord_test_", "pay_test_", "evt_test_", false),
		newTopologyFakeAdapter("reverse_fake", "merchant_reverse", "PSP::", "900000", "notification::", true),
	}
	registry, err := NewRegistry(adapters[0], adapters[1])
	if err != nil {
		t.Fatal(err)
	}

	for _, adapter := range adapters {
		for _, purpose := range []Purpose{PurposeSubscriptionTransition, PurposeCreditPackPurchase} {
			t.Run(adapter.identity.Provider+"/"+string(purpose), func(t *testing.T) {
				request := validProviderObjectRequest()
				request.Purpose = purpose
				request.OperationReference = string(purpose) + "-operation"

				created, err := adapter.CreateOrRecover(context.Background(), request)
				if err != nil {
					t.Fatal(err)
				}
				duplicate, err := adapter.CreateOrRecover(context.Background(), request)
				if err != nil || duplicate != created {
					t.Fatalf("idempotent create changed the provider object: created=%+v duplicate=%+v err=%v", created, duplicate, err)
				}

				launch, err := PrepareHostedLaunch(context.Background(), registry, HostedLaunchSession{
					SessionID: request.SessionID, State: "open", ExpiresAt: now.Add(time.Minute),
					Identity: adapter.Identity(), ObjectReference: created.ObjectReference,
				}, now)
				if err != nil || launch.Mode == "" || len(launch.Payload) == 0 {
					t.Fatalf("generic hosted launch failed: launch=%+v err=%v", launch, err)
				}

				expected := PaymentExpectation{
					Purpose: purpose, Identity: adapter.Identity(), Money: request.Money,
					ObjectReference: created.ObjectReference,
				}
				reducer, err := NewEvidenceReducer(expected)
				if err != nil {
					t.Fatal(err)
				}
				var captured ProviderObservation
				for index := 0; index < 2; index++ {
					observation, err := adapter.ParseAndVerifyWebhook(context.Background(), WebhookRequest{
						Headers: map[string][]string{"X-Fake-Delivery": {fmt.Sprint(index + 1)}},
						Body:    []byte(fmt.Sprintf(`{"delivery":%d}`, index+1)), ReceivedAt: now,
					})
					if err != nil {
						t.Fatal(err)
					}
					disposition, err := reducer.Apply(observation)
					if err != nil {
						t.Fatal(err)
					}
					if index == 1 && adapter.reverseEvents && disposition != EvidenceStale {
						t.Fatalf("reverse provider regression disposition = %q, want stale", disposition)
					}
					if observation.Outcome == OutcomeCaptured {
						captured = observation
					}
				}
				if reducer.State().Outcome != OutcomeCaptured {
					t.Fatalf("out-of-order evidence converged to %q", reducer.State().Outcome)
				}

				fulfiller := &genericCaptureRecorder{}
				if err := ApplyCapturedObservation(context.Background(), expected, captured, fulfiller); err != nil {
					t.Fatal(err)
				}
				if len(fulfiller.captures) != 1 || fulfiller.captures[0].Purpose != purpose {
					t.Fatalf("generic fulfilment lost paid purpose: %+v", fulfiller.captures)
				}

				public := NewHostedCheckout(
					"https://checkout.billme.sh/session/opaque-token", now.Add(time.Minute),
					"https://app.example/success", "https://app.example/cancel",
				)
				raw, err := json.Marshal(Resource{Status: StatusRequiresPayment, Revision: 1, Checkout: &public})
				if err != nil {
					t.Fatal(err)
				}
				for _, providerDetail := range []string{
					adapter.identity.Provider, adapter.identity.MerchantAccount,
					created.ObjectReference, captured.PaymentReference, captured.EventReference,
				} {
					if strings.Contains(string(raw), providerDetail) {
						t.Fatalf("public checkout became provider-shaped: %s", raw)
					}
				}
			})
		}
	}
}

func TestFakeProviderTopologySwitchesNewSessionsAndPreservesExistingPins(t *testing.T) {
	alpha := newTopologyFakeAdapter("alpha_fake", "merchant_alpha", "ord_test_", "pay_test_", "evt_test_", false)
	reverse := newTopologyFakeAdapter("reverse_fake", "merchant_reverse", "PSP::", "900000", "notification::", true)
	registry, err := NewRegistry(alpha, reverse)
	if err != nil {
		t.Fatal(err)
	}
	productID := uuid.New()
	selection := SelectionContext{
		Application: "daybook", Environment: "test", MerchantAccount: "billmesh-test",
		ProductID: productID, Currency: "INR", RolloutCohortKey: "cohort-1",
	}

	alphaPolicy, err := NewSelectionPolicy(alpha.Identity().Key(), nil)
	if err != nil {
		t.Fatal(err)
	}
	oldSession, err := alphaPolicy.Select(context.Background(), registry, selection)
	if err != nil {
		t.Fatal(err)
	}
	reversePolicy, err := NewSelectionPolicy(reverse.Identity().Key(), nil)
	if err != nil {
		t.Fatal(err)
	}
	newSession, err := reversePolicy.Select(context.Background(), registry, selection)
	if err != nil {
		t.Fatal(err)
	}
	if oldSession.Identity.Provider == newSession.Identity.Provider {
		t.Fatal("provider policy switch did not route new sessions to the second fake")
	}

	pinned, err := reversePolicy.ResolveExisting(registry, oldSession.Identity)
	if err != nil {
		t.Fatal(err)
	}
	if pinned.Identity() != alpha.Identity() {
		t.Fatalf("existing session moved providers: got %+v want %+v", pinned.Identity(), alpha.Identity())
	}
}

type topologyFakeAdapter struct {
	identity                    AdapterIdentity
	objectPrefix, paymentPrefix string
	eventPrefix                 string
	reverseEvents               bool
	objects                     map[string]ProviderObject
	activeObject, activePayment string
	delivery                    int
}

func newTopologyFakeAdapter(provider, merchant, objectPrefix, paymentPrefix, eventPrefix string, reverse bool) *topologyFakeAdapter {
	return &topologyFakeAdapter{
		identity: AdapterIdentity{
			Provider: provider, Environment: "test", MerchantAccount: merchant,
			ContractVersion: AdapterContractVersionV1,
		},
		objectPrefix: objectPrefix, paymentPrefix: paymentPrefix, eventPrefix: eventPrefix,
		reverseEvents: reverse, objects: make(map[string]ProviderObject),
	}
}

func (a *topologyFakeAdapter) Identity() AdapterIdentity { return a.identity }
func (a *topologyFakeAdapter) Capabilities() AdapterCapabilities {
	return AdapterCapabilities{
		Enabled: true, SupportedCurrencies: []string{"INR"}, Features: []string{"hosted_checkout"},
		CanCancel: true, CanRefund: true,
	}
}
func (a *topologyFakeAdapter) Readiness(context.Context) AdapterReadiness {
	return AdapterReadiness{Healthy: true}
}
func (a *topologyFakeAdapter) CreateOrRecover(_ context.Context, request ProviderObjectRequest) (ProviderObject, error) {
	if existing, found := a.objects[request.OperationReference]; found {
		return existing, nil
	}
	object := ProviderObject{
		ObjectReference:      a.objectPrefix + request.OperationReference,
		IdempotencyReference: "idempotency::" + request.OperationReference,
		Outcome:              OutcomeCreated, Retryable: true,
	}
	a.objects[request.OperationReference] = object
	a.activeObject = object.ObjectReference
	a.activePayment = a.paymentPrefix + request.PaymentID.String()
	a.delivery = 0
	return object, nil
}
func (a *topologyFakeAdapter) PrepareLaunch(_ context.Context, request LaunchRequest) (HostedLaunchData, error) {
	if a.reverseEvents {
		return HostedLaunchData{Mode: "redirect", Payload: map[string]any{"continuation": "continue::" + request.ObjectReference}}, nil
	}
	return HostedLaunchData{Mode: "sdk", Payload: map[string]any{"public_id": "public::" + request.ObjectReference}}, nil
}
func (a *topologyFakeAdapter) ParseAndVerifyWebhook(_ context.Context, request WebhookRequest) (ProviderObservation, error) {
	a.delivery++
	outcome := OutcomeAuthorized
	providerTime := adapterTestTime
	scenario := string(request.Body)
	if strings.Contains(scenario, `"pending"`) {
		outcome = OutcomePending
	} else if strings.Contains(scenario, `"failed"`) {
		outcome = OutcomeFailed
	} else if strings.Contains(scenario, `"captured"`) ||
		(!a.reverseEvents && a.delivery == 2) || (a.reverseEvents && a.delivery == 1) {
		outcome = OutcomeCaptured
		providerTime = adapterTestTime.Add(time.Minute)
	}
	observation := ProviderObservation{
		Identity: a.identity, ProviderEventType: "fake.payment." + string(outcome), Supported: true,
		ObjectReference: a.activeObject, PaymentReference: a.activePayment,
		EventReference: a.eventPrefix + fmt.Sprint(a.delivery), Outcome: outcome,
		Money: adapterTestMoney, OccurredAt: providerTime, Verification: VerificationWebhookSignature,
	}
	if outcome == OutcomeFailed {
		observation.Failure = ProviderFailureUnavailable
	}
	return observation, nil
}
func (a *topologyFakeAdapter) FetchPayment(context.Context, FetchRequest) (ProviderObservation, error) {
	return ProviderObservation{
		Identity: a.identity, Supported: true, ObjectReference: a.activeObject,
		PaymentReference: a.activePayment, EventReference: a.eventPrefix + "fetch",
		Outcome: OutcomeCaptured, Money: adapterTestMoney, OccurredAt: adapterTestTime.Add(time.Minute),
		Verification: VerificationProviderFetch,
	}, nil
}
func (a *topologyFakeAdapter) Cancel(context.Context, CancelRequest) (ProviderObservation, error) {
	return ProviderObservation{
		Identity: a.identity, ProviderEventType: "fake.payment.cancelled", Supported: true,
		ObjectReference: a.activeObject, PaymentReference: a.activePayment,
		EventReference: a.eventPrefix + "cancel", Outcome: OutcomeCancelled,
		Money: adapterTestMoney, OccurredAt: adapterTestTime, Verification: VerificationProviderFetch,
	}, nil
}
func (a *topologyFakeAdapter) Refund(context.Context, RefundRequest) (ProviderObservation, error) {
	return ProviderObservation{
		Identity: a.identity, ProviderEventType: "fake.refund.completed", Supported: true,
		ObjectReference: a.activeObject, PaymentReference: a.activePayment,
		EventReference: a.eventPrefix + "refund", RefundReference: "refund::" + a.activePayment,
		Outcome: OutcomeRefunded, Money: adapterTestMoney, OccurredAt: adapterTestTime,
		Verification: VerificationProviderFetch,
	}, nil
}
