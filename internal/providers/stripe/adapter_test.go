package stripe

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tociva/billmesh/internal/checkout"
)

var contractTime = time.Date(2026, time.December, 3, 12, 0, 0, 0, time.UTC)

func TestAdapterConformsToProviderNeutralContract(t *testing.T) {
	request := validObjectRequest()
	metadata := objectMetadata(request, "test")
	var mutex sync.Mutex
	var idempotencyKeys []string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk_test_billmesh" || r.Header.Get("Stripe-Version") != "2024-06-20" {
			t.Fatalf("provider authentication/version headers were not owned by the adapter")
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/payment_intents":
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			mutex.Lock()
			idempotencyKeys = append(idempotencyKeys, r.Header.Get("Idempotency-Key"))
			mutex.Unlock()
			if r.Form.Get("amount") != "500" || r.Form.Get("currency") != "inr" || r.Form.Get("automatic_payment_methods[enabled]") != "true" {
				t.Fatalf("PaymentIntent request = %v", r.Form)
			}
			for key, value := range metadata {
				if r.Form.Get("metadata["+key+"]") != value {
					t.Fatalf("metadata %s was not preserved", key)
				}
			}
			writeJSON(w, validIntent("requires_payment_method", metadata))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/payment_intents/pi_billmesh":
			writeJSON(w, validIntent("requires_payment_method", metadata))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/payment_intents/pi_billmesh/cancel":
			intent := validIntent("canceled", metadata)
			intent.CancellationReason = "requested_by_customer"
			writeJSON(w, intent)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/refunds":
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			if r.Form.Get("payment_intent") != "pi_billmesh" || r.Form.Get("amount") != "500" ||
				r.Form.Get("metadata[billmesh_idempotency_reference]") != "refund-1" {
				t.Fatalf("refund request = %v", r.Form)
			}
			writeJSON(w, refund{ID: "re_billmesh", Object: "refund", PaymentIntent: "pi_billmesh", Amount: 500, Currency: "inr", Status: "succeeded", Created: contractTime.Unix()})
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()

	adapter := testAdapter(provider.URL, provider.Client())
	if err := adapter.Identity().Validate(); err != nil {
		t.Fatal(err)
	}
	if err := adapter.Capabilities().Validate(); err != nil {
		t.Fatal(err)
	}
	if readiness := adapter.Readiness(context.Background()); !readiness.Healthy || readiness.Validate() != nil {
		t.Fatalf("readiness = %+v", readiness)
	}

	created, err := adapter.CreateOrRecover(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	recovered, err := adapter.CreateOrRecover(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if created != recovered || created.ObjectReference != "pi_billmesh" || created.Outcome != checkout.OutcomeCreated {
		t.Fatalf("idempotent objects = %+v and %+v", created, recovered)
	}
	mutex.Lock()
	keys := append([]string(nil), idempotencyKeys...)
	mutex.Unlock()
	if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] || keys[0] != created.IdempotencyReference {
		t.Fatalf("idempotency keys = %v", keys)
	}

	launch, err := adapter.PrepareLaunch(context.Background(), checkout.LaunchRequest{SessionID: request.SessionID, ObjectReference: created.ObjectReference})
	if err != nil || launch.Mode != "stripe_elements" || launch.Payload["publishable_key"] != "pk_test_billmesh" ||
		launch.Payload["client_secret"] != "pi_billmesh_secret_private" || launch.Payload["sdk_url"] != stripeJSURL {
		t.Fatalf("launch = %+v err=%v", launch, err)
	}
	fetched, err := adapter.FetchPayment(context.Background(), checkout.FetchRequest{ObjectReference: created.ObjectReference})
	if err != nil || fetched.Outcome != checkout.OutcomeCreated || fetched.Verification != checkout.VerificationProviderFetch {
		t.Fatalf("fetch = %+v err=%v", fetched, err)
	}
	if err := fetched.Validate(adapter.Identity(), request.Money); err != nil {
		t.Fatal(err)
	}
	cancelled, err := adapter.Cancel(context.Background(), checkout.CancelRequest{ObjectReference: created.ObjectReference, IdempotencyReference: "cancel-1"})
	if err != nil || cancelled.Outcome != checkout.OutcomeCancelled {
		t.Fatalf("cancel = %+v err=%v", cancelled, err)
	}
	refunded, err := adapter.Refund(context.Background(), checkout.RefundRequest{PaymentReference: "pi_billmesh", Money: request.Money, IdempotencyReference: "refund-1"})
	if err != nil || refunded.Outcome != checkout.OutcomeRefunded {
		t.Fatalf("refund = %+v err=%v", refunded, err)
	}
}

func TestPaymentIntentLifecycleMapsToCommonOutcomes(t *testing.T) {
	tests := []struct {
		status  string
		failed  bool
		outcome checkout.PaymentOutcome
	}{
		{status: "requires_payment_method", outcome: checkout.OutcomeCreated},
		{status: "requires_payment_method", failed: true, outcome: checkout.OutcomeFailed},
		{status: "requires_confirmation", outcome: checkout.OutcomePending},
		{status: "requires_action", outcome: checkout.OutcomePending},
		{status: "processing", outcome: checkout.OutcomePending},
		{status: "requires_capture", outcome: checkout.OutcomeAuthorized},
		{status: "succeeded", outcome: checkout.OutcomeCaptured},
		{status: "canceled", outcome: checkout.OutcomeCancelled},
		{status: "provider_future_state", outcome: checkout.OutcomeUnknown},
	}
	for _, test := range tests {
		name := test.status
		if test.failed {
			name += "_after_failure"
		}
		t.Run(name, func(t *testing.T) {
			intent := paymentIntent{Status: test.status}
			if test.failed {
				intent.LastPaymentError = json.RawMessage(`{"code":"card_declined"}`)
			}
			if got := mapPaymentIntentStatus(intent); got != test.outcome {
				t.Fatalf("outcome = %q, want %q", got, test.outcome)
			}
		})
	}
}

func TestSignedPaymentIntentEventsMapToCommonOutcomes(t *testing.T) {
	adapter := testAdapter("https://provider.invalid", http.DefaultClient)
	tests := []struct {
		eventType string
		status    string
		failed    bool
		outcome   checkout.PaymentOutcome
	}{
		{eventType: "payment_intent.created", status: "requires_payment_method", outcome: checkout.OutcomeCreated},
		{eventType: "payment_intent.requires_action", status: "requires_action", outcome: checkout.OutcomePending},
		{eventType: "payment_intent.processing", status: "processing", outcome: checkout.OutcomePending},
		{eventType: "payment_intent.amount_capturable_updated", status: "requires_capture", outcome: checkout.OutcomeAuthorized},
		{eventType: "payment_intent.succeeded", status: "succeeded", outcome: checkout.OutcomeCaptured},
		{eventType: "payment_intent.payment_failed", status: "requires_payment_method", failed: true, outcome: checkout.OutcomeFailed},
		{eventType: "payment_intent.canceled", status: "canceled", outcome: checkout.OutcomeCancelled},
	}
	for index, test := range tests {
		t.Run(test.eventType, func(t *testing.T) {
			intent := validIntent(test.status, map[string]string{"billmesh_payment_id": uuid.NewString()})
			if test.failed {
				intent.LastPaymentError = json.RawMessage(`{"code":"card_declined"}`)
			}
			raw := eventBody(fmt.Sprintf("evt_%d", index), test.eventType, intent)
			observation, err := adapter.ParseAndVerifyWebhook(context.Background(), checkout.WebhookRequest{
				Headers: map[string][]string{"Stripe-Signature": {signatureHeader(raw, contractTime, "whsec_billmesh")}},
				Body:    raw, ReceivedAt: contractTime,
			})
			if err != nil {
				t.Fatal(err)
			}
			if !observation.Supported || observation.Outcome != test.outcome || observation.ProviderEventType != test.eventType ||
				observation.Verification != checkout.VerificationWebhookSignature {
				t.Fatalf("observation = %+v", observation)
			}
			if err := observation.Validate(adapter.Identity(), checkout.Money{AmountMinor: 500, Currency: "INR"}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSignedRefundEventsMapToCommonOutcomes(t *testing.T) {
	adapter := testAdapter("https://provider.invalid", http.DefaultClient)
	tests := []struct {
		eventType string
		status    string
		outcome   checkout.PaymentOutcome
	}{
		{eventType: "refund.created", status: "pending", outcome: checkout.OutcomePending},
		{eventType: "refund.updated", status: "succeeded", outcome: checkout.OutcomeRefunded},
		{eventType: "refund.failed", status: "failed", outcome: checkout.OutcomeFailed},
	}
	for index, test := range tests {
		t.Run(test.eventType, func(t *testing.T) {
			value := refund{
				ID: fmt.Sprintf("re_%d", index), Object: "refund", PaymentIntent: "pi_billmesh",
				Amount: 500, Currency: "inr", Status: test.status, Created: contractTime.Unix(),
			}
			raw := eventBody(fmt.Sprintf("evt_refund_%d", index), test.eventType, value)
			observation, err := adapter.ParseAndVerifyWebhook(context.Background(), checkout.WebhookRequest{
				Headers: map[string][]string{"Stripe-Signature": {signatureHeader(raw, contractTime, "whsec_billmesh")}},
				Body:    raw, ReceivedAt: contractTime,
			})
			if err != nil {
				t.Fatal(err)
			}
			if !observation.Supported || observation.Outcome != test.outcome || observation.PaymentReference != "pi_billmesh" ||
				observation.RefundReference != value.ID || observation.Verification != checkout.VerificationWebhookSignature {
				t.Fatalf("observation = %+v", observation)
			}
			if err := observation.Validate(adapter.Identity(), checkout.Money{AmountMinor: 500, Currency: "INR"}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWebhookRejectsChangedStaleAndDuplicateSignatures(t *testing.T) {
	adapter := testAdapter("https://provider.invalid", http.DefaultClient)
	raw := eventBody("evt_valid", "payment_intent.succeeded", validIntent("succeeded", nil))
	valid := signatureHeader(raw, contractTime, "whsec_billmesh")
	tests := []struct {
		name     string
		body     []byte
		headers  map[string][]string
		received time.Time
	}{
		{name: "changed body", body: append(append([]byte(nil), raw...), ' '), headers: map[string][]string{"Stripe-Signature": {valid}}, received: contractTime},
		{name: "stale timestamp", body: raw, headers: map[string][]string{"Stripe-Signature": {valid}}, received: contractTime.Add(6 * time.Minute)},
		{name: "duplicate header", body: raw, headers: map[string][]string{"Stripe-Signature": {valid, valid}}, received: contractTime},
		{name: "wrong secret", body: raw, headers: map[string][]string{"Stripe-Signature": {signatureHeader(raw, contractTime, "wrong")}}, received: contractTime},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := adapter.ParseAndVerifyWebhook(context.Background(), checkout.WebhookRequest{Headers: test.headers, Body: test.body, ReceivedAt: test.received}); !isFailure(err, checkout.ProviderFailureInvalidWebhook) {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestConsumerCheckoutContractContainsNoStripeFields(t *testing.T) {
	value, err := json.Marshal(checkout.NewHostedCheckout(
		"https://checkout.billme.sh/session/opaque", contractTime.Add(time.Hour),
		"https://app.example/success", "https://app.example/cancel",
	))
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"stripe", "payment_intent", "client_secret", "publishable_key", "pk_test_billmesh"} {
		if strings.Contains(strings.ToLower(string(value)), forbidden) {
			t.Fatalf("consumer checkout leaked %q: %s", forbidden, value)
		}
	}
}

func validObjectRequest() checkout.ProviderObjectRequest {
	return checkout.ProviderObjectRequest{
		SessionID: uuid.New(), PaymentID: uuid.New(), AccountID: uuid.New(), ProductID: uuid.New(), SubjectID: uuid.New(),
		Purpose: checkout.PurposeSubscriptionTransition, Money: checkout.Money{AmountMinor: 500, Currency: "INR"},
		OperationReference: "stripe-contract-operation",
	}
}

func testAdapter(baseURL string, client *http.Client) *Adapter {
	return New(Config{
		Enabled: true, Environment: "test", BaseURL: baseURL,
		SecretKey: "sk_test_billmesh", PublishableKey: "pk_test_billmesh", WebhookSecret: "whsec_billmesh",
		AccountID: "acct_billmesh", APIVersion: "2024-06-20",
	}, client)
}

func validIntent(status string, metadata map[string]string) paymentIntent {
	intent := paymentIntent{
		ID: "pi_billmesh", Object: "payment_intent", Amount: 500, Currency: "inr", Status: status,
		Created: contractTime.Unix(), ClientSecret: "pi_billmesh_secret_private", LatestCharge: "ch_billmesh", Metadata: metadata,
	}
	if status == "succeeded" {
		intent.AmountReceived = intent.Amount
	}
	return intent
}

func eventBody(id, eventType string, object any) []byte {
	raw, err := json.Marshal(map[string]any{
		"id": id, "object": "event", "type": eventType, "account": "acct_billmesh", "created": contractTime.Unix(),
		"data": map[string]any{"object": object},
	})
	if err != nil {
		panic(err)
	}
	return raw
}

func signatureHeader(raw []byte, timestamp time.Time, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = fmt.Fprintf(mac, "%d.", timestamp.Unix())
	_, _ = mac.Write(raw)
	return fmt.Sprintf("t=%d,v1=%s", timestamp.Unix(), hex.EncodeToString(mac.Sum(nil)))
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func isFailure(err error, code checkout.ProviderFailure) bool {
	var adapterError *checkout.AdapterError
	return errors.As(err, &adapterError) && adapterError.Code() == code
}
