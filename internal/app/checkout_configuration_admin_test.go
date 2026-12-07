package app

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateCheckoutConfiguration(t *testing.T) {
	input := normalizeCheckoutConfiguration(productCheckoutConfigurationInput{
		Environment: " production ",
		BaseURL:     " https://checkout.example/ ",
		ReturnURLs: []string{
			" https://app.example/billing/success ",
			"https://app.example/billing/cancel",
		},
	})

	require.Equal(t, "production", input.Environment)
	require.Equal(t, "https://checkout.example", input.BaseURL)
	require.NoError(t, validateCheckoutConfiguration("example", input))
}

func TestValidateCheckoutConfigurationRejectsUnsafeOrDuplicateURLs(t *testing.T) {
	for name, urls := range map[string][]string{
		"empty":     {},
		"duplicate": {"https://app.example/return", "https://app.example/return"},
		"insecure":  {"http://app.example/return"},
	} {
		t.Run(name, func(t *testing.T) {
			err := validateCheckoutConfiguration("example", productCheckoutConfigurationInput{
				Environment: "production",
				BaseURL:     "https://checkout.example",
				ReturnURLs:  urls,
			})
			require.Error(t, err)
		})
	}
}

func TestValidateCheckoutConfigurationRejectsNonOriginOrUnnormalizedBaseURL(t *testing.T) {
	for _, baseURL := range []string{
		"", "http://checkout.example", "https://Checkout.example", "https://checkout.example/",
		"https://checkout.example/path", "https://user@checkout.example", "https://checkout.example?tenant=one",
	} {
		err := validateCheckoutConfiguration("example", productCheckoutConfigurationInput{
			Environment: "production", BaseURL: baseURL,
			ReturnURLs: []string{"https://app.example/return"},
		})
		require.Error(t, err, baseURL)
	}
	require.NoError(t, validateCheckoutConfiguration("example", productCheckoutConfigurationInput{
		Environment: "development", BaseURL: "http://localhost:8080",
		ReturnURLs: []string{"http://localhost:4200/return"},
	}))
}
