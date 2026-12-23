package products

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const DefaultCheckoutAccentColor = "#3157D5"

var checkoutAccentColorPattern = regexp.MustCompile(`^#[0-9A-F]{6}$`)

// CheckoutBranding is the product-owned identity rendered by hosted checkout
// and mapped into provider checkout presentation. It contains presentation
// data only; provider and legal merchant identities remain separate.
type CheckoutBranding struct {
	DisplayName string  `json:"display_name"`
	LogoURL     *string `json:"logo_url"`
	AccentColor string  `json:"accent_color"`
}

// NormalizeCheckoutBranding applies safe product defaults and canonicalizes
// values before they are returned by the catalogue or snapshotted by checkout.
func NormalizeCheckoutBranding(productName string, branding CheckoutBranding) CheckoutBranding {
	branding.DisplayName = strings.TrimSpace(branding.DisplayName)
	if branding.DisplayName == "" {
		branding.DisplayName = strings.TrimSpace(productName)
	}
	branding.AccentColor = strings.ToUpper(strings.TrimSpace(branding.AccentColor))
	if branding.AccentColor == "" {
		branding.AccentColor = DefaultCheckoutAccentColor
	}
	if branding.LogoURL != nil {
		value := strings.TrimSpace(*branding.LogoURL)
		if value == "" {
			branding.LogoURL = nil
		} else {
			branding.LogoURL = &value
		}
	}
	return branding
}

func ValidateCheckoutBranding(productName string, branding CheckoutBranding) error {
	branding = NormalizeCheckoutBranding(productName, branding)
	if length := len([]rune(branding.DisplayName)); length < 1 || length > 80 {
		return errors.New("checkout branding display_name must contain between 1 and 80 characters")
	}
	if !checkoutAccentColorPattern.MatchString(branding.AccentColor) {
		return errors.New("checkout branding accent_color must be a six-digit hexadecimal color")
	}
	if contrast := checkoutAccentContrast(branding.AccentColor); contrast < 3 {
		return fmt.Errorf("checkout branding accent_color must have at least 3:1 contrast against white (got %.2f:1)", contrast)
	}
	if branding.LogoURL == nil {
		return nil
	}
	if len(*branding.LogoURL) > 2048 {
		return errors.New("checkout branding logo_url is too long")
	}
	parsed, err := url.Parse(*branding.LogoURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" || parsed.Opaque != "" {
		return errors.New("checkout branding logo_url must be an absolute HTTPS URL without credentials or a fragment")
	}
	if parsed.Host != strings.ToLower(parsed.Host) || strings.ContainsAny(*branding.LogoURL, "\\\r\n\t '") {
		return errors.New("checkout branding logo_url must use a normalized lowercase host")
	}
	for _, character := range parsed.Hostname() {
		if character > 127 {
			return errors.New("checkout branding logo_url host must use normalized ASCII")
		}
	}
	for _, label := range strings.Split(parsed.Hostname(), ".") {
		if label == "" || strings.HasPrefix(label, "xn--") {
			return errors.New("checkout branding logo_url host is ambiguous")
		}
	}
	return nil
}

func checkoutAccentContrast(color string) float64 {
	channels := make([]float64, 0, 3)
	for offset := 1; offset < len(color); offset += 2 {
		value, _ := strconv.ParseUint(color[offset:offset+2], 16, 8)
		channel := float64(value) / 255
		if channel <= 0.03928 {
			channel /= 12.92
		} else {
			channel = math.Pow((channel+0.055)/1.055, 2.4)
		}
		channels = append(channels, channel)
	}
	luminance := 0.2126*channels[0] + 0.7152*channels[1] + 0.0722*channels[2]
	return 1.05 / (luminance + 0.05)
}
