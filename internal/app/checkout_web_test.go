package app

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func configuredCheckoutWebAPI(t *testing.T) (*API, http.Handler, *bytes.Buffer) {
	t.Helper()
	staticDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(staticDir, "index.html"), []byte("<!doctype html><title>checkout</title>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staticDir, "main.js"), []byte("console.log('checkout')"), 0o600); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	api := NewAPI(nil, nil, slog.New(slog.NewTextHandler(&logs, nil)))
	api.hostedCheckout = &hostedCheckoutRuntime{baseURL: "https://checkout.billme.sh", serveUI: true}
	if err := api.ConfigureCheckoutWeb(CheckoutWebConfig{
		APIHost: "api.billme.sh", CheckoutHost: "checkout.billme.sh", StaticDir: staticDir,
		AssetOrigin: "https://assets.billme.sh", ReleaseID: "revision-1", APIBaseURL: "https://checkout.billme.sh",
	}); err != nil {
		t.Fatal(err)
	}
	return api, api.Handler(), &logs
}

func checkoutRequest(handler http.Handler, method, host, path string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, "https://"+host+path, nil)
	request.Host = host
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestCheckoutWebHostRoutingAndRuntimeConfiguration(t *testing.T) {
	_, handler, _ := configuredCheckoutWebAPI(t)

	page := checkoutRequest(handler, http.MethodGet, "checkout.billme.sh", "/session/v1.secret.handle")
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "checkout") {
		t.Fatalf("checkout page status=%d body=%s", page.Code, page.Body.String())
	}
	for _, header := range []string{"Content-Security-Policy", "Referrer-Policy", "X-Frame-Options", "Cross-Origin-Opener-Policy"} {
		if page.Header().Get(header) == "" {
			t.Fatalf("checkout response is missing %s", header)
		}
	}
	if page.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("checkout cache policy=%q", page.Header().Get("Cache-Control"))
	}

	configResponse := checkoutRequest(handler, http.MethodGet, "checkout.billme.sh", "/config/config.json")
	var config map[string]any
	if err := json.Unmarshal(configResponse.Body.Bytes(), &config); err != nil {
		t.Fatal(err)
	}
	if config["apiBaseUrl"] != "https://checkout.billme.sh" || config["releaseId"] != "revision-1" {
		t.Fatalf("unexpected checkout config: %#v", config)
	}

	if response := checkoutRequest(handler, http.MethodGet, "checkout.billme.sh", "/v1/public/catalog"); response.Code != http.StatusNotFound {
		t.Fatalf("checkout host exposed public API: %d", response.Code)
	}
	if response := checkoutRequest(handler, http.MethodGet, "checkout.billme.sh", "/v1/hosted-checkout/session"); response.Code != http.StatusUnauthorized {
		t.Fatalf("checkout session endpoint status=%d", response.Code)
	}
	if response := checkoutRequest(handler, http.MethodGet, "api.billme.sh", "/session/token"); response.Code != http.StatusNotFound {
		t.Fatalf("API host exposed checkout SPA: %d", response.Code)
	}
	if response := checkoutRequest(handler, http.MethodGet, "unknown.billme.sh", "/"); response.Code != http.StatusMisdirectedRequest {
		t.Fatalf("unknown host status=%d", response.Code)
	}
	if response := checkoutRequest(handler, http.MethodGet, "checkout.billme.sh", "/healthz"); response.Code != http.StatusMisdirectedRequest {
		t.Fatalf("checkout public host exposed internal probe: %d", response.Code)
	}
	if response := checkoutRequest(handler, http.MethodGet, "127.0.0.1:8080", "/healthz"); response.Code != http.StatusOK {
		t.Fatalf("probe status=%d", response.Code)
	}
}

func TestCheckoutWebRequestLogRedactsBearerPath(t *testing.T) {
	_, handler, logs := configuredCheckoutWebAPI(t)
	raw := "v1.AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA.BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
	response := checkoutRequest(handler, http.MethodGet, "checkout.billme.sh", "/session/"+raw)
	if response.Code != http.StatusOK {
		t.Fatalf("checkout page status=%d", response.Code)
	}
	if strings.Contains(logs.String(), raw) || !strings.Contains(logs.String(), "/session/[redacted]") {
		t.Fatalf("checkout request log was not safely redacted: %s", logs.String())
	}
}

func TestCheckoutWebConfigurationRejectsSharedPublicHost(t *testing.T) {
	api := NewAPI(nil, nil, nil)
	api.hostedCheckout = &hostedCheckoutRuntime{baseURL: "https://checkout.billme.sh", serveUI: true}
	staticDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(staticDir, "index.html"), []byte("index"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := api.ConfigureCheckoutWeb(CheckoutWebConfig{
		APIHost: "checkout.billme.sh", CheckoutHost: "checkout.billme.sh", StaticDir: staticDir,
		AssetOrigin: "https://assets.billme.sh", ReleaseID: "revision-1", APIBaseURL: "https://checkout.billme.sh",
	})
	if err == nil || !strings.Contains(err.Error(), "must be different") {
		t.Fatalf("shared public host should be rejected, got %v", err)
	}
}
