package stripe

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tociva/billmesh/internal/checkout"
)

func TestReconciliationInventoryUsesBoundedCursorPagination(t *testing.T) {
	paymentID := uuid.New()
	accountID := uuid.New()
	metadata := map[string]string{
		"billmesh_payment_id":    paymentID.String(),
		"billmesh_account_id":    accountID.String(),
		"billmesh_environment":   "test",
		"billmesh_operation_ref": "inventory-operation",
	}
	first := validIntent("requires_payment_method", metadata)
	first.ID = "pi_first"
	second := validIntent("succeeded", metadata)
	second.ID = "pi_second"
	second.ClientSecret = "pi_second_secret_private"

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/payment_intents":
			if r.URL.Query().Get("created[gte]") == "" || r.URL.Query().Get("created[lte]") == "" || r.URL.Query().Get("limit") != "100" {
				t.Fatalf("inventory query = %v", r.URL.Query())
			}
			if r.URL.Query().Get("starting_after") == "" {
				writeJSON(w, stripeList[paymentIntent]{Object: "list", Data: []paymentIntent{first}, HasMore: true, URL: "/v1/payment_intents"})
				return
			}
			if r.URL.Query().Get("starting_after") != "pi_first" {
				t.Fatalf("inventory cursor = %q", r.URL.Query().Get("starting_after"))
			}
			writeJSON(w, stripeList[paymentIntent]{Object: "list", Data: []paymentIntent{second}, URL: "/v1/payment_intents"})
		case "/v1/refunds":
			if r.URL.Query().Get("payment_intent") != "pi_second" || r.URL.Query().Get("limit") != "100" {
				t.Fatalf("refund query = %v", r.URL.Query())
			}
			writeJSON(w, stripeList[refund]{Object: "list", Data: []refund{
				{ID: "re_inventory", Object: "refund", PaymentIntent: "pi_second", Amount: 500, Currency: "inr", Status: "succeeded", Created: contractTime.Unix()},
			}, URL: "/v1/refunds"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()

	adapter := testAdapter(provider.URL, provider.Client())
	objects, err := adapter.ListProviderObjects(context.Background(), checkout.ProviderInventoryRequest{
		From: contractTime.Add(-time.Hour), To: contractTime.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(objects) != 2 || objects[0].ObjectReference != "pi_first" || objects[0].Outcome != checkout.OutcomeCreated ||
		objects[1].ObjectReference != "pi_second" || objects[1].Outcome != checkout.OutcomeCaptured ||
		objects[1].BillmeshPaymentReference != paymentID.String() || objects[1].BillmeshAccountReference != accountID.String() ||
		objects[1].OperationReference != "inventory-operation" || objects[1].IdempotencyReference == "" {
		t.Fatalf("objects = %+v", objects)
	}

	refunds, err := adapter.ListProviderRefunds(context.Background(), "pi_second")
	if err != nil {
		t.Fatal(err)
	}
	if len(refunds) != 1 || refunds[0].PaymentReference != "pi_second" || refunds[0].RefundReference != "re_inventory" ||
		refunds[0].Outcome != checkout.OutcomeRefunded || refunds[0].Money != (checkout.Money{AmountMinor: 500, Currency: "INR"}) {
		t.Fatalf("refunds = %+v", refunds)
	}
}

func TestReconciliationRejectsNonAdvancingCursor(t *testing.T) {
	intent := validIntent("requires_payment_method", nil)
	intent.ID = "pi_repeated"
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, stripeList[paymentIntent]{Object: "list", Data: []paymentIntent{intent}, HasMore: true, URL: "/v1/payment_intents"})
	}))
	defer provider.Close()
	adapter := testAdapter(provider.URL, provider.Client())
	_, err := adapter.ListProviderObjects(context.Background(), checkout.ProviderInventoryRequest{
		From: contractTime.Add(-time.Hour), To: contractTime.Add(time.Hour),
	})
	if !isFailure(err, checkout.ProviderFailureMalformedResponse) {
		t.Fatalf("error = %v", err)
	}
}
