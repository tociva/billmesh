package app

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/tociva/billmesh/internal/checkout"
)

func TestHostedCheckoutTraceContainsOnlySafeCorrelationFields(t *testing.T) {
	var output bytes.Buffer
	api := &API{log: slog.New(slog.NewJSONHandler(&output, nil))}
	transitionID := uuid.New()
	row := hostedCheckoutSessionRow{
		id: uuid.New(), accountID: uuid.New(), paymentID: uuid.New(), transitionID: &transitionID,
		purpose: string(checkout.PurposeSubscriptionTransition),
	}
	api.traceHostedCheckout(context.Background(), "completed", row, "evt_safe", "reconcile_safe", "request-safe")

	logLine := output.String()
	for _, expected := range []string{
		row.id.String(), row.accountID.String(), row.paymentID.String(), transitionID.String(),
		`"provider_event_id":"evt_safe"`, `"reconciliation_id":"reconcile_safe"`, `"request_id":"request-safe"`,
	} {
		if !strings.Contains(logLine, expected) {
			t.Fatalf("safe correlation %q missing from %s", expected, logLine)
		}
	}
	for _, forbidden := range []string{"token", "token_hash", "amount", "currency", "success_url", "cancel_url", "provider_payment_id", "provider_object_id"} {
		if strings.Contains(strings.ToLower(logLine), forbidden) {
			t.Fatalf("sensitive field %q found in checkout trace: %s", forbidden, logLine)
		}
	}
}
