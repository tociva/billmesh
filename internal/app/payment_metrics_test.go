package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tociva/billmesh/internal/auth"
)

func TestPaymentMetricsExposePrometheusContractWithoutHighCardinalityLabels(t *testing.T) {
	metrics := newPaymentMetrics()
	metrics.webhook("received")
	metrics.webhook("signature_failure")
	metrics.providerWebhook("razorpay", "signature_failure")
	metrics.webhookProcessing("success", 25*time.Millisecond)
	metrics.webhookAcknowledgement("success", 30*time.Millisecond)
	metrics.paymentLifecycle("captured")
	metrics.checkoutSession("subscription_transition", "created")
	metrics.checkoutSession("unbounded-purpose", "unbounded-event")
	metrics.checkoutTokenRejected("expired")
	metrics.checkoutCompletionToPage("subscription_transition", "launch_poll", 12*time.Second)
	metrics.delegationAuthObservation(auth.DelegationVerifierObservation{
		Stage: "verification", Outcome: "success", KeySource: "cache", Duration: 2 * time.Millisecond,
	})
	metrics.delegationAuthObservation(auth.DelegationVerifierObservation{
		Stage: "jwks_refresh", Outcome: "success", Mode: "proactive", Duration: 50 * time.Millisecond,
	})
	metrics.delegationAuthObservation(auth.DelegationVerifierObservation{
		Stage: "jwks_refresh", Outcome: "success", Mode: "startup", Duration: 75 * time.Millisecond,
	})
	metrics.webhookDelay("razorpay", "received", 2*time.Second)
	metrics.webhookDelay("customer-controlled-provider", "received", 2*time.Second)
	metrics.reconciliation("razorpay", "recovered")
	metrics.lateCapture("razorpay", "detected")
	metrics.refund("razorpay", "processed")
	metrics.providerCall("create_order", &http.Response{StatusCode: http.StatusTooManyRequests}, nil, 50*time.Millisecond)
	metrics.providerCall("fetch_payment", nil, context.DeadlineExceeded, 5*time.Second)
	metrics.set("billmesh_razorpay_reconciliation_backlog", nil, 3)

	request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	response := httptest.NewRecorder()
	metrics.handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "text/plain; version=0.0.4; charset=utf-8" {
		t.Fatalf("metrics response = %d %q", response.Code, response.Header().Get("Content-Type"))
	}
	body := response.Body.String()
	for _, expected := range []string{
		`billmesh_razorpay_webhook_requests_total{outcome="signature_failure"} 1`,
		`billmesh_payment_webhook_requests_total{outcome="signature_failure",provider="razorpay"} 1`,
		`billmesh_razorpay_provider_api_requests_total{operation="create_order",outcome="rate_limited",status_class="4xx"} 1`,
		`billmesh_razorpay_provider_api_requests_total{operation="fetch_payment",outcome="timeout",status_class="none"} 1`,
		`billmesh_razorpay_reconciliation_backlog 3`,
		`billmesh_checkout_sessions_total{event="created",purpose="subscription_transition"} 1`,
		`billmesh_checkout_sessions_total{event="other",purpose="other"} 1`,
		`billmesh_checkout_token_rejections_total{reason="expired"} 1`,
		`billmesh_checkout_completion_to_page_seconds_bucket{purpose="subscription_transition",source="launch_poll",le="30"} 1`,
		`billmesh_auth_verification_duration_seconds_bucket{key_source="cache",outcome="success",verifier="delegation",le="0.01"} 1`,
		`billmesh_auth_jwks_refresh_total{mode="proactive",outcome="success"} 1`,
		`billmesh_auth_jwks_refresh_duration_seconds_bucket{mode="proactive",outcome="success",le="0.05"} 1`,
		`billmesh_auth_jwks_refresh_total{mode="startup",outcome="success"} 1`,
		`billmesh_auth_jwks_refresh_duration_seconds_bucket{mode="startup",outcome="success",le="0.1"} 1`,
		`billmesh_payment_webhook_delay_seconds_bucket{outcome="received",provider="razorpay",le="2.5"} 1`,
		`billmesh_payment_webhook_delay_seconds_bucket{outcome="received",provider="other",le="2.5"} 1`,
		`billmesh_payment_reconciliation_total{outcome="recovered",provider="razorpay"} 1`,
		`billmesh_payment_late_capture_total{outcome="detected",provider="razorpay"} 1`,
		`billmesh_payment_refund_total{outcome="processed",provider="razorpay"} 1`,
		`billmesh_payment_provider_requests_total{operation="create_order",outcome="rate_limited",provider="razorpay",status_class="4xx"} 1`,
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("metric %q missing from:\n%s", expected, body)
		}
	}
	for _, forbiddenLabel := range []string{"account_id=", "customer_id=", "payment_id=", "provider_object_id=", "event_id=", "request_id="} {
		if strings.Contains(body, forbiddenLabel) {
			t.Fatalf("high-cardinality label %q found in metrics", forbiddenLabel)
		}
	}
	if strings.Contains(body, "customer-controlled-provider") {
		t.Fatal("unbounded provider identity found in metrics")
	}
}

func TestPaymentMetricsEndpointRejectsNonScrapeRequests(t *testing.T) {
	for _, request := range []*http.Request{
		httptest.NewRequest(http.MethodPost, "/metrics", nil),
		httptest.NewRequest(http.MethodGet, "/", nil),
	} {
		response := httptest.NewRecorder()
		newPaymentMetrics().handler().ServeHTTP(response, request)
		if response.Code != http.StatusNotFound {
			body, _ := io.ReadAll(response.Body)
			t.Fatalf("%s %s returned %d: %s", request.Method, request.URL.Path, response.Code, body)
		}
	}
}
