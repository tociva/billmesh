package checkout

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestHostedResponseHeadersUseOnlyActiveAdapterOrigins(t *testing.T) {
	policies := map[string]AdapterBrowserPolicy{
		"razorpay": {
			ScriptOrigins:  []string{"https://checkout.razorpay.com"},
			FrameOrigins:   []string{"https://api.razorpay.com"},
			ImageOrigins:   []string{"https://cdn.razorpay.com"},
			ConnectOrigins: []string{"https://api.razorpay.com"},
		},
		"stripe": {
			ScriptOrigins:  []string{"https://js.stripe.com"},
			FrameOrigins:   []string{"https://hooks.stripe.com"},
			ConnectOrigins: []string{"https://api.stripe.com"},
		},
		"none": {},
	}
	for name, policy := range policies {
		t.Run(name, func(t *testing.T) {
			response := httptest.NewRecorder()
			if err := ApplyHostedSecurityHeaders(response.Header(), policy); err != nil {
				t.Fatal(err)
			}
			if response.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("checkout response can be cached")
			}
			if response.Header().Get("Referrer-Policy") != "no-referrer" {
				t.Fatal("checkout response can leak its token through Referer")
			}
			if response.Header().Get("X-Frame-Options") != "DENY" {
				t.Fatal("checkout response can be framed")
			}
			csp := response.Header().Get("Content-Security-Policy")
			for _, required := range []string{"default-src 'none'", "frame-ancestors 'none'", "base-uri 'none'", "object-src 'none'"} {
				if !strings.Contains(csp, required) {
					t.Fatalf("CSP %q omitted %q", csp, required)
				}
			}
			if name != "razorpay" && strings.Contains(csp, "razorpay.com") {
				t.Fatalf("inactive Razorpay origin leaked into %s CSP: %s", name, csp)
			}
			if name != "stripe" && strings.Contains(csp, "stripe.com") {
				t.Fatalf("inactive Stripe origin leaked into %s CSP: %s", name, csp)
			}
			ApplyTerminalStorageClear(response.Header())
			if !strings.Contains(response.Header().Get("Clear-Site-Data"), "storage") {
				t.Fatal("terminal response did not clear persistent browser storage")
			}
		})
	}
}

func TestCheckoutTelemetryAndProviderMetadataExcludeTokensAndCredentials(t *testing.T) {
	token := "v1.opaque-handle.authenticator"
	credential := "provider-secret-value"
	input := "request https://checkout.billme.sh/session/" + token + " failed with " + credential
	for _, channel := range []string{"log", "metric", "trace", "support_export", "analytics"} {
		safe := RedactCheckoutTelemetry(input, token, credential)
		if strings.Contains(safe, token) || strings.Contains(safe, credential) {
			t.Fatalf("%s leaked checkout security material: %s", channel, safe)
		}
	}
	metadata, err := SafeProviderMetadata(uuid.New(), uuid.New())
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range metadata {
		if strings.Contains(key, "token") || strings.Contains(value, token) || strings.Contains(value, credential) {
			t.Fatalf("provider metadata leaked checkout security material: %#v", metadata)
		}
	}
	if err := ValidateReturnDoesNotContainToken("https://app.example/return?checkout="+token, token); err == nil {
		t.Fatal("return URL containing checkout token was accepted")
	}
}

func TestProviderBrowserRequestReceivesNoCheckoutReferer(t *testing.T) {
	request, err := NewProviderBrowserRequest(http.MethodGet, "https://checkout.razorpay.com/launch")
	if err != nil {
		t.Fatal(err)
	}
	if request.Referer() != "" || request.Header.Get("Referer") != "" {
		t.Fatalf("provider request received checkout Referer: %q", request.Referer())
	}
	response := httptest.NewRecorder()
	if err := ApplyHostedSecurityHeaders(response.Header(), AdapterBrowserPolicy{
		ScriptOrigins: []string{"https://checkout.razorpay.com"},
	}); err != nil {
		t.Fatal(err)
	}
	if response.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("browser policy does not suppress provider Referer")
	}
}
