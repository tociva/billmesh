package app

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateCheckoutConfiguration(t *testing.T) {
	input := normalizeCheckoutConfiguration(productCheckoutConfigurationInput{
		Environment: " production ",
		ReturnURLs: []string{
			" https://app.example/billing/success ",
			"https://app.example/billing/cancel",
		},
	})

	require.Equal(t, "production", input.Environment)
	require.NoError(t, validateCheckoutConfiguration("example", "https://checkout.billme.sh/return-unavailable", input))
}

func TestValidateCheckoutConfigurationRejectsUnsafeOrDuplicateURLs(t *testing.T) {
	for name, urls := range map[string][]string{
		"empty":     {},
		"duplicate": {"https://app.example/return", "https://app.example/return"},
		"insecure":  {"http://app.example/return"},
	} {
		t.Run(name, func(t *testing.T) {
			err := validateCheckoutConfiguration("example", "https://checkout.billme.sh/return-unavailable", productCheckoutConfigurationInput{
				Environment: "production",
				ReturnURLs:  urls,
			})
			require.Error(t, err)
		})
	}
}
