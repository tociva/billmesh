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
	t.Setenv("HOSTED_CHECKOUT_RETURN_URLS", `[{"application":"daybook","environment":"production","urls":["https://app.daybook.cloud/app/management/subscription/payment-success"]}]`)
	configured, err := loadHostedCheckout()
	if err != nil || !configured.Enabled || configured.BaseURL != "https://checkout.billme.sh" || len(configured.TokenKey) != 32 || len(configured.ReturnURLs) != 1 {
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

func TestLoadHostedCheckoutRequiresReturnURLRegistry(t *testing.T) {
	t.Setenv("HOSTED_CHECKOUT_ENABLED", "true")
	t.Setenv("HOSTED_CHECKOUT_BASE_URL", "https://checkout.billme.sh")
	t.Setenv("HOSTED_CHECKOUT_TOKEN_KEY", base64.RawURLEncoding.EncodeToString(make([]byte, 32)))

	for _, value := range []string{"", `[]`, `[{"application":"daybook","unexpected":true}]`, `{}`} {
		t.Setenv("HOSTED_CHECKOUT_RETURN_URLS", value)
		if _, err := loadHostedCheckout(); err == nil {
			t.Fatalf("return URL registry %q was accepted", value)
		}
	}
}
