package app

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestPaymentProcessingTimingLogIsStructuredAndCorrelationSafe(t *testing.T) {
	var output bytes.Buffer
	api := &API{log: slog.New(slog.NewJSONHandler(&output, nil))}
	flowStarted := time.Now().Add(-25 * time.Millisecond)
	stepStarted := time.Now().Add(-10 * time.Millisecond)

	api.logPaymentProcessingStep("request-safe", "razorpay", "provider_event_transaction", "success",
		flowStarted, stepStarted, "attempt", 2)

	logged := output.String()
	for _, wanted := range []string{
		`"msg":"payment processing timing"`,
		`"request_id":"request-safe"`,
		`"provider":"razorpay"`,
		`"step":"provider_event_transaction"`,
		`"result":"success"`,
		`"duration_ms":`,
		`"elapsed_ms":`,
		`"attempt":2`,
	} {
		if !strings.Contains(logged, wanted) {
			t.Fatalf("timing field %q missing from %s", wanted, logged)
		}
	}
	for _, forbidden := range []string{"checkout_token", "amount_minor", "currency", "provider_object_id", "provider_payment_id", "signature", "secret"} {
		if strings.Contains(strings.ToLower(logged), forbidden) {
			t.Fatalf("sensitive field %q found in timing log: %s", forbidden, logged)
		}
	}
}

func TestPaymentTimingResult(t *testing.T) {
	if got := paymentTimingResult(nil); got != "success" {
		t.Fatalf("nil error result = %q", got)
	}
	if got := paymentTimingResult(assertTimingError{}); got != "error" {
		t.Fatalf("error result = %q", got)
	}
}

type assertTimingError struct{}

func (assertTimingError) Error() string { return "timing test error" }
