package app

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/tociva/billmesh/internal/checkout"
)

var checkoutReleaseIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// CheckoutWebConfig defines the two public HTTP authorities and the immutable
// checkout assets bundled into the Billmesh runtime image.
type CheckoutWebConfig struct {
	APIHost      string
	CheckoutHost string
	StaticDir    string
	AssetOrigin  string
	ReleaseID    string
	APIBaseURL   string
}

type checkoutWebRuntime struct {
	apiHost, checkoutHost             string
	staticDir, assetOrigin, releaseID string
	apiBaseURL                        string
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
	staticDir := strings.TrimSpace(config.StaticDir)
	if staticDir == "" {
		return errors.New("CHECKOUT_STATIC_DIR is required")
	}
	index, err := os.Stat(filepath.Join(staticDir, "index.html"))
	if err != nil || !index.Mode().IsRegular() {
		return errors.New("checkout index.html is unavailable")
	}
	assetOrigin, err := normalizedHTTPSOrigin(config.AssetOrigin)
	if err != nil {
		return errors.New("CHECKOUT_ASSET_ORIGIN must be an HTTPS origin")
	}
	apiBaseURL, err := normalizedHTTPOrigin(config.APIBaseURL)
	if err != nil {
		return errors.New("checkout API base URL must be an HTTP(S) origin")
	}
	if !checkoutReleaseIDPattern.MatchString(config.ReleaseID) {
		return errors.New("CHECKOUT_RELEASE_ID is invalid")
	}
	a.checkoutWeb = &checkoutWebRuntime{
		apiHost: apiHost, checkoutHost: checkoutHost, staticDir: staticDir,
		assetOrigin: assetOrigin, releaseID: config.ReleaseID, apiBaseURL: apiBaseURL,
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
			a.serveCheckoutWeb(w, r, true)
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
	matched := path == "/" || path == "/health.json" || path == "/config/config.json" || path == "/return-unavailable" || strings.HasPrefix(path, "/session/")
	if !matched && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		candidate := filepath.Join(a.checkoutWeb.staticDir, filepath.FromSlash(strings.TrimPrefix(path, "/")))
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			matched = true
		}
	}
	if matched {
		a.serveCheckoutWeb(w, r, false)
	}
	return matched
}

func (a *API) serveCheckoutWeb(w http.ResponseWriter, r *http.Request, strict bool) {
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
			"apiBaseUrl": a.checkoutWeb.apiBaseURL, "assetOrigins": []string{a.checkoutWeb.assetOrigin},
			"pollDelaysMs": []int{1000, 2000, 5000}, "releaseId": a.checkoutWeb.releaseID,
		})
		return
	}
	clean := filepath.Clean(filepath.FromSlash(strings.TrimPrefix(r.URL.Path, "/")))
	if clean != "." && !strings.HasPrefix(clean, "..") && !strings.Contains(clean, "\\") {
		candidate := filepath.Join(a.checkoutWeb.staticDir, clean)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			http.ServeFile(w, r, candidate)
			return
		}
	}
	if strict || r.URL.Path == "/" || r.URL.Path == "/return-unavailable" || strings.HasPrefix(r.URL.Path, "/session/") {
		http.ServeFile(w, r, filepath.Join(a.checkoutWeb.staticDir, "index.html"))
		return
	}
	http.NotFound(w, r)
}
