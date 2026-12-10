package app

import "time"

// logPaymentProcessingStep emits bounded, correlation-safe timings for the
// checkout launch and provider-confirmation paths. Never add payment amounts,
// checkout tokens, customer data, or provider object references here.
func (a *API) logPaymentProcessingStep(requestID, provider, step, result string, flowStarted, stepStarted time.Time, attributes ...any) {
	if a == nil || a.log == nil {
		return
	}
	finished := time.Now()
	fields := []any{
		"request_id", requestID,
		"provider", provider,
		"step", step,
		"result", result,
		"duration_ms", float64(finished.Sub(stepStarted).Microseconds()) / 1000,
		"elapsed_ms", float64(finished.Sub(flowStarted).Microseconds()) / 1000,
	}
	fields = append(fields, attributes...)
	a.log.Info("payment processing timing", fields...)
}

func paymentTimingResult(err error) string {
	if err != nil {
		return "error"
	}
	return "success"
}
