package razorpay

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tociva/billmesh/internal/checkout"
)

var adapterTestTime = time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)

func TestOrderCreationUsesApprovedContractAndHostedLaunchStaysInternal(t *testing.T) {
	request := validObjectRequest()
	var received orderRequest
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/orders" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		key, secret, ok := r.BasicAuth()
		if !ok || key != "rzp_test_billmesh" || secret != "provider-secret" {
			t.Fatalf("unexpected provider credentials")
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Fatal(err)
		}
		writeTestJSON(w, order{
			ID: "order_billmesh", Entity: "order", Amount: received.Amount, AmountDue: received.Amount,
			Currency: received.Currency, Receipt: received.Receipt, Status: "created", Notes: received.Notes,
			CreatedAt: adapterTestTime.Unix(),
		})
	}))
	defer provider.Close()

	adapter := testAdapter(provider.URL, provider.Client())
	created, err := adapter.CreateOrRecover(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if created.ObjectReference != "order_billmesh" || created.IdempotencyReference != Receipt("test", request.OperationReference) {
		t.Fatalf("provider object = %+v", created)
	}
	if received.Amount != request.Money.AmountMinor || received.Currency != "INR" || received.Receipt != created.IdempotencyReference {
		t.Fatalf("order request = %+v", received)
	}
	for key, want := range map[string]string{
		"billmesh_session_id": request.SessionID.String(), "billmesh_payment_id": request.PaymentID.String(),
		"billmesh_account_id": request.AccountID.String(), "billmesh_product_id": request.ProductID.String(),
		"billmesh_subject_id": request.SubjectID.String(), "billmesh_purpose": string(request.Purpose),
		"billmesh_environment": "test", "billmesh_operation_ref": request.OperationReference,
	} {
		if received.Notes[key] != want {
			t.Fatalf("order note %s = %q, want %q", key, received.Notes[key], want)
		}
	}

	launch, err := adapter.PrepareLaunch(context.Background(), checkout.LaunchRequest{
		SessionID: request.SessionID, ObjectReference: created.ObjectReference,
		Presentation: checkout.LaunchPresentation{
			DisplayName: "Daybook", LogoURL: "https://assets.example/daybook.svg",
			AccentColor: "#3157D5", Description: "Professional plan",
		},
	})
	if err != nil || launch.Mode != "razorpay_sdk" || launch.Payload["key"] != "rzp_test_billmesh" || launch.Payload["order_id"] != "order_billmesh" {
		t.Fatalf("launch = %+v err=%v", launch, err)
	}
	if launch.Payload["name"] != "Daybook" || launch.Payload["image"] != "https://assets.example/daybook.svg" ||
		launch.Payload["description"] != "Professional plan" || launch.Payload["theme"].(map[string]any)["color"] != "#3157D5" {
		t.Fatalf("launch presentation = %+v", launch.Payload)
	}
	consumer, err := json.Marshal(checkout.NewHostedCheckout(
		"https://checkout.billme.sh/session/opaque", adapterTestTime.Add(time.Hour),
		"https://app.example/success", "https://app.example/cancel",
	))
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"razorpay", "rzp_test_billmesh", "order_billmesh", "payload"} {
		if strings.Contains(string(consumer), private) {
			t.Fatalf("consumer contract leaked %q: %s", private, consumer)
		}
	}
}

func TestCreateRecoversCommittedOrderAfterAmbiguousTimeout(t *testing.T) {
	request := validObjectRequest()
	expected := orderExpectation{request: request, receipt: Receipt("test", request.OperationReference), createdAt: adapterTestTime}
	var mutex sync.Mutex
	var committed *order
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			mutex.Lock()
			alreadyCommitted := committed != nil
			mutex.Unlock()
			if alreadyCommitted {
				http.Error(w, "duplicate", http.StatusConflict)
				return
			}
			time.Sleep(25 * time.Millisecond)
			created := validOrder(expected)
			created.ID = "order_recovered"
			mutex.Lock()
			committed = &created
			mutex.Unlock()
			writeTestJSON(w, created)
		case http.MethodGet:
			mutex.Lock()
			items := []order{}
			if committed != nil {
				items = append(items, *committed)
			}
			mutex.Unlock()
			writeTestJSON(w, map[string]any{"entity": "collection", "count": len(items), "items": items})
		}
	}))
	defer provider.Close()

	client := provider.Client()
	client.Timeout = 10 * time.Millisecond
	adapter := testAdapter(provider.URL, client)
	created, err := adapter.CreateOrRecover(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if created.ObjectReference != "order_recovered" {
		t.Fatalf("recovered object = %+v", created)
	}
}

func TestWebhookVerificationAndStateMapping(t *testing.T) {
	adapter := testAdapter("https://provider.invalid", http.DefaultClient)
	tests := []struct {
		name    string
		body    string
		outcome checkout.PaymentOutcome
		object  string
		payment string
		refund  string
	}{
		{name: "authorized", outcome: checkout.OutcomeAuthorized, object: "order_0", payment: "pay_0", body: `{"entity":"event","account_id":"acc_billmesh","event":"payment.authorized","payload":{"payment":{"entity":{"id":"pay_0","entity":"payment","order_id":"order_0","status":"authorized","amount":500,"currency":"INR"}}}}`},
		{name: "captured", outcome: checkout.OutcomeCaptured, object: "order_1", payment: "pay_1", body: `{"entity":"event","account_id":"acc_billmesh","event":"payment.captured","payload":{"payment":{"entity":{"id":"pay_1","entity":"payment","order_id":"order_1","status":"captured","amount":500,"currency":"INR"}}},"created_at":1796040000}`},
		{name: "failed", outcome: checkout.OutcomeFailed, object: "order_2", payment: "pay_2", body: `{"entity":"event","account_id":"acc_billmesh","event":"payment.failed","payload":{"payment":{"entity":{"id":"pay_2","entity":"payment","order_id":"order_2","status":"failed","amount":500,"currency":"INR"}}}}`},
		{name: "order paid", outcome: checkout.OutcomeCaptured, object: "order_3", payment: "pay_3", body: `{"entity":"event","account_id":"acc_billmesh","event":"order.paid","payload":{"payment":{"entity":{"id":"pay_3","entity":"payment","order_id":"order_3","status":"captured","amount":500,"currency":"INR"}},"order":{"entity":{"id":"order_3","entity":"order","status":"paid","amount":500,"currency":"INR"}}}}`},
		{name: "refund", outcome: checkout.OutcomeRefunded, payment: "pay_4", refund: "rfnd_4", body: `{"entity":"event","account_id":"acc_billmesh","event":"refund.processed","payload":{"refund":{"entity":{"id":"rfnd_4","entity":"refund","payment_id":"pay_4","status":"processed","amount":500,"currency":"INR"}}}}`},
	}
	for index, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			raw := []byte(test.body)
			observation, err := adapter.ParseAndVerifyWebhook(context.Background(), checkout.WebhookRequest{
				Headers: map[string][]string{
					"X-Razorpay-Event-Id":  {"evt_" + string(rune('a'+index))},
					"X-Razorpay-Signature": {testSignature(raw, "webhook-secret")},
				}, Body: raw, ReceivedAt: adapterTestTime,
			})
			if err != nil {
				t.Fatal(err)
			}
			if observation.Outcome != test.outcome || observation.ObjectReference != test.object ||
				observation.PaymentReference != test.payment || observation.RefundReference != test.refund ||
				observation.Verification != checkout.VerificationWebhookSignature {
				t.Fatalf("observation = %+v", observation)
			}
		})
	}
}

func TestWebhookRejectsChangedRawBodyMerchantMismatchAndDuplicateHeaders(t *testing.T) {
	adapter := testAdapter("https://provider.invalid", http.DefaultClient)
	raw := []byte(`{"entity":"event","account_id":"acc_billmesh","event":"payment.captured","payload":{"payment":{"entity":{"id":"pay_1","entity":"payment","order_id":"order_1","status":"captured","amount":500,"currency":"INR"}}}}`)
	signature := testSignature(raw, "webhook-secret")
	validHeaders := map[string][]string{"X-Razorpay-Event-Id": {"evt_1"}, "X-Razorpay-Signature": {signature}}

	changed := append([]byte(nil), raw...)
	changed = append(changed, ' ')
	if _, err := adapter.ParseAndVerifyWebhook(context.Background(), checkout.WebhookRequest{Headers: validHeaders, Body: changed, ReceivedAt: adapterTestTime}); !isFailure(err, checkout.ProviderFailureInvalidWebhook) {
		t.Fatalf("changed body error = %v", err)
	}
	wrongMerchant := bytes.Replace(raw, []byte("acc_billmesh"), []byte("acc_attacker"), 1)
	wrongHeaders := map[string][]string{"X-Razorpay-Event-Id": {"evt_2"}, "X-Razorpay-Signature": {testSignature(wrongMerchant, "webhook-secret")}}
	if _, err := adapter.ParseAndVerifyWebhook(context.Background(), checkout.WebhookRequest{Headers: wrongHeaders, Body: wrongMerchant, ReceivedAt: adapterTestTime}); !isFailure(err, checkout.ProviderFailureInvalidWebhook) {
		t.Fatalf("merchant error = %v", err)
	}
	duplicate := map[string][]string{"X-Razorpay-Event-Id": {"evt_3"}, "X-Razorpay-Signature": {signature, signature}}
	if _, err := adapter.ParseAndVerifyWebhook(context.Background(), checkout.WebhookRequest{Headers: duplicate, Body: raw, ReceivedAt: adapterTestTime}); !isFailure(err, checkout.ProviderFailureInvalidWebhook) {
		t.Fatalf("duplicate header error = %v", err)
	}
}

func TestWebhookRequiresConfiguredMerchantIdentity(t *testing.T) {
	adapter := New(Config{WebhookSecret: "webhook-secret", Environment: "test"}, nil)
	raw := []byte(`{"entity":"event","account_id":"acc_untrusted","event":"invoice.paid","payload":{}}`)
	_, err := adapter.ParseAndVerifyWebhook(context.Background(), checkout.WebhookRequest{
		Headers: map[string][]string{
			"X-Razorpay-Event-Id":  {"evt_missing_merchant"},
			"X-Razorpay-Signature": {testSignature(raw, "webhook-secret")},
		},
		Body: raw, ReceivedAt: adapterTestTime,
	})
	if !isFailure(err, checkout.ProviderFailureDisabled) || adapter.WebhookConfigured() {
		t.Fatalf("unscoped webhook configuration was accepted: %v", err)
	}
}

func TestFetchAndRefundProduceNormalizedEvidence(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/orders/order_1/payments":
			writeTestJSON(w, map[string]any{"entity": "collection", "count": 2, "items": []providerPayment{
				{ID: "pay_failed", Entity: "payment", OrderID: "order_1", Status: "failed", Amount: 500, Currency: "INR"},
				{ID: "pay_captured", Entity: "payment", OrderID: "order_1", Status: "captured", Amount: 500, Currency: "INR"},
			}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/payments/pay_captured/refund":
			var body struct {
				Amount int64             `json:"amount"`
				Notes  map[string]string `json:"notes"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body.Amount != 500 || body.Notes["billmesh_idempotency_reference"] != "refund-operation" {
				t.Fatalf("refund body = %+v", body)
			}
			writeTestJSON(w, refundResponse{ID: "rfnd_1", Entity: "refund", PaymentID: "pay_captured", Status: "processed", Amount: 500, Currency: "INR", CreatedAt: adapterTestTime.Unix()})
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()
	adapter := testAdapter(provider.URL, provider.Client())

	fetched, err := adapter.FetchPayment(context.Background(), checkout.FetchRequest{ObjectReference: "order_1"})
	if err != nil || fetched.Outcome != checkout.OutcomeCaptured || fetched.PaymentReference != "pay_captured" || fetched.Verification != checkout.VerificationProviderFetch {
		t.Fatalf("fetched = %+v err=%v", fetched, err)
	}
	refunded, err := adapter.Refund(context.Background(), checkout.RefundRequest{
		PaymentReference: "pay_captured", Money: checkout.Money{AmountMinor: 500, Currency: "INR"}, IdempotencyReference: "refund-operation",
	})
	if err != nil || refunded.Outcome != checkout.OutcomeRefunded || refunded.RefundReference != "rfnd_1" {
		t.Fatalf("refunded = %+v err=%v", refunded, err)
	}
}

func TestFetchPaymentHandlesEmptyAndConflictingCaptureCollections(t *testing.T) {
	tests := []struct {
		name  string
		items []providerPayment
		code  checkout.ProviderFailure
	}{
		{name: "empty"},
		{name: "multiple captures", code: checkout.ProviderFailureConflict, items: []providerPayment{
			{ID: "pay_1", Entity: "payment", OrderID: "order_1", Status: "captured", Amount: 500, Currency: "INR"},
			{ID: "pay_2", Entity: "payment", OrderID: "order_1", Status: "captured", Amount: 500, Currency: "INR"},
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeTestJSON(w, map[string]any{"entity": "collection", "count": len(test.items), "items": test.items})
			}))
			defer provider.Close()
			observation, err := testAdapter(provider.URL, provider.Client()).FetchPayment(
				context.Background(), checkout.FetchRequest{ObjectReference: "order_1"},
			)
			if test.code == "" {
				if err != nil || observation.Outcome != checkout.OutcomeUnknown || observation.ObjectReference != "order_1" {
					t.Fatalf("observation = %+v err=%v", observation, err)
				}
				return
			}
			if !isFailure(err, test.code) {
				t.Fatalf("error = %v, want %s", err, test.code)
			}
		})
	}
}

func TestProviderFaultsMapToStableSafeCategories(t *testing.T) {
	for _, test := range []struct {
		status    int
		code      checkout.ProviderFailure
		retryable bool
	}{
		{status: http.StatusUnauthorized, code: checkout.ProviderFailureAuthentication},
		{status: http.StatusNotFound, code: checkout.ProviderFailureNotFound},
		{status: http.StatusTooManyRequests, code: checkout.ProviderFailureRateLimited, retryable: true},
		{status: http.StatusServiceUnavailable, code: checkout.ProviderFailureUnavailable, retryable: true},
		{status: http.StatusBadRequest, code: checkout.ProviderFailureMalformedResponse},
		{status: http.StatusConflict, code: checkout.ProviderFailureConflict},
	} {
		err := classifyHTTP("test", test.status)
		var adapterErr *checkout.AdapterError
		if !errors.As(err, &adapterErr) || adapterErr.Code() != test.code || adapterErr.Retryable() != test.retryable {
			t.Fatalf("status %d mapped to %v", test.status, err)
		}
		if strings.Contains(strings.ToLower(err.Error()), "razorpay") {
			t.Fatalf("safe error exposed provider identity: %v", err)
		}
	}
	if _, err := New(Config{}, nil).CreateOrRecover(context.Background(), validObjectRequest()); !isFailure(err, checkout.ProviderFailureDisabled) {
		t.Fatalf("disabled adapter error = %v", err)
	}
}

func TestCheckoutSignatureUsesStoredOrderAndConstantTimeComparison(t *testing.T) {
	orderID, paymentID, secret := "order_server", "pay_checkout", "provider-secret"
	signature := testSignature([]byte(orderID+"|"+paymentID), secret)
	if !VerifyCheckoutSignature(orderID, paymentID, signature, secret) {
		t.Fatal("valid checkout signature was rejected")
	}
	for _, invalid := range []string{"", signature[:63], "not-hex", signature + "0"} {
		if VerifyCheckoutSignature(orderID, paymentID, invalid, secret) {
			t.Fatalf("invalid signature %q was accepted", invalid)
		}
	}
	if VerifyCheckoutSignature("order_browser", paymentID, signature, secret) {
		t.Fatal("browser-supplied order changed verified message")
	}
}

func TestReconciliationInventoryIsNormalizedInsideAdapter(t *testing.T) {
	paymentID, accountID := uuid.New(), uuid.New()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/orders":
			writeTestJSON(w, map[string]any{"entity": "collection", "count": 1, "items": []any{map[string]any{
				"id": "order_inventory", "entity": "order", "amount": 500, "amount_due": 500, "currency": "INR",
				"receipt": "bm_inventory", "status": "created", "created_at": adapterTestTime.Unix(), "notes": map[string]string{
					"billmesh_payment_id": paymentID.String(), "billmesh_account_id": accountID.String(),
					"billmesh_environment": "test", "billmesh_operation_ref": "inventory:1",
				},
			}}})
		case r.URL.Path == "/v1/payments/pay_inventory/refunds":
			writeTestJSON(w, map[string]any{"entity": "collection", "count": 1, "items": []any{map[string]any{
				"id": "rfnd_inventory", "entity": "refund", "payment_id": "pay_inventory", "status": "processed",
				"amount": 200, "currency": "INR", "created_at": adapterTestTime.Unix(),
			}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()
	adapter := testAdapter(provider.URL, provider.Client())
	objects, err := adapter.ListProviderObjects(context.Background(), checkout.ProviderInventoryRequest{
		From: adapterTestTime.Add(-time.Hour), To: adapterTestTime.Add(time.Hour),
	})
	if err != nil || len(objects) != 1 {
		t.Fatalf("objects = %+v, error = %v", objects, err)
	}
	object := objects[0]
	if object.ObjectReference != "order_inventory" || object.BillmeshPaymentReference != paymentID.String() ||
		object.BillmeshAccountReference != accountID.String() || object.Money != (checkout.Money{AmountMinor: 500, Currency: "INR"}) {
		t.Fatalf("normalized object = %+v", object)
	}
	refunds, err := adapter.ListProviderRefunds(context.Background(), "pay_inventory")
	if err != nil || len(refunds) != 1 || refunds[0].RefundReference != "rfnd_inventory" || refunds[0].Outcome != checkout.OutcomeRefunded {
		t.Fatalf("refunds = %+v, error = %v", refunds, err)
	}
}

func testAdapter(baseURL string, client *http.Client) *Adapter {
	adapter := New(Config{
		Enabled: true, Environment: "test", BaseURL: baseURL, KeyID: "rzp_test_billmesh",
		KeySecret: "provider-secret", WebhookSecret: "webhook-secret", AccountID: "acc_billmesh",
	}, client)
	adapter.now = func() time.Time { return adapterTestTime }
	return adapter
}

func validObjectRequest() checkout.ProviderObjectRequest {
	return checkout.ProviderObjectRequest{
		SessionID: uuid.New(), PaymentID: uuid.New(), AccountID: uuid.New(), ProductID: uuid.New(), SubjectID: uuid.New(),
		Purpose: checkout.PurposeCreditPackPurchase, Money: checkout.Money{AmountMinor: 500, Currency: "INR"},
		OperationReference: "credit-pack:operation-1",
	}
}

func validOrder(expected orderExpectation) order {
	return order{
		ID: "order_valid", Entity: "order", Amount: expected.request.Money.AmountMinor, AmountDue: expected.request.Money.AmountMinor,
		Currency: expected.request.Money.Currency, Receipt: expected.receipt, Status: "created",
		Notes: expected.notes("test"), CreatedAt: adapterTestTime.Unix(),
	}
}

func testSignature(raw []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(raw)
	return hex.EncodeToString(mac.Sum(nil))
}

func isFailure(err error, code checkout.ProviderFailure) bool {
	var adapterErr *checkout.AdapterError
	return errors.As(err, &adapterErr) && adapterErr.Code() == code
}

func writeTestJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(value); err != nil && !errors.Is(err, io.ErrClosedPipe) {
		panic(err)
	}
}
