package config

import (
	"encoding/base64"
	"errors"
	"net/url"
	"os"
	"strings"
)

type HostedCheckoutConfig struct {
	BaseURL  string
	TokenKey []byte
}

func loadHostedCheckout() (HostedCheckoutConfig, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("HOSTED_CHECKOUT_BASE_URL")), "/")
	parsed, err := url.Parse(baseURL)
	if err != nil || !parsed.IsAbs() || parsed.Host == "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Path != "" {
		return HostedCheckoutConfig{}, errors.New("HOSTED_CHECKOUT_BASE_URL must be an absolute origin")
	}
	if parsed.Scheme != "https" && !(parsed.Scheme == "http" && (parsed.Hostname() == "localhost" || parsed.Hostname() == "127.0.0.1")) {
		return HostedCheckoutConfig{}, errors.New("HOSTED_CHECKOUT_BASE_URL must use HTTPS except on localhost")
	}
	encodedKey := strings.TrimSpace(os.Getenv("HOSTED_CHECKOUT_TOKEN_KEY"))
	key, err := base64.RawURLEncoding.DecodeString(encodedKey)
	if err != nil || len(key) < 32 {
		return HostedCheckoutConfig{}, errors.New("HOSTED_CHECKOUT_TOKEN_KEY must be base64url without padding and decode to at least 32 bytes")
	}
	return HostedCheckoutConfig{BaseURL: baseURL, TokenKey: key}, nil
}
