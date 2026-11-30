package checkout

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/google/uuid"
)

var (
	tokenPathPattern  = regexp.MustCompile(`(?i)(/session/)[A-Za-z0-9._~-]+`)
	tokenValuePattern = regexp.MustCompile(`v[0-9]+\.[A-Za-z0-9_-]{43}\.[A-Za-z0-9_-]{43}`)
)

type AdapterBrowserPolicy struct {
	ScriptOrigins  []string
	FrameOrigins   []string
	ImageOrigins   []string
	StyleOrigins   []string
	ConnectOrigins []string
}

func (p AdapterBrowserPolicy) Validate() error {
	for directive, origins := range map[string][]string{
		"script-src": p.ScriptOrigins, "frame-src": p.FrameOrigins,
		"img-src": p.ImageOrigins, "style-src": p.StyleOrigins,
		"connect-src": p.ConnectOrigins,
	} {
		seen := make(map[string]struct{}, len(origins))
		for _, origin := range origins {
			if err := validateCSPOrigin(origin); err != nil {
				return errors.New(directive + " contains an invalid provider origin")
			}
			if _, exists := seen[origin]; exists {
				return errors.New(directive + " contains a duplicate provider origin")
			}
			seen[origin] = struct{}{}
		}
	}
	return nil
}

func (p AdapterBrowserPolicy) ContentSecurityPolicy() (string, error) {
	if err := p.Validate(); err != nil {
		return "", err
	}
	directives := []string{
		"default-src 'none'",
		"base-uri 'none'",
		"form-action 'none'",
		"frame-ancestors 'none'",
		"object-src 'none'",
		"script-src " + cspSources([]string{"'self'"}, p.ScriptOrigins),
		"frame-src " + cspSources(nil, p.FrameOrigins),
		"img-src " + cspSources([]string{"'self'", "data:"}, p.ImageOrigins),
		"style-src " + cspSources([]string{"'self'"}, p.StyleOrigins),
		"connect-src " + cspSources([]string{"'self'"}, p.ConnectOrigins),
		"font-src 'self'",
		"media-src 'none'",
		"manifest-src 'none'",
		"worker-src 'none'",
	}
	return strings.Join(directives, "; "), nil
}

// ApplyHostedSecurityHeaders applies to HTML, JSON, redirects, and errors on
// the token-bearing checkout origin.
func ApplyHostedSecurityHeaders(header http.Header, policy AdapterBrowserPolicy) error {
	if header == nil {
		return errors.New("checkout response headers are required")
	}
	csp, err := policy.ContentSecurityPolicy()
	if err != nil {
		return err
	}
	header.Set("Cache-Control", "no-store")
	header.Set("Pragma", "no-cache")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("Content-Security-Policy", csp)
	header.Set("X-Frame-Options", "DENY")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
	header.Set("Cross-Origin-Opener-Policy", "same-origin")
	header.Set("Cross-Origin-Resource-Policy", "same-origin")
	return nil
}

// ApplyTerminalStorageClear removes browser caches, cookies, and persistent
// storage when a checkout reaches a terminal page. Checkout code must not write
// the bearer token or provider result to local/session storage in the first
// place.
func ApplyTerminalStorageClear(header http.Header) {
	header.Set("Clear-Site-Data", `"cache", "cookies", "storage"`)
}

func validateCSPOrigin(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil ||
		(parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("CSP origin must be an HTTPS origin")
	}
	if parsed.Host != strings.ToLower(parsed.Host) || !isNormalizedASCIIHost(parsed.Hostname()) {
		return errors.New("CSP origin host must be normalized")
	}
	if strings.ContainsAny(raw, ";\r\n\t '") || strings.Contains(raw, "*") {
		return errors.New("CSP origin contains prohibited characters")
	}
	return nil
}

func cspSources(base, extra []string) string {
	values := append(append([]string(nil), base...), extra...)
	if len(values) == 0 {
		return "'none'"
	}
	sort.Strings(values)
	return strings.Join(values, " ")
}

// RedactCheckoutTelemetry strips bearer handles and known secrets before data
// enters logs, metrics, traces, support exports, or analytics.
func RedactCheckoutTelemetry(value string, secrets ...string) string {
	redacted := tokenPathPattern.ReplaceAllString(value, `${1}[redacted]`)
	redacted = tokenValuePattern.ReplaceAllString(redacted, "[redacted]")
	for _, secret := range secrets {
		if secret != "" {
			redacted = strings.ReplaceAll(redacted, secret, "[redacted]")
		}
	}
	return redacted
}

// SafeProviderMetadata constructs the only checkout correlation values allowed
// in provider metadata. It accepts Billmesh IDs, never a bearer token.
func SafeProviderMetadata(sessionID, paymentID uuid.UUID) (map[string]string, error) {
	if sessionID == uuid.Nil || paymentID == uuid.Nil {
		return nil, errors.New("provider metadata requires Billmesh session and payment IDs")
	}
	return map[string]string{
		"billmesh_session_id": sessionID.String(),
		"billmesh_payment_id": paymentID.String(),
	}, nil
}

// ValidateReturnDoesNotContainToken prevents accidental token propagation into
// application success or cancellation URLs.
func ValidateReturnDoesNotContainToken(destination, token string) error {
	if token == "" {
		return errors.New("checkout token is required for leak validation")
	}
	if strings.Contains(destination, token) || tokenPathPattern.MatchString(destination) {
		return errors.New("application return URL contains checkout token material")
	}
	return nil
}

// NewProviderBrowserRequest creates a browser-facing provider request model
// without a Referer header. The response Referrer-Policy provides the browser
// enforcement; this guard also protects server-created launch requests.
func NewProviderBrowserRequest(method, target string) (*http.Request, error) {
	request, err := http.NewRequest(method, target, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Del("Referer")
	request.Header.Del("Referrer")
	return request, nil
}
