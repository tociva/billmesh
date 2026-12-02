package config

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
)

var hostedCheckoutProviderName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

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
	Rollout    *HostedCheckoutRolloutConfig
}

type HostedCheckoutRolloutConfig struct {
	EmitResponses        bool
	ServeUI              bool
	GenericOrchestration bool
	Provider             string
}

// EffectiveRollout preserves the original all-on behavior for callers that
// construct HostedCheckoutConfig directly without granular rollout settings.
func (c HostedCheckoutConfig) EffectiveRollout() HostedCheckoutRolloutConfig {
	if !c.Enabled {
		return HostedCheckoutRolloutConfig{}
	}
	if c.Rollout == nil {
		return HostedCheckoutRolloutConfig{
			EmitResponses: true, ServeUI: true, GenericOrchestration: true, Provider: "razorpay",
		}
	}
	return *c.Rollout
}

func (r HostedCheckoutRolloutConfig) Validate() error {
	if r.Provider != "" && !hostedCheckoutProviderName.MatchString(r.Provider) {
		return errors.New("HOSTED_CHECKOUT_PROVIDER must be a normalized provider name")
	}
	if r.EmitResponses && (!r.ServeUI || !r.GenericOrchestration) {
		return errors.New("hosted checkout response emission requires the hosted UI and generic orchestration")
	}
	if r.GenericOrchestration && r.Provider == "" {
		return errors.New("HOSTED_CHECKOUT_PROVIDER is required when generic orchestration is enabled")
	}
	return nil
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
	rollout, err := loadHostedCheckoutRollout()
	if err != nil {
		return HostedCheckoutConfig{}, err
	}
	return HostedCheckoutConfig{Enabled: true, BaseURL: baseURL, TokenKey: key, ReturnURLs: registrations, Rollout: rollout}, nil
}

func hostedCheckoutRolloutConfigured() bool {
	for _, name := range []string{
		"HOSTED_CHECKOUT_RESPONSE_EMISSION_ENABLED",
		"HOSTED_CHECKOUT_UI_ENABLED",
		"HOSTED_CHECKOUT_GENERIC_ORCHESTRATION_ENABLED",
		"HOSTED_CHECKOUT_PROVIDER",
	} {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			return true
		}
	}
	return false
}

func loadHostedCheckoutRollout() (*HostedCheckoutRolloutConfig, error) {
	if !hostedCheckoutRolloutConfigured() {
		return nil, nil
	}
	var rollout HostedCheckoutRolloutConfig
	var err error
	if rollout.EmitResponses, err = optionalBool("HOSTED_CHECKOUT_RESPONSE_EMISSION_ENABLED"); err != nil {
		return nil, err
	}
	if rollout.ServeUI, err = optionalBool("HOSTED_CHECKOUT_UI_ENABLED"); err != nil {
		return nil, err
	}
	if rollout.GenericOrchestration, err = optionalBool("HOSTED_CHECKOUT_GENERIC_ORCHESTRATION_ENABLED"); err != nil {
		return nil, err
	}
	rollout.Provider = strings.TrimSpace(os.Getenv("HOSTED_CHECKOUT_PROVIDER"))
	if err := rollout.Validate(); err != nil {
		return nil, err
	}
	return &rollout, nil
}

func optionalBool(name string) (bool, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return false, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false", name)
	}
	return value, nil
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
