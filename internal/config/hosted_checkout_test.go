package config

import (
	"encoding/base64"
	"testing"
)

func setRequiredHostedCheckoutEnvironment(t *testing.T) {
	t.Helper()
	t.Setenv("HOSTED_CHECKOUT_BASE_URL", "https://checkout.billme.sh")
	t.Setenv("HOSTED_CHECKOUT_TOKEN_KEY", base64.RawURLEncoding.EncodeToString(make([]byte, 32)))
	setRazorpayEnvironment(t, "development", "rzp_test_billmesh")
}

func TestLoadHostedCheckoutRequiresBaseURL(t *testing.T) {
	t.Setenv("HOSTED_CHECKOUT_BASE_URL", "")
	t.Setenv("HOSTED_CHECKOUT_TOKEN_KEY", base64.RawURLEncoding.EncodeToString(make([]byte, 32)))
	if _, err := loadHostedCheckout(); err == nil {
		t.Fatal("missing hosted checkout base URL was accepted")
	}
}

func TestLoadHostedCheckoutRequiresTokenKey(t *testing.T) {
	t.Setenv("HOSTED_CHECKOUT_BASE_URL", "https://checkout.billme.sh")
	t.Setenv("HOSTED_CHECKOUT_TOKEN_KEY", "")
	if _, err := loadHostedCheckout(); err == nil {
		t.Fatal("missing hosted checkout token key was accepted")
	}
}

func TestLoadHostedCheckoutAcceptsRequiredInfrastructure(t *testing.T) {
	t.Setenv("HOSTED_CHECKOUT_BASE_URL", "https://checkout.billme.sh")
	t.Setenv("HOSTED_CHECKOUT_TOKEN_KEY", base64.RawURLEncoding.EncodeToString(make([]byte, 32)))
	configured, err := loadHostedCheckout()
	if err != nil {
		t.Fatal(err)
	}
	if configured.BaseURL != "https://checkout.billme.sh" || len(configured.TokenKey) != 32 {
		t.Fatalf("unexpected hosted checkout configuration: %+v", configured)
	}
}

func TestLoadHostedCheckoutRejectsUnsafeBaseURL(t *testing.T) {
	t.Setenv("HOSTED_CHECKOUT_BASE_URL", "http://checkout.example")
	t.Setenv("HOSTED_CHECKOUT_TOKEN_KEY", base64.RawURLEncoding.EncodeToString(make([]byte, 32)))
	if _, err := loadHostedCheckout(); err == nil {
		t.Fatal("unsafe hosted checkout base URL was accepted")
	}
}
