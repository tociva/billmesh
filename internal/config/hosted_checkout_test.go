package config

import (
	"encoding/base64"
	"testing"
)

func TestLoadHostedCheckoutIsDormantByDefault(t *testing.T) {
	t.Setenv("HOSTED_CHECKOUT_ENABLED", "")
	configured, err := loadHostedCheckout()
	if err != nil || configured.Enabled {
		t.Fatalf("hosted checkout = %+v, error = %v", configured, err)
	}
}

func TestLoadHostedCheckoutRequiresSecureOriginAndStrongKey(t *testing.T) {
	t.Setenv("HOSTED_CHECKOUT_ENABLED", "true")
	t.Setenv("HOSTED_CHECKOUT_BASE_URL", "https://checkout.billme.sh")
	t.Setenv("HOSTED_CHECKOUT_TOKEN_KEY", base64.RawURLEncoding.EncodeToString(make([]byte, 32)))
	configured, err := loadHostedCheckout()
	if err != nil || !configured.Enabled || configured.BaseURL != "https://checkout.billme.sh" || len(configured.TokenKey) != 32 {
		t.Fatalf("hosted checkout = %+v, error = %v", configured, err)
	}

	t.Setenv("HOSTED_CHECKOUT_BASE_URL", "http://checkout.example")
	if _, err := loadHostedCheckout(); err == nil {
		t.Fatal("insecure hosted checkout origin was accepted")
	}
	t.Setenv("HOSTED_CHECKOUT_BASE_URL", "https://checkout.billme.sh")
	t.Setenv("HOSTED_CHECKOUT_TOKEN_KEY", "short")
	if _, err := loadHostedCheckout(); err == nil {
		t.Fatal("weak hosted checkout token key was accepted")
	}
}
