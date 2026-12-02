package checkout

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestFakeProvidersCompleteBothPaidPurposeJourneys(t *testing.T) {
	forEachFakeProviderPurpose(t, func(t *testing.T, adapter *topologyFakeAdapter, purpose Purpose) {
		journey := newFakeProviderJourney(t, adapter, purpose)
		var captured ProviderObservation
		for index := 0; index < 2; index++ {
			observation, err := adapter.ParseAndVerifyWebhook(context.Background(), WebhookRequest{
				Body: []byte(fmt.Sprintf(`{"delivery":%d}`, index+1)), ReceivedAt: journey.now,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := journey.reducer.Apply(observation); err != nil {
				t.Fatal(err)
			}
			if observation.Outcome == OutcomeCaptured {
				captured = observation
			}
		}
		if journey.reducer.State().Outcome != OutcomeCaptured {
			t.Fatalf("successful %s journey ended in %q", purpose, journey.reducer.State().Outcome)
		}
		if err := ApplyCapturedObservation(context.Background(), journey.expected, captured, journey.fulfiller); err != nil {
			t.Fatal(err)
		}
		if len(journey.fulfiller.captures) != 1 || journey.fulfiller.captures[0].Purpose != purpose {
			t.Fatalf("successful journey fulfilment = %+v", journey.fulfiller.captures)
		}
		if err := (Resource{Status: StatusCompleted, Revision: 2}).Validate(journey.now); err != nil {
			t.Fatalf("completed public resource is invalid: %v", err)
		}
	})
}

func TestFakeProvidersCancelAndDismissBothPaidPurposesSafely(t *testing.T) {
	forEachFakeProviderPurpose(t, func(t *testing.T, adapter *topologyFakeAdapter, purpose Purpose) {
		t.Run("cancel_before_launch", func(t *testing.T) {
			journey := newFakeProviderJourney(t, adapter, purpose)
			observation, err := adapter.Cancel(context.Background(), CancelRequest{
				ObjectReference: journey.object.ObjectReference, IdempotencyReference: "cancel-once",
			})
			if err != nil {
				t.Fatal(err)
			}
			if disposition, err := journey.reducer.Apply(observation); err != nil || disposition != EvidenceApplied {
				t.Fatalf("cancellation evidence disposition=%q err=%v", disposition, err)
			}
			failure := FailureCheckoutCancelled
			if err := (Resource{Status: StatusCancelled, FailureCode: &failure, Revision: 2}).Validate(journey.now); err != nil {
				t.Fatal(err)
			}
			if len(journey.fulfiller.captures) != 0 {
				t.Fatal("pre-launch cancellation fulfilled the paid purpose")
			}
		})

		t.Run("dismiss_after_launch", func(t *testing.T) {
			fresh := cloneTopologyAdapter(adapter)
			journey := newFakeProviderJourney(t, fresh, purpose)
			registry, err := NewRegistry(fresh)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := PrepareHostedLaunch(context.Background(), registry, HostedLaunchSession{
				SessionID: journey.request.SessionID, State: "open", ExpiresAt: journey.now.Add(time.Minute),
				Identity: fresh.Identity(), ObjectReference: journey.object.ObjectReference,
			}, journey.now); err != nil {
				t.Fatal(err)
			}
			// Provider dismissal supplies no authoritative evidence. The resource
			// therefore remains payable and no financial fulfilment is attempted.
			checkout := NewHostedCheckout(
				"https://checkout.billme.sh/session/opaque-token", journey.now.Add(time.Minute),
				"https://app.example/success", "https://app.example/cancel",
			)
			if err := (Resource{Status: StatusRequiresPayment, Revision: 1, Checkout: &checkout}).Validate(journey.now); err != nil {
				t.Fatal(err)
			}
			if journey.reducer.State().Outcome != OutcomeCreated || len(journey.fulfiller.captures) != 0 {
				t.Fatal("provider dismissal changed authoritative payment state")
			}
		})
	})
}

func TestFakeProvidersNormalizeFailureAndDelayedWebhookJourneys(t *testing.T) {
	forEachFakeProviderPurpose(t, func(t *testing.T, adapter *topologyFakeAdapter, purpose Purpose) {
		t.Run("provider_failure", func(t *testing.T) {
			journey := newFakeProviderJourney(t, adapter, purpose)
			failed, err := adapter.ParseAndVerifyWebhook(context.Background(), WebhookRequest{
				Body: []byte(`{"scenario":"failed"}`), ReceivedAt: journey.now,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := journey.reducer.Apply(failed); err != nil {
				t.Fatal(err)
			}
			if journey.reducer.State().Outcome != OutcomeFailed || failed.Failure != ProviderFailureUnavailable {
				t.Fatalf("provider failure was not normalized: observation=%+v state=%+v", failed, journey.reducer.State())
			}
			failure := FailurePaymentFailed
			if err := (Resource{Status: StatusFailed, FailureCode: &failure, Revision: 2}).Validate(journey.now); err != nil {
				t.Fatal(err)
			}
		})

		t.Run("delayed_webhook_while_polling", func(t *testing.T) {
			fresh := cloneTopologyAdapter(adapter)
			journey := newFakeProviderJourney(t, fresh, purpose)
			pending, err := fresh.ParseAndVerifyWebhook(context.Background(), WebhookRequest{
				Body: []byte(`{"scenario":"pending"}`), ReceivedAt: journey.now,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := journey.reducer.Apply(pending); err != nil {
				t.Fatal(err)
			}
			if err := (Resource{Status: StatusProcessing, Revision: 2}).Validate(journey.now); err != nil {
				t.Fatal(err)
			}
			captured, err := fresh.ParseAndVerifyWebhook(context.Background(), WebhookRequest{
				Body: []byte(`{"scenario":"captured"}`), ReceivedAt: journey.now.Add(time.Minute),
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := journey.reducer.Apply(captured); err != nil {
				t.Fatal(err)
			}
			if err := ApplyCapturedObservation(context.Background(), journey.expected, captured, journey.fulfiller); err != nil {
				t.Fatal(err)
			}
			if journey.reducer.State().Outcome != OutcomeCaptured || len(journey.fulfiller.captures) != 1 {
				t.Fatal("delayed webhook did not converge exactly once")
			}
		})
	})
}

func TestFakeProvidersRecoverLostWebhooksAndDeduplicateRefreshes(t *testing.T) {
	forEachFakeProviderPurpose(t, func(t *testing.T, adapter *topologyFakeAdapter, purpose Purpose) {
		journey := newFakeProviderJourney(t, adapter, purpose)

		for index := 0; index < 3; index++ {
			recovered, err := adapter.CreateOrRecover(context.Background(), journey.request)
			if err != nil || recovered != journey.object {
				t.Fatalf("refresh or duplicate tab changed provider object: recovered=%+v err=%v", recovered, err)
			}
		}

		capture, err := adapter.FetchPayment(context.Background(), FetchRequest{ObjectReference: journey.object.ObjectReference})
		if err != nil {
			t.Fatal(err)
		}
		first, err := journey.reducer.Apply(capture)
		if err != nil || first != EvidenceApplied {
			t.Fatalf("reconciliation capture disposition=%q err=%v", first, err)
		}
		if err := ApplyCapturedObservation(context.Background(), journey.expected, capture, journey.fulfiller); err != nil {
			t.Fatal(err)
		}
		second, err := journey.reducer.Apply(capture)
		if err != nil || second != EvidenceDuplicate {
			t.Fatalf("duplicate reconciliation evidence disposition=%q err=%v", second, err)
		}
		if len(journey.fulfiller.captures) != 1 {
			t.Fatalf("duplicate evidence fulfilled %d times", len(journey.fulfiller.captures))
		}
	})
}

func TestFakeProvidersPlanLateCaptureAfterCancellationAndExpiry(t *testing.T) {
	forEachFakeProviderPurpose(t, func(t *testing.T, adapter *topologyFakeAdapter, purpose Purpose) {
		for _, terminal := range []PaymentOutcome{OutcomeCancelled, OutcomeExpired} {
			t.Run(string(terminal), func(t *testing.T) {
				fresh := cloneTopologyAdapter(adapter)
				journey := newFakeProviderJourney(t, fresh, purpose)
				reducer, err := RestoreEvidenceReducer(journey.expected, PaymentEvidenceState{
					Outcome: terminal, TerminalProviderTime: journey.now,
				})
				if err != nil {
					t.Fatal(err)
				}
				capture, err := fresh.FetchPayment(context.Background(), FetchRequest{ObjectReference: journey.object.ObjectReference})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := reducer.Apply(capture); err != nil {
					t.Fatal(err)
				}
				plan, err := PlanLateCaptureRefund(uuid.New(), journey.expected, reducer.State(), fresh.Capabilities())
				if err != nil {
					t.Fatal(err)
				}
				if plan.RefundMode != LateCaptureAutomaticRefund || plan.RefundRequest == nil ||
					plan.ReopenResource || plan.FulfilPaidPurpose {
					t.Fatalf("unsafe late-capture plan: %+v", plan)
				}
				if len(journey.fulfiller.captures) != 0 {
					t.Fatal("late capture fulfilled a terminal paid resource")
				}
			})
		}
	})
}

type fakeProviderJourney struct {
	now       time.Time
	adapter   *topologyFakeAdapter
	request   ProviderObjectRequest
	object    ProviderObject
	expected  PaymentExpectation
	reducer   *EvidenceReducer
	fulfiller *genericCaptureRecorder
}

func newFakeProviderJourney(t *testing.T, adapter *topologyFakeAdapter, purpose Purpose) fakeProviderJourney {
	t.Helper()
	now := adapterTestTime
	request := validProviderObjectRequest()
	request.Purpose = purpose
	request.OperationReference = string(purpose) + "-" + uuid.NewString()
	object, err := adapter.CreateOrRecover(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	expected := PaymentExpectation{
		Purpose: purpose, Identity: adapter.Identity(), Money: request.Money,
		ObjectReference: object.ObjectReference,
	}
	reducer, err := NewEvidenceReducer(expected)
	if err != nil {
		t.Fatal(err)
	}
	return fakeProviderJourney{
		now: now, adapter: adapter, request: request, object: object,
		expected: expected, reducer: reducer, fulfiller: &genericCaptureRecorder{},
	}
}

func forEachFakeProviderPurpose(t *testing.T, run func(*testing.T, *topologyFakeAdapter, Purpose)) {
	t.Helper()
	for _, factory := range []func() *topologyFakeAdapter{
		func() *topologyFakeAdapter {
			return newTopologyFakeAdapter("alpha_fake", "merchant_alpha", "ord_test_", "pay_test_", "evt_test_", false)
		},
		func() *topologyFakeAdapter {
			return newTopologyFakeAdapter("reverse_fake", "merchant_reverse", "PSP::", "900000", "notification::", true)
		},
	} {
		adapter := factory()
		for _, purpose := range []Purpose{PurposeSubscriptionTransition, PurposeCreditPackPurchase} {
			t.Run(adapter.Identity().Provider+"/"+string(purpose), func(t *testing.T) {
				run(t, cloneTopologyAdapter(adapter), purpose)
			})
		}
	}
}

func cloneTopologyAdapter(adapter *topologyFakeAdapter) *topologyFakeAdapter {
	return newTopologyFakeAdapter(
		adapter.identity.Provider, adapter.identity.MerchantAccount,
		adapter.objectPrefix, adapter.paymentPrefix, adapter.eventPrefix, adapter.reverseEvents,
	)
}
