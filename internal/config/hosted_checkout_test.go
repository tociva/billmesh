package config

import (
	"bufio"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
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

func TestLoadHostedCheckoutRolloutFlagsAreIndependentAndFailClosed(t *testing.T) {
	setHostedCheckoutEnvironment(t)
	t.Setenv("HOSTED_CHECKOUT_RESPONSE_EMISSION_ENABLED", "false")
	t.Setenv("HOSTED_CHECKOUT_UI_ENABLED", "true")
	t.Setenv("HOSTED_CHECKOUT_GENERIC_ORCHESTRATION_ENABLED", "true")
	t.Setenv("HOSTED_CHECKOUT_PROVIDER", "razorpay")

	configured, err := loadHostedCheckout()
	if err != nil {
		t.Fatal(err)
	}
	rollout := configured.EffectiveRollout()
	if rollout.EmitResponses || !rollout.ServeUI || !rollout.GenericOrchestration || rollout.Provider != "razorpay" {
		t.Fatalf("unexpected hosted checkout rollout: %+v", rollout)
	}

	t.Setenv("HOSTED_CHECKOUT_RESPONSE_EMISSION_ENABLED", "true")
	t.Setenv("HOSTED_CHECKOUT_UI_ENABLED", "false")
	if _, err := loadHostedCheckout(); err == nil {
		t.Fatal("response emission was enabled without the hosted UI")
	}
}

func TestLoadHostedCheckoutRejectsInvalidRolloutConfiguration(t *testing.T) {
	setHostedCheckoutEnvironment(t)
	t.Setenv("HOSTED_CHECKOUT_GENERIC_ORCHESTRATION_ENABLED", "true")
	if _, err := loadHostedCheckout(); err == nil {
		t.Fatal("generic orchestration was enabled without provider selection")
	}

	t.Setenv("HOSTED_CHECKOUT_PROVIDER", "Razorpay")
	if _, err := loadHostedCheckout(); err == nil {
		t.Fatal("unnormalized provider selection was accepted")
	}

	t.Setenv("HOSTED_CHECKOUT_PROVIDER", "razorpay")
	t.Setenv("HOSTED_CHECKOUT_GENERIC_ORCHESTRATION_ENABLED", "sometimes")
	if _, err := loadHostedCheckout(); err == nil {
		t.Fatal("invalid orchestration flag was accepted")
	}
}

func TestHostedCheckoutMasterSwitchKeepsConfiguredRolloutDormant(t *testing.T) {
	t.Setenv("HOSTED_CHECKOUT_ENABLED", "false")
	t.Setenv("HOSTED_CHECKOUT_UI_ENABLED", "true")
	configured, err := loadHostedCheckout()
	if err != nil || configured.Enabled || configured.EffectiveRollout().ServeUI {
		t.Fatalf("disabled hosted checkout was not dormant: config=%+v err=%v", configured, err)
	}
}

func TestLoadHostedCheckoutRolloutCohorts(t *testing.T) {
	setHostedCheckoutEnvironment(t)
	t.Setenv("HOSTED_CHECKOUT_RESPONSE_EMISSION_ENABLED", "true")
	t.Setenv("HOSTED_CHECKOUT_UI_ENABLED", "true")
	t.Setenv("HOSTED_CHECKOUT_GENERIC_ORCHESTRATION_ENABLED", "true")
	t.Setenv("HOSTED_CHECKOUT_PROVIDER", "razorpay")
	t.Setenv("HOSTED_CHECKOUT_ROLLOUT_COHORTS", `[{"name":"daybook-development-subscriptions","application":"daybook","environment":"development","purposes":["subscription_transition"],"currencies":["INR"],"provider":"razorpay","cohort_basis_points":10000}]`)

	configured, err := loadHostedCheckout()
	if err != nil {
		t.Fatal(err)
	}
	rollout := configured.EffectiveRollout()
	if len(rollout.Cohorts) != 1 || rollout.Cohorts[0].Name != "daybook-development-subscriptions" {
		t.Fatalf("unexpected hosted checkout cohorts: %+v", rollout.Cohorts)
	}
}

func TestLoadHostedCheckoutRejectsInvalidRolloutCohorts(t *testing.T) {
	invalid := []string{
		`[{"name":"bad-purpose","application":"daybook","environment":"development","purposes":["invoice"],"provider":"razorpay","cohort_basis_points":10000}]`,
		`[{"name":"bad-currency","application":"daybook","environment":"development","purposes":["subscription_transition"],"currencies":["inr"],"provider":"razorpay","cohort_basis_points":10000}]`,
		`[{"name":"bad-provider","application":"daybook","environment":"development","purposes":["subscription_transition"],"provider":"stripe","cohort_basis_points":10000}]`,
		`[{"name":"bad-size","application":"daybook","environment":"development","purposes":["subscription_transition"],"provider":"razorpay","cohort_basis_points":10001}]`,
	}
	for _, raw := range invalid {
		t.Run(raw, func(t *testing.T) {
			setHostedCheckoutEnvironment(t)
			t.Setenv("HOSTED_CHECKOUT_GENERIC_ORCHESTRATION_ENABLED", "true")
			t.Setenv("HOSTED_CHECKOUT_PROVIDER", "razorpay")
			t.Setenv("HOSTED_CHECKOUT_ROLLOUT_COHORTS", raw)
			if _, err := loadHostedCheckout(); err == nil {
				t.Fatalf("invalid hosted checkout rollout cohorts accepted: %s", raw)
			}
		})
	}
}

func TestHostedCheckoutRolloutProfilesLoadInPromotionOrder(t *testing.T) {
	profiles := []struct {
		file, application string
		purposes          int
		emit              bool
	}{
		{file: "00-dormant.env", purposes: 0, emit: false},
		{file: "10-internal-synthetic.env", application: "billmesh-synthetic", purposes: 2, emit: true},
		{file: "20-daybook-development-subscriptions.env", application: "daybook", purposes: 1, emit: true},
		{file: "30-daybook-development-all-paid.env", application: "daybook", purposes: 2, emit: true},
	}
	for _, profile := range profiles {
		t.Run(profile.file, func(t *testing.T) {
			setHostedCheckoutEnvironment(t)
			loadHostedCheckoutRolloutProfile(t, profile.file)
			configured, err := loadHostedCheckout()
			if err != nil {
				t.Fatal(err)
			}
			rollout := configured.EffectiveRollout()
			if rollout.EmitResponses != profile.emit {
				t.Fatalf("profile response emission = %t, want %t", rollout.EmitResponses, profile.emit)
			}
			if profile.purposes == 0 {
				if rollout.Cohorts == nil || len(rollout.Cohorts) != 0 {
					t.Fatalf("dormant profile cohorts = %+v", rollout.Cohorts)
				}
				return
			}
			if len(rollout.Cohorts) != 1 || rollout.Cohorts[0].Application != profile.application ||
				len(rollout.Cohorts[0].Purposes) != profile.purposes {
				t.Fatalf("profile cohort = %+v", rollout.Cohorts)
			}
		})
	}
}

func loadHostedCheckoutRolloutProfile(t *testing.T, name string) {
	t.Helper()
	path := filepath.Join("..", "..", "deploy", "hosted-checkout", "rollout", name)
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		if !ok {
			t.Fatalf("invalid rollout profile line %q", line)
		}
		t.Setenv(name, strings.Trim(value, "'"))
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
}

func setHostedCheckoutEnvironment(t *testing.T) {
	t.Helper()
	t.Setenv("HOSTED_CHECKOUT_ENABLED", "true")
	t.Setenv("HOSTED_CHECKOUT_BASE_URL", "https://checkout.billme.sh")
	t.Setenv("HOSTED_CHECKOUT_TOKEN_KEY", base64.RawURLEncoding.EncodeToString(make([]byte, 32)))
	t.Setenv("HOSTED_CHECKOUT_RETURN_URLS", `[{"application":"daybook","environment":"production","urls":["https://app.daybook.cloud/app/management/subscription/payment-success"]}]`)
}
