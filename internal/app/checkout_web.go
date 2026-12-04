package app

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/tociva/billmesh/internal/checkout"
)

var checkoutReleaseIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// CheckoutWebConfig defines the isolated checkout authority and the public
// asset origin accepted for future merchant branding. Checkout HTML, CSS, and
// JavaScript are embedded in the Go binary.
type CheckoutWebConfig struct {
	APIHost      string
	CheckoutHost string
	AssetOrigin  string
	ReleaseID    string
}

type checkoutWebRuntime struct {
	apiHost, checkoutHost  string
	assetOrigin, releaseID string
}

func (a *API) ConfigureCheckoutWeb(config CheckoutWebConfig) error {
	if a.hostedCheckout == nil {
		return errors.New("checkout web requires hosted checkout configuration")
	}
	apiHost, err := normalizeConfiguredHost(config.APIHost)
	if err != nil {
		return errors.New("BILLMESH_API_PUBLIC_HOST must be a normalized hostname")
	}
	checkoutHost, err := normalizeConfiguredHost(config.CheckoutHost)
	if err != nil || checkoutHost == "" {
		return errors.New("BILLMESH_CHECKOUT_PUBLIC_HOST must be a normalized hostname")
	}
	if apiHost != "" && apiHost == checkoutHost {
		return errors.New("API and checkout public hosts must be different")
	}
	assetOrigin, err := normalizedHTTPSOrigin(config.AssetOrigin)
	if err != nil {
		return errors.New("CHECKOUT_ASSET_ORIGIN must be an HTTPS origin")
	}
	if !checkoutReleaseIDPattern.MatchString(config.ReleaseID) {
		return errors.New("CHECKOUT_RELEASE_ID is invalid")
	}
	a.checkoutWeb = &checkoutWebRuntime{
		apiHost: apiHost, checkoutHost: checkoutHost, assetOrigin: assetOrigin, releaseID: config.ReleaseID,
	}
	return nil
}

func normalizeConfiguredHost(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if raw != strings.ToLower(raw) || strings.ContainsAny(raw, "/\\@ ") {
		return "", errors.New("host is not normalized")
	}
	parsed, err := url.Parse("https://" + raw)
	if err != nil || parsed.Hostname() != raw || parsed.Port() != "" {
		return "", errors.New("host is invalid")
	}
	return raw, nil
}

func normalizedHTTPSOrigin(raw string) (string, error) {
	origin, err := normalizedHTTPOrigin(raw)
	if err != nil || !strings.HasPrefix(origin, "https://") {
		return "", errors.New("origin must use HTTPS")
	}
	return origin, nil
}

func normalizedHTTPOrigin(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	parsed, err := url.Parse(raw)
	if err != nil || !parsed.IsAbs() || parsed.Host == "" || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("origin is invalid")
	}
	if parsed.Scheme != "https" && !(parsed.Scheme == "http" && (parsed.Hostname() == "localhost" || parsed.Hostname() == "127.0.0.1" || parsed.Hostname() == "api")) {
		return "", errors.New("origin scheme is invalid")
	}
	return raw, nil
}

func requestHostname(r *http.Request) string {
	host := strings.TrimSpace(strings.ToLower(r.Host))
	if parsed, _, err := net.SplitHostPort(host); err == nil {
		host = parsed
	}
	return strings.TrimSuffix(host, ".")
}

func (a *API) routePublicHosts(api http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := requestHostname(r)
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
			if a.checkoutWeb.apiHost == "" || host == a.checkoutWeb.apiHost || host == "localhost" || net.ParseIP(host) != nil {
				api.ServeHTTP(w, r)
				return
			}
			http.Error(w, "unrecognized probe host", http.StatusMisdirectedRequest)
			return
		}
		if a.checkoutWeb.apiHost == "" {
			if a.serveCheckoutWebIfMatched(w, r) {
				return
			}
			api.ServeHTTP(w, r)
			return
		}
		switch host {
		case a.checkoutWeb.apiHost:
			api.ServeHTTP(w, r)
		case a.checkoutWeb.checkoutHost:
			if isHostedCheckoutAPIRequest(r) {
				api.ServeHTTP(w, r)
				return
			}
			for _, prefix := range []string{"/v1/", "/api/", "/docs", "/openapi.yaml"} {
				if strings.HasPrefix(r.URL.Path, prefix) {
					http.NotFound(w, r)
					return
				}
			}
			a.serveCheckoutWeb(w, r)
		default:
			http.Error(w, "unrecognized public host", http.StatusMisdirectedRequest)
		}
	})
}

func isHostedCheckoutAPIRequest(r *http.Request) bool {
	switch r.URL.Path {
	case "/v1/hosted-checkout/session", "/v1/hosted-checkout/session/status", "/v1/hosted-checkout/session/launch", "/v1/hosted-checkout/session/cancel":
		return true
	default:
		return false
	}
}

func (a *API) serveCheckoutWebIfMatched(w http.ResponseWriter, r *http.Request) bool {
	if isHostedCheckoutAPIRequest(r) {
		return false
	}
	path := r.URL.Path
	matched := path == "/health.json" || path == "/config/config.json" || path == "/return-unavailable" ||
		strings.HasPrefix(path, "/session/") || strings.HasPrefix(path, "/assets/")
	if matched {
		a.serveCheckoutWeb(w, r)
	}
	return matched
}

func (a *API) serveCheckoutWeb(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := checkout.ApplyHostedSecurityHeaders(w.Header(), checkout.AdapterBrowserPolicy{
		ScriptOrigins:  []string{"https://checkout.razorpay.com"},
		FrameOrigins:   []string{"https://api.razorpay.com", "https://checkout.razorpay.com"},
		ImageOrigins:   []string{a.checkoutWeb.assetOrigin, "https://cdn.razorpay.com"},
		ConnectOrigins: []string{"https://api.razorpay.com"},
	}); err != nil {
		http.Error(w, "secure checkout unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.URL.Path == "/health.json" {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "releaseId": a.checkoutWeb.releaseID})
		return
	}
	if a.hostedCheckout == nil || !a.hostedCheckout.serveUI {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == "/config/config.json" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"apiBaseUrl": a.hostedCheckout.baseURL, "assetOrigins": []string{a.checkoutWeb.assetOrigin},
			"pollDelaysMs": []int{1000, 2000, 5000}, "releaseId": a.checkoutWeb.releaseID,
		})
		return
	}
	if strings.HasPrefix(r.URL.Path, "/assets/") {
		checkoutStaticHandler.ServeHTTP(w, r)
		return
	}
	templateName := ""
	switch {
	case strings.HasPrefix(r.URL.Path, "/session/"):
		templateName = "checkout.html"
	case r.URL.Path == "/return-unavailable":
		templateName = "return-unavailable.html"
	default:
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	if err := checkoutWebTemplates.ExecuteTemplate(w, templateName, checkoutWebTemplateData{ReleaseID: a.checkoutWeb.releaseID}); err != nil {
		a.log.Error("render checkout page", "error", err)
	}
}
