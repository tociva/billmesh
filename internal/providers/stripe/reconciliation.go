package stripe

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/tociva/billmesh/internal/checkout"
)

const (
	inventoryPages = 5
	inventoryLimit = 100
)

var _ checkout.ReconciliationAdapter = (*Adapter)(nil)

type stripeList[T any] struct {
	Object  string `json:"object"`
	Data    []T    `json:"data"`
	HasMore bool   `json:"has_more"`
	URL     string `json:"url"`
}

func (a *Adapter) ListProviderObjects(ctx context.Context, request checkout.ProviderInventoryRequest) ([]checkout.ProviderObjectSnapshot, error) {
	if request.From.IsZero() || request.To.IsZero() || request.To.Before(request.From) {
		return nil, checkout.NewAdapterError("list_objects", checkout.ProviderFailureConflict, false, errors.New("invalid inventory window"))
	}
	objects := make([]checkout.ProviderObjectSnapshot, 0)
	cursor := ""
	hasMore := false
	for page := 0; page < inventoryPages; page++ {
		query := url.Values{
			"created[gte]": {strconv.FormatInt(request.From.Unix(), 10)},
			"created[lte]": {strconv.FormatInt(request.To.Unix(), 10)},
			"limit":        {strconv.Itoa(inventoryLimit)},
		}
		if cursor != "" {
			query.Set("starting_after", cursor)
		}
		response, err := a.request(ctx, http.MethodGet, "/v1/payment_intents?"+query.Encode(), nil, "list_objects", "")
		if err != nil {
			return nil, err
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			drain(response.Body)
			response.Body.Close()
			return nil, classifyHTTP("list_objects", response.StatusCode)
		}
		collection, decodeErr := decodeJSON[stripeList[paymentIntent]](response.Body)
		response.Body.Close()
		if decodeErr != nil || collection.Object != "list" || collection.URL != "/v1/payment_intents" || collection.HasMore && len(collection.Data) == 0 {
			return nil, checkout.NewAdapterError("list_objects", checkout.ProviderFailureMalformedResponse, false, decodeErr)
		}
		hasMore = collection.HasMore
		for _, intent := range collection.Data {
			if err := basicPaymentIntentValid(intent); err != nil {
				return nil, checkout.NewAdapterError("list_objects", checkout.ProviderFailureMalformedResponse, false, err)
			}
			operationReference := intent.Metadata["billmesh_operation_ref"]
			idempotency := ""
			if operationReference != "" {
				idempotency = idempotencyReference(intent.Metadata["billmesh_environment"], operationReference)
			}
			objects = append(objects, checkout.ProviderObjectSnapshot{
				ObjectReference:          intent.ID,
				IdempotencyReference:     idempotency,
				BillmeshPaymentReference: intent.Metadata["billmesh_payment_id"],
				BillmeshAccountReference: intent.Metadata["billmesh_account_id"],
				BillmeshEnvironment:      intent.Metadata["billmesh_environment"],
				OperationReference:       operationReference,
				Money:                    checkout.Money{AmountMinor: intent.Amount, Currency: strings.ToUpper(intent.Currency)},
				Outcome:                  mapPaymentIntentStatus(intent),
				OccurredAt:               time.Unix(intent.Created, 0).UTC(),
			})
		}
		if !collection.HasMore {
			break
		}
		next := collection.Data[len(collection.Data)-1].ID
		if next == "" || next == cursor {
			return nil, checkout.NewAdapterError("list_objects", checkout.ProviderFailureMalformedResponse, false, errors.New("Stripe inventory cursor did not advance"))
		}
		cursor = next
	}
	if hasMore {
		return nil, checkout.NewAdapterError("list_objects", checkout.ProviderFailureRateLimited, true, errors.New("Stripe inventory exceeded the bounded page window"))
	}
	return objects, nil
}

func (a *Adapter) ListProviderRefunds(ctx context.Context, paymentReference string) ([]checkout.ProviderRefundSnapshot, error) {
	if !strings.HasPrefix(paymentReference, "pi_") {
		return nil, checkout.NewAdapterError("list_refunds", checkout.ProviderFailureConflict, false, nil)
	}
	refunds := make([]checkout.ProviderRefundSnapshot, 0)
	cursor := ""
	hasMore := false
	for page := 0; page < inventoryPages; page++ {
		query := url.Values{
			"payment_intent": {paymentReference},
			"limit":          {strconv.Itoa(inventoryLimit)},
		}
		if cursor != "" {
			query.Set("starting_after", cursor)
		}
		response, err := a.request(ctx, http.MethodGet, "/v1/refunds?"+query.Encode(), nil, "list_refunds", "")
		if err != nil {
			return nil, err
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			drain(response.Body)
			response.Body.Close()
			return nil, classifyHTTP("list_refunds", response.StatusCode)
		}
		collection, decodeErr := decodeJSON[stripeList[refund]](response.Body)
		response.Body.Close()
		if decodeErr != nil || collection.Object != "list" || collection.URL != "/v1/refunds" || collection.HasMore && len(collection.Data) == 0 {
			return nil, checkout.NewAdapterError("list_refunds", checkout.ProviderFailureMalformedResponse, false, decodeErr)
		}
		hasMore = collection.HasMore
		for _, value := range collection.Data {
			if !strings.HasPrefix(value.ID, "re_") || value.Object != "refund" || value.PaymentIntent != paymentReference ||
				value.Amount <= 0 || !stripeCurrencyValid(value.Currency) || value.Created <= 0 {
				return nil, checkout.NewAdapterError("list_refunds", checkout.ProviderFailureMalformedResponse, false, errors.New("Stripe refund inventory contains an invalid refund"))
			}
			outcome := mapRefundStatus(value.Status)
			if outcome == checkout.OutcomeUnknown {
				return nil, checkout.NewAdapterError("list_refunds", checkout.ProviderFailureMalformedResponse, false, errors.New("Stripe refund inventory contains an unknown status"))
			}
			refunds = append(refunds, checkout.ProviderRefundSnapshot{
				PaymentReference: value.PaymentIntent,
				RefundReference:  value.ID,
				Money:            checkout.Money{AmountMinor: value.Amount, Currency: strings.ToUpper(value.Currency)},
				Outcome:          outcome,
				OccurredAt:       time.Unix(value.Created, 0).UTC(),
			})
		}
		if !collection.HasMore {
			break
		}
		next := collection.Data[len(collection.Data)-1].ID
		if next == "" || next == cursor {
			return nil, checkout.NewAdapterError("list_refunds", checkout.ProviderFailureMalformedResponse, false, errors.New("Stripe refund cursor did not advance"))
		}
		cursor = next
	}
	if hasMore {
		return nil, checkout.NewAdapterError("list_refunds", checkout.ProviderFailureRateLimited, true, errors.New("Stripe refund inventory exceeded the bounded page window"))
	}
	return refunds, nil
}

func mapRefundStatus(status string) checkout.PaymentOutcome {
	switch status {
	case "pending", "requires_action":
		return checkout.OutcomePending
	case "succeeded":
		return checkout.OutcomeRefunded
	case "failed", "canceled":
		return checkout.OutcomeFailed
	default:
		return checkout.OutcomeUnknown
	}
}
