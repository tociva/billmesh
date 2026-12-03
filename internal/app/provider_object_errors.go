package app

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/tociva/billmesh/internal/checkout"
)

var (
	errInvalidProviderObject     = errors.New("invalid provider object response")
	errProviderObjectRejected    = errors.New("provider rejected payment object")
	errProviderObjectUnavailable = errors.New("payment provider unavailable")
)

func mapProviderObjectError(err error) error {
	var failure *checkout.AdapterError
	if !errors.As(err, &failure) {
		return fmt.Errorf("%w: %v", errProviderObjectUnavailable, err)
	}
	switch failure.Code() {
	case checkout.ProviderFailureMalformedResponse, checkout.ProviderFailureAuthentication, checkout.ProviderFailureUnsupportedCurrency:
		return fmt.Errorf("%w: %s", errInvalidProviderObject, failure.Code())
	default:
		return fmt.Errorf("%w: %s", errProviderObjectUnavailable, failure.Code())
	}
}

func writeProviderObjectError(w http.ResponseWriter, err error) {
	if errors.Is(err, errInvalidProviderObject) || errors.Is(err, errProviderObjectRejected) {
		writeCodedError(w, http.StatusBadGateway, "invalid_provider_response", "payment provider returned an invalid object")
		return
	}
	writeCodedError(w, http.StatusServiceUnavailable, "payment_provider_unavailable", "payment provider unavailable")
}

func isProviderObjectError(err error) bool {
	return errors.Is(err, errInvalidProviderObject) || errors.Is(err, errProviderObjectRejected) || errors.Is(err, errProviderObjectUnavailable)
}
