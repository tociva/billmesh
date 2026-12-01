package razorpay

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/tociva/billmesh/internal/checkout"
)

var _ checkout.ReconciliationAdapter = (*Adapter)(nil)

func (a *Adapter) ListProviderObjects(ctx context.Context, request checkout.ProviderInventoryRequest) ([]checkout.ProviderObjectSnapshot, error) {
	objects := make([]checkout.ProviderObjectSnapshot, 0)
	for page := 0; page < recoveryPages; page++ {
		query := url.Values{
			"from":  {strconv.FormatInt(request.From.Unix(), 10)},
			"to":    {strconv.FormatInt(request.To.Unix(), 10)},
			"count": {strconv.Itoa(recoveryCount)},
			"skip":  {strconv.Itoa(page * recoveryCount)},
		}
		response, err := a.request(ctx, http.MethodGet, "/v1/orders?"+query.Encode(), nil, "list_objects")
		if err != nil {
			return nil, err
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			drain(response.Body)
			response.Body.Close()
			return nil, classifyHTTP("list_objects", response.StatusCode)
		}
		collection, decodeErr := decodeJSON[struct {
			Entity string  `json:"entity"`
			Count  int     `json:"count"`
			Items  []order `json:"items"`
		}](response.Body)
		response.Body.Close()
		if decodeErr != nil || collection.Entity != "collection" || collection.Count != len(collection.Items) {
			return nil, checkout.NewAdapterError("list_objects", checkout.ProviderFailureMalformedResponse, false, decodeErr)
		}
		for _, candidate := range collection.Items {
			if candidate.ID == "" || candidate.Entity != "order" || candidate.Amount <= 0 || candidate.Currency == "" ||
				candidate.Receipt == "" || candidate.CreatedAt <= 0 {
				return nil, checkout.NewAdapterError("list_objects", checkout.ProviderFailureMalformedResponse, false,
					errors.New("provider object inventory contains an invalid order"))
			}
			objects = append(objects, checkout.ProviderObjectSnapshot{
				ObjectReference: candidate.ID, IdempotencyReference: candidate.Receipt,
				BillmeshPaymentReference: candidate.Notes["billmesh_payment_id"],
				BillmeshAccountReference: candidate.Notes["billmesh_account_id"],
				BillmeshEnvironment:      candidate.Notes["billmesh_environment"],
				OperationReference:       candidate.Notes["billmesh_operation_ref"],
				Money:                    checkout.Money{AmountMinor: candidate.Amount, Currency: candidate.Currency},
				Outcome:                  providerObjectOutcome(candidate.Status), OccurredAt: time.Unix(candidate.CreatedAt, 0).UTC(),
			})
		}
		if len(collection.Items) < recoveryCount {
			break
		}
	}
	return objects, nil
}

func (a *Adapter) ListProviderRefunds(ctx context.Context, paymentReference string) ([]checkout.ProviderRefundSnapshot, error) {
	if paymentReference == "" {
		return nil, checkout.NewAdapterError("list_refunds", checkout.ProviderFailureConflict, false, nil)
	}
	refunds := make([]checkout.ProviderRefundSnapshot, 0)
	for page := 0; page < recoveryPages; page++ {
		endpoint := "/v1/payments/" + url.PathEscape(paymentReference) + "/refunds?count=100&skip=" + strconv.Itoa(page*100)
		response, err := a.request(ctx, http.MethodGet, endpoint, nil, "list_refunds")
		if err != nil {
			return nil, err
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			drain(response.Body)
			response.Body.Close()
			return nil, classifyHTTP("list_refunds", response.StatusCode)
		}
		collection, decodeErr := decodeJSON[struct {
			Entity string           `json:"entity"`
			Count  int              `json:"count"`
			Items  []refundResponse `json:"items"`
		}](response.Body)
		response.Body.Close()
		if decodeErr != nil || collection.Entity != "collection" || collection.Count != len(collection.Items) {
			return nil, checkout.NewAdapterError("list_refunds", checkout.ProviderFailureMalformedResponse, false, decodeErr)
		}
		for _, refund := range collection.Items {
			if refund.ID == "" || refund.Entity != "refund" || refund.PaymentID != paymentReference ||
				refund.Amount <= 0 || refund.Currency == "" {
				return nil, checkout.NewAdapterError("list_refunds", checkout.ProviderFailureMalformedResponse, false,
					errors.New("provider refund inventory contains an invalid refund"))
			}
			occurredAt := a.now()
			if refund.CreatedAt > 0 {
				occurredAt = time.Unix(refund.CreatedAt, 0).UTC()
			}
			refunds = append(refunds, checkout.ProviderRefundSnapshot{
				PaymentReference: refund.PaymentID, RefundReference: refund.ID,
				Money:   checkout.Money{AmountMinor: refund.Amount, Currency: refund.Currency},
				Outcome: providerRefundOutcome(refund.Status), OccurredAt: occurredAt,
			})
		}
		if len(collection.Items) < 100 {
			break
		}
	}
	return refunds, nil
}

func providerObjectOutcome(status string) checkout.PaymentOutcome {
	switch status {
	case "created":
		return checkout.OutcomeCreated
	case "attempted":
		return checkout.OutcomePending
	case "paid":
		return checkout.OutcomeCaptured
	default:
		return checkout.OutcomeUnknown
	}
}

func providerRefundOutcome(status string) checkout.PaymentOutcome {
	switch status {
	case "processed":
		return checkout.OutcomeRefunded
	case "pending":
		return checkout.OutcomePending
	case "failed":
		return checkout.OutcomeFailed
	default:
		return checkout.OutcomeUnknown
	}
}
