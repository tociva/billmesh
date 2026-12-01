package config

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
)

type HostedCheckoutReturnURLConfig struct {
	Application string   `json:"application"`
	Environment string   `json:"environment"`
	URLs        []string `json:"urls"`
}

type HostedCheckoutConfig struct {
	Enabled    bool
	BaseURL    string
	TokenKey   []byte
	ReturnURLs []HostedCheckoutReturnURLConfig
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
	registrations, err := loadHostedCheckoutReturnURLs()
	if err != nil {
		return HostedCheckoutConfig{}, err
	}
	return HostedCheckoutConfig{Enabled: true, BaseURL: baseURL, TokenKey: key, ReturnURLs: registrations}, nil
}

func loadHostedCheckoutReturnURLs() ([]HostedCheckoutReturnURLConfig, error) {
	raw := strings.TrimSpace(os.Getenv("HOSTED_CHECKOUT_RETURN_URLS"))
	if raw == "" {
		return nil, errors.New("HOSTED_CHECKOUT_RETURN_URLS is required when hosted checkout is enabled")
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	var registrations []HostedCheckoutReturnURLConfig
	if err := decoder.Decode(&registrations); err != nil {
		return nil, fmt.Errorf("HOSTED_CHECKOUT_RETURN_URLS must be a valid JSON array: %w", err)
	}
	if len(registrations) == 0 {
		return nil, errors.New("HOSTED_CHECKOUT_RETURN_URLS must contain at least one application registration")
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("HOSTED_CHECKOUT_RETURN_URLS must contain one JSON array")
	}
	return registrations, nil
}
