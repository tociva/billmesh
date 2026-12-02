package checkout

import (
	"testing"
)

func TestRegisteredReturnURLPolicyUsesExactAndConstrainedMatches(t *testing.T) {
	policy, err := NewReturnURLPolicy("daybook", "production", []ReturnURLRegistration{
		{Template: "https://app.example/checkout/success"},
		{Template: "https://app.example/checkout/cancel?resource_id={resource_id}"},
		{Template: "http://localhost:4200/checkout/local?channel=billing"},
	}, "https://checkout.billme.sh/return-unavailable")
	if err != nil {
		t.Fatal(err)
	}
	for _, allowed := range []string{
		"https://app.example/checkout/success",
		"https://app.example/checkout/cancel?resource_id=aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		"http://localhost:4200/checkout/local?channel=billing",
	} {
		if !policy.Allows(allowed) {
			t.Fatalf("registered return URL was rejected: %s", allowed)
		}
	}
	if err := policy.ValidateCreation(
		"https://app.example/checkout/success",
		"https://app.example/checkout/cancel?resource_id=resource-1",
	); err != nil {
		t.Fatal(err)
	}

	for _, rejected := range []string{
		"https://app.example/checkout/success/extra",
		"https://app.example/checkout/success?extra=1",
		"https://app.example/checkout/cancel",
		"https://app.example/checkout/cancel?resource_id=bad/value",
		"https://app.example/checkout/cancel?resource_id=one&resource_id=two",
		"https://other.example/checkout/success",
		"https://app.example.evil.example/checkout/success",
	} {
		if policy.Allows(rejected) {
			t.Fatalf("unregistered return URL was accepted: %s", rejected)
		}
	}
}

func TestReturnURLParserRejectsNormalizationAndOpenRedirectRisks(t *testing.T) {
	for _, candidate := range []string{
		"http://app.example/checkout/return",
		"//app.example/checkout/return",
		"https://user:password@app.example/checkout/return",
		"https://app.example/checkout/return#fragment",
		"https://APP.example/checkout/return",
		"https://app.example./checkout/return",
		"https://xn--pple-43d.example/checkout/return",
		"https://app.example/checkout//return",
		"https://app.example/checkout/../return",
		"https://app.example/checkout/%2e%2e/return",
		"https://app.example/checkout/return?resource_id=%252Fadmin",
		"https://app.example/checkout/return?resource_id=%zz",
		"https://app.example/checkout/return?next=https://evil.example",
		"javascript:alert(1)",
		" https://app.example/checkout/return",
	} {
		if _, err := NewReturnURLPolicy("daybook", "production", []ReturnURLRegistration{{Template: candidate}}, "https://checkout.billme.sh/return-unavailable"); err == nil {
			t.Fatalf("unsafe registration was accepted: %s", candidate)
		}
	}
	if _, err := NewReturnURLPolicy("daybook", "production", []ReturnURLRegistration{
		{Template: "https://app.example/checkout/return?next={resource_id}"},
	}, "https://checkout.billme.sh/return-unavailable"); err == nil {
		t.Fatal("open-redirect query template was accepted")
	}
}

func TestReturnURLIsRevalidatedBeforeRedirectAndFallsBackSafely(t *testing.T) {
	original, err := NewReturnURLPolicy("daybook", "production", []ReturnURLRegistration{
		{Template: "https://app.example/checkout/success"},
	}, "https://checkout.billme.sh/return-unavailable")
	if err != nil {
		t.Fatal(err)
	}
	decision := original.ResolveBeforeRedirect("https://app.example/checkout/success")
	if decision.Fallback || decision.URL != "https://app.example/checkout/success" {
		t.Fatalf("valid redirect decision = %+v", decision)
	}

	current, err := NewReturnURLPolicy("daybook", "production", []ReturnURLRegistration{
		{Template: "https://app.example/checkout/new-success"},
	}, "https://checkout.billme.sh/return-unavailable")
	if err != nil {
		t.Fatal(err)
	}
	decision = current.ResolveBeforeRedirect("https://app.example/checkout/success")
	if !decision.Fallback || decision.URL != "https://checkout.billme.sh/return-unavailable" {
		t.Fatalf("removed registration did not fail closed: %+v", decision)
	}
}
