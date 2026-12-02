package checkout

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestHostedCheckoutJSONIsProviderNeutral(t *testing.T) {
	expires := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	checkout := NewHostedCheckout(
		"https://checkout.billme.sh/session/opaque-token",
		expires,
		"https://daybook.example/billing/success?billmesh_resource_id=resource-1",
		"https://daybook.example/billing/cancel?billmesh_resource_id=resource-1",
	)
	if err := checkout.Validate(); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(checkout)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"presentation":"redirect","url":"https://checkout.billme.sh/session/opaque-token","expires_at":"2026-11-30T12:00:00Z","success_url":"https://daybook.example/billing/success?billmesh_resource_id=resource-1","cancel_url":"https://daybook.example/billing/cancel?billmesh_resource_id=resource-1"}`
	if string(raw) != want {
		t.Fatalf("hosted checkout JSON = %s, want %s", raw, want)
	}
	for _, forbidden := range []string{"provider", "client_config", "checkout_url", "public_key", "order_id", "session_id", "callback"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("hosted checkout exposed forbidden provider field %q: %s", forbidden, raw)
		}
	}
}

func TestPaidPurposesShareTheSameCheckoutShape(t *testing.T) {
	type subscriptionTransition struct {
		ID       string          `json:"id"`
		Checkout *HostedCheckout `json:"checkout"`
	}
	type creditPackPurchase struct {
		ID       string          `json:"id"`
		Checkout *HostedCheckout `json:"checkout"`
	}
	expires := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	value := NewHostedCheckout(
		"https://checkout.billme.sh/session/token",
		expires,
		"https://app.example/success",
		"https://app.example/cancel",
	)
	transitionRaw, err := json.Marshal(subscriptionTransition{ID: "transition-1", Checkout: &value})
	if err != nil {
		t.Fatal(err)
	}
	purchaseRaw, err := json.Marshal(creditPackPurchase{ID: "purchase-1", Checkout: &value})
	if err != nil {
		t.Fatal(err)
	}
	var transition, purchase map[string]json.RawMessage
	if err := json.Unmarshal(transitionRaw, &transition); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(purchaseRaw, &purchase); err != nil {
		t.Fatal(err)
	}
	if string(transition["checkout"]) != string(purchase["checkout"]) {
		t.Fatalf("paid purposes returned different checkout shapes: %s != %s", transition["checkout"], purchase["checkout"])
	}
}

func TestCheckoutIsPresentedOnlyForAnUnexpiredPayableResource(t *testing.T) {
	now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	checkout := NewHostedCheckout("https://checkout.billme.sh/session/token", now.Add(time.Minute), "https://app.example/success", "https://app.example/cancel")
	if PresentCheckout(StatusRequiresPayment, &checkout, now) == nil {
		t.Fatal("requires_payment resource omitted active checkout")
	}
	for _, status := range []Status{StatusProcessing, StatusCompleted, StatusFailed, StatusCancelled, StatusExpired} {
		if PresentCheckout(status, &checkout, now) != nil {
			t.Fatalf("%s resource exposed checkout", status)
		}
	}
	if PresentCheckout(StatusRequiresPayment, &checkout, checkout.ExpiresAt) != nil {
		t.Fatal("expired checkout remained present")
	}
}

func TestPaidResourceValidationAndETagAreProviderNeutral(t *testing.T) {
	now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	checkout := NewHostedCheckout("https://checkout.billme.sh/session/token", now.Add(time.Minute), "https://app.example/success", "https://app.example/cancel")
	resource := Resource{Status: StatusRequiresPayment, Revision: 3, Checkout: &checkout}
	if err := resource.Validate(now); err != nil {
		t.Fatal(err)
	}
	resourceID := uuid.MustParse("dddddddd-dddd-4ddd-8ddd-dddddddddddd")
	etag, err := ResourceETag("credit-pack-purchase", resourceID, resource.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if etag != `W/"credit-pack-purchase:dddddddd-dddd-4ddd-8ddd-dddddddddddd:3"` {
		t.Fatalf("resource ETag = %q", etag)
	}
	if strings.Contains(etag, "provider") || strings.Contains(etag, "token") {
		t.Fatalf("resource ETag leaked implementation details: %q", etag)
	}

	failure := FailureCheckoutExpired
	expired := Resource{Status: StatusExpired, FailureCode: &failure, Revision: 4}
	if err := expired.Validate(now); err != nil {
		t.Fatal(err)
	}
	expired.Checkout = &checkout
	if err := expired.Validate(now); err == nil {
		t.Fatal("expired resource exposed an active checkout")
	}
}

func TestIfNoneMatchSupportsWeakStrongMultipleAndWildcardValidators(t *testing.T) {
	current := `W/"credit-pack-purchase:dddddddd-dddd-4ddd-8ddd-dddddddddddd:3"`
	for _, header := range []string{
		current,
		`"credit-pack-purchase:dddddddd-dddd-4ddd-8ddd-dddddddddddd:3"`,
		`"unrelated", W/"credit-pack-purchase:dddddddd-dddd-4ddd-8ddd-dddddddddddd:3"`,
		"*",
	} {
		if !IfNoneMatch(header, current) {
			t.Fatalf("If-None-Match %q did not match %q", header, current)
		}
	}
	for _, header := range []string{"", `W/"other:3"`, `"unrelated", "also-unrelated"`} {
		if IfNoneMatch(header, current) {
			t.Fatalf("If-None-Match %q unexpectedly matched %q", header, current)
		}
	}
}

func TestEveryCommonPollingStateHasStableFailureSemantics(t *testing.T) {
	now := time.Date(2026, time.December, 2, 12, 0, 0, 0, time.UTC)
	hosted := NewHostedCheckout("https://checkout.billme.sh/session/token", now.Add(time.Minute), "https://app.example/success", "https://app.example/cancel")
	tests := []struct {
		status  Status
		failure *FailureCode
		active  bool
		final   bool
	}{
		{StatusRequiresPayment, nil, true, false},
		{StatusProcessing, nil, false, false},
		{StatusCompleted, nil, false, true},
		{StatusFailed, pointerFailure(FailurePaymentFailed), false, true},
		{StatusCancelled, pointerFailure(FailureCheckoutCancelled), false, true},
		{StatusExpired, pointerFailure(FailureCheckoutExpired), false, true},
	}
	for _, test := range tests {
		resource := Resource{Status: test.status, FailureCode: test.failure, Revision: 1}
		if test.active {
			resource.Checkout = &hosted
		}
		if err := resource.Validate(now); err != nil {
			t.Fatalf("polling state %s is invalid: %v", test.status, err)
		}
		if resource.Status.Final() != test.final {
			t.Fatalf("polling state %s final=%t, want %t", test.status, resource.Status.Final(), test.final)
		}
	}
}

func pointerFailure(value FailureCode) *FailureCode { return &value }

func TestCanonicalRequestHashIncludesScopeAndBehaviorFields(t *testing.T) {
	accountID := uuid.MustParse("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	productID := uuid.MustParse("bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb")
	scope := IdempotencyScope{
		Application: "daybook",
		Environment: "production",
		AccountID:   accountID,
		ProductID:   productID,
		Operation:   "create",
		Purpose:     PurposeSubscriptionTransition,
	}
	fields := map[string]string{
		"cancel_url":  "https://daybook.example/billing/cancel",
		"plan_id":     "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
		"success_url": "https://daybook.example/billing/success",
	}
	first, err := CanonicalRequestHash(scope, fields)
	if err != nil {
		t.Fatal(err)
	}
	second, err := CanonicalRequestHash(scope, map[string]string{
		"success_url": fields["success_url"],
		"plan_id":     fields["plan_id"],
		"cancel_url":  fields["cancel_url"],
	})
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("canonical hash depends on map order: %q != %q", first, second)
	}
	changedURL, err := CanonicalRequestHash(scope, map[string]string{
		"success_url": "https://daybook.example/other",
		"plan_id":     fields["plan_id"],
		"cancel_url":  fields["cancel_url"],
	})
	if err != nil {
		t.Fatal(err)
	}
	if first == changedURL {
		t.Fatal("canonical hash ignored a behavior-affecting return URL")
	}
	scope.Environment = "staging"
	changedScope, err := CanonicalRequestHash(scope, fields)
	if err != nil {
		t.Fatal(err)
	}
	if first == changedScope {
		t.Fatal("canonical hash ignored trusted environment scope")
	}
}

func TestCommonStatusesAndFailureCodesAreClosedSets(t *testing.T) {
	for _, status := range []Status{StatusRequiresPayment, StatusProcessing, StatusCompleted, StatusFailed, StatusCancelled, StatusExpired} {
		if !status.Valid() {
			t.Fatalf("status %q is not valid", status)
		}
	}
	if Status("razorpay_failed").Valid() {
		t.Fatal("provider-specific status was accepted")
	}
	for _, code := range []FailureCode{
		FailureCheckoutUnavailable,
		FailureCheckoutExpired,
		FailureCheckoutCancelled,
		FailurePaymentFailed,
		FailurePaymentProcessingTimeout,
		FailurePaymentVerificationFailed,
		FailureProviderUnavailable,
		FailureProviderInvalidResponse,
	} {
		if !code.Valid() {
			t.Fatalf("failure code %q is not valid", code)
		}
	}
	if FailureCode("razorpay_order_failed").Valid() {
		t.Fatal("provider-specific failure code was accepted")
	}
}
