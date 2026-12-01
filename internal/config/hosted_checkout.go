package config

import (
	"encoding/base64"
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"
)

type HostedCheckoutConfig struct {
	Enabled  bool
	BaseURL  string
	TokenKey []byte
}

func loadHostedCheckout() (HostedCheckoutConfig, error) {
	enabledRaw := strings.TrimSpace(os.Getenv("HOSTED_CHECKOUT_ENABLED"))
	if enabledRaw == "" {
		return HostedCheckoutConfig{}, nil
	}
	enabled, err := strconv.ParseBool(enabledRaw)
	if err != nil {
		return HostedCheckoutConfig{}, errors.New("HOSTED_CHECKOUT_ENABLED must be true or false")
	}
	if !enabled {
		return HostedCheckoutConfig{}, nil
	}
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
	return HostedCheckoutConfig{Enabled: true, BaseURL: baseURL, TokenKey: key}, nil
}
