package checkout_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tociva/billmesh/internal/checkout"
	"github.com/tociva/billmesh/internal/providers/stripe"
)

func TestStripeCompletesBothPaidPurposesThroughOneProviderNeutralConsumerFlow(t *testing.T) {
	now := time.Date(2026, time.December, 3, 12, 0, 0, 0, time.UTC)
	var referenceTrace []string
	for _, purpose := range []checkout.Purpose{
		checkout.PurposeSubscriptionTransition,
		checkout.PurposeCreditPackPurchase,
	} {
		t.Run(string(purpose), func(t *testing.T) {
			trace := runStripeReadinessJourney(t, purpose, now)
			if referenceTrace == nil {
				referenceTrace = trace
				return
			}
			if strings.Join(trace, "\x00") != strings.Join(referenceTrace, "\x00") {
				t.Fatalf("consumer flow branched by paid purpose or provider: first=%v current=%v", referenceTrace, trace)
			}
		})
	}
}

func runStripeReadinessJourney(t *testing.T, purpose checkout.Purpose, now time.Time) []string {
	t.Helper()
	providerObject := "pi_" + string(purpose)
	provider := newStripeJourneyProvider(t, providerObject, now)
	defer provider.Close()
	adapter := stripe.New(stripe.Config{
		Enabled: true, Environment: "test", BaseURL: provider.URL,
		SecretKey: "sk_test_billmesh", PublishableKey: "pk_test_billmesh", WebhookSecret: "whsec_billmesh",
		AccountID: "acct_billmesh", APIVersion: "2024-06-20",
	}, provider.Client())

	request := checkout.ProviderObjectRequest{
		SessionID: uuid.New(), PaymentID: uuid.New(), AccountID: uuid.New(), ProductID: uuid.New(), SubjectID: uuid.New(),
		Purpose: purpose, Money: checkout.Money{AmountMinor: 500, Currency: "INR"},
		OperationReference: "stripe-readiness-" + string(purpose),
	}
	object, err := adapter.CreateOrRecover(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := checkout.NewRegistry(adapter)
	if err != nil {
		t.Fatal(err)
	}
	expected := checkout.PaymentExpectation{
		Purpose: purpose, Identity: adapter.Identity(), Money: request.Money, ObjectReference: object.ObjectReference,
	}
	reducer, err := checkout.NewEvidenceReducer(expected)
	if err != nil {
		t.Fatal(err)
	}
	fulfiller := &stripeCaptureRecorder{}

	resourceID := uuid.New()
	successURL := "https://app.example/billing/return?billmesh_resource_id=" + resourceID.String()
	cancelURL := "https://app.example/billing/cancel?billmesh_resource_id=" + resourceID.String()
	hosted := checkout.NewHostedCheckout(
		"https://checkout.billme.sh/session/opaque-token", now.Add(15*time.Minute), successURL, cancelURL,
	)
	created := checkout.Resource{Status: checkout.StatusRequiresPayment, Revision: 1, Checkout: &hosted}
	consumer := &providerNeutralConsumer{}
	polls := 0

	trace, err := consumer.CreateRedirectReturnAndPoll(
		now,
		providerNeutralPayable{Kind: string(purpose), ID: resourceID, Resource: created},
		func(target string) (string, error) {
			if target != hosted.URL {
				return "", fmt.Errorf("consumer navigated to an unexpected checkout URL")
			}
			launch, err := checkout.PrepareHostedLaunch(context.Background(), registry, checkout.HostedLaunchSession{
				SessionID: request.SessionID, State: "open", ExpiresAt: hosted.ExpiresAt,
				Identity: adapter.Identity(), ObjectReference: object.ObjectReference,
			}, now)
			if err != nil {
				return "", err
			}
			if launch.Mode == "" || launch.Payload == nil {
				return "", fmt.Errorf("hosted application received no launch data")
			}
			// Returning through the browser supplies no authoritative payment
			// evidence. The first application poll must still be non-final.
			return successURL, nil
		},
		func() (checkout.Resource, error) {
			polls++
			if polls == 1 {
				return checkout.Resource{Status: checkout.StatusProcessing, Revision: 2}, nil
			}
			observation, err := parseStripeJourneyCapture(adapter, providerObject, now)
			if err != nil {
				return checkout.Resource{}, err
			}
			disposition, err := reducer.Apply(observation)
			if err != nil || disposition != checkout.EvidenceApplied {
				return checkout.Resource{}, fmt.Errorf("authoritative Stripe evidence disposition=%q: %w", disposition, err)
			}
			if err := checkout.ApplyCapturedObservation(context.Background(), expected, observation, fulfiller); err != nil {
				return checkout.Resource{}, err
			}
			return checkout.Resource{Status: checkout.StatusCompleted, Revision: 3}, nil
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if polls != 2 || reducer.State().Outcome != checkout.OutcomeCaptured || len(fulfiller.captures) != 1 ||
		fulfiller.captures[0].Purpose != purpose {
		t.Fatalf("journey did not fulfil exactly once: polls=%d state=%+v captures=%+v", polls, reducer.State(), fulfiller.captures)
	}
	assertProviderNeutralJourneySurface(t, created, trace, providerObject)
	return trace
}

type providerNeutralPayable struct {
	Kind     string
	ID       uuid.UUID
	Resource checkout.Resource
}

// providerNeutralConsumer is deliberately provider-blind. Its inputs are the
// common payable resource, navigation callback, and polling callback only.
type providerNeutralConsumer struct{}

func (*providerNeutralConsumer) CreateRedirectReturnAndPoll(
	now time.Time,
	payable providerNeutralPayable,
	navigate func(string) (string, error),
	poll func() (checkout.Resource, error),
) ([]string, error) {
	if strings.TrimSpace(payable.Kind) == "" || payable.ID == uuid.Nil {
		return nil, fmt.Errorf("consumer requires a Billmesh payable handle")
	}
	if err := payable.Resource.Validate(now); err != nil {
		return nil, err
	}
	if payable.Resource.Checkout == nil || payable.Resource.Checkout.Presentation != checkout.PresentationRedirect {
		return nil, fmt.Errorf("consumer requires the hosted redirect contract")
	}
	trace := []string{"create", "redirect"}
	returnURL, err := navigate(payable.Resource.Checkout.URL)
	if err != nil {
		return nil, err
	}
	if returnURL != payable.Resource.Checkout.SuccessURL && returnURL != payable.Resource.Checkout.CancelURL {
		return nil, fmt.Errorf("consumer returned through an unregistered application URL")
	}
	trace = append(trace, "return")
	for range checkout.PollDelays {
		resource, err := poll()
		if err != nil {
			return nil, err
		}
		if err := resource.Validate(now); err != nil {
			return nil, err
		}
		trace = append(trace, "poll:"+string(resource.Status))
		if resource.Status.Final() {
			return trace, nil
		}
	}
	return trace, fmt.Errorf("consumer foreground polling budget was exhausted")
}

type stripeCaptureRecorder struct {
	captures []checkout.VerifiedCapture
}

func (r *stripeCaptureRecorder) FulfillCapture(_ context.Context, capture checkout.VerifiedCapture) error {
	r.captures = append(r.captures, capture)
	return nil
}

func newStripeJourneyProvider(t *testing.T, providerObject string, now time.Time) *httptest.Server {
	t.Helper()
	var metadata map[string]string
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk_test_billmesh" {
			t.Fatalf("Stripe request omitted adapter-owned authentication")
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/payment_intents":
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			metadata = make(map[string]string)
			for key, values := range r.Form {
				if strings.HasPrefix(key, "metadata[") && strings.HasSuffix(key, "]") && len(values) == 1 {
					metadata[strings.TrimSuffix(strings.TrimPrefix(key, "metadata["), "]")] = values[0]
				}
			}
			writeStripeJourneyJSON(w, stripeJourneyIntent(providerObject, "requires_payment_method", metadata, now))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/payment_intents/"+providerObject:
			writeStripeJourneyJSON(w, stripeJourneyIntent(providerObject, "requires_payment_method", metadata, now))
		default:
			http.NotFound(w, r)
		}
	}))
}

func stripeJourneyIntent(id, status string, metadata map[string]string, now time.Time) map[string]any {
	value := map[string]any{
		"id": id, "object": "payment_intent", "amount": 500, "amount_received": 0,
		"currency": "inr", "status": status, "created": now.Unix(),
		"client_secret": id + "_secret_private", "metadata": metadata,
	}
	if status == "succeeded" {
		value["amount_received"] = 500
	}
	return value
}

func parseStripeJourneyCapture(adapter *stripe.Adapter, providerObject string, now time.Time) (checkout.ProviderObservation, error) {
	raw, err := json.Marshal(map[string]any{
		"id":     "evt_" + providerObject,
		"object": "event", "type": "payment_intent.succeeded", "account": "acct_billmesh", "created": now.Add(time.Second).Unix(),
		"data": map[string]any{"object": stripeJourneyIntent(providerObject, "succeeded", nil, now.Add(time.Second))},
	})
	if err != nil {
		return checkout.ProviderObservation{}, err
	}
	mac := hmac.New(sha256.New, []byte("whsec_billmesh"))
	_, _ = fmt.Fprintf(mac, "%d.", now.Unix())
	_, _ = mac.Write(raw)
	signature := fmt.Sprintf("t=%d,v1=%s", now.Unix(), hex.EncodeToString(mac.Sum(nil)))
	return adapter.ParseAndVerifyWebhook(context.Background(), checkout.WebhookRequest{
		Headers: map[string][]string{"Stripe-Signature": {signature}}, Body: raw, ReceivedAt: now,
	})
}

func assertProviderNeutralJourneySurface(t *testing.T, created checkout.Resource, trace []string, providerObject string) {
	t.Helper()
	raw, err := json.Marshal(created)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"stripe", "provider", "payment_intent", "client_secret", "publishable_key", providerObject} {
		if strings.Contains(strings.ToLower(string(raw)), strings.ToLower(forbidden)) {
			t.Fatalf("consumer resource leaked %q: %s", forbidden, raw)
		}
	}
	want := []string{"create", "redirect", "return", "poll:processing", "poll:completed"}
	if strings.Join(trace, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("consumer trace=%v want=%v", trace, want)
	}
}

func writeStripeJourneyJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
