//go:build hosted_web_rollback_seed || hosted_web_rollback_drain

package payments_test

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type webRollbackEvidence struct {
	Organization   string `json:"organization"`
	PurchaseID     string `json:"purchase_id"`
	CheckoutOrigin string `json:"checkout_origin"`
	CheckoutPath   string `json:"checkout_path"`
	CheckoutToken  string `json:"checkout_token"`
}

func assertWebRollbackRelease(t *testing.T, checkoutWeb, releaseID, checkoutPath, publicOrigin string) {
	t.Helper()
	configRaw, configHeaders := readWebRollbackResource(t, checkoutWeb+"/config/config.json")
	var config struct {
		ReleaseID string `json:"releaseId"`
	}
	if err := json.Unmarshal(configRaw, &config); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(configRaw), "apiBaseUrl") || config.ReleaseID != releaseID || configHeaders.Get("Cache-Control") != "no-store" {
		t.Fatalf("checkout release config release=%q cache=%q body=%s", config.ReleaseID, configHeaders.Get("Cache-Control"), configRaw)
	}
	page, headers := readWebRollbackResourceWithHost(t, checkoutWeb+checkoutPath, strings.TrimPrefix(publicOrigin, "https://"))
	if !strings.Contains(string(page), `<h1 id="checkout-title">Secure checkout</h1>`) || !strings.Contains(string(page), "/assets/checkout-launch.js") ||
		strings.Contains(string(page), "billmesh-checkout-root") {
		t.Fatalf("issued checkout path did not serve the embedded Go checkout page: %s", page)
	}
	if headers.Get("Cache-Control") != "no-store" || headers.Get("Referrer-Policy") != "no-referrer" ||
		headers.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("checkout rollback headers are unsafe: %v", headers)
	}
}

func readWebRollbackResource(t *testing.T, target string) ([]byte, http.Header) {
	return readWebRollbackResourceWithHost(t, target, "")
}

func readWebRollbackResourceWithHost(t *testing.T, target, host string) ([]byte, http.Header) {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	request, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	if host != "" {
		request.Host = host
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status=%d body=%s", target, response.StatusCode, raw)
	}
	return raw, response.Header
}

func writeWebRollbackEvidence(t *testing.T, evidence webRollbackEvidence) {
	t.Helper()
	path := os.Getenv("HOSTED_CHECKOUT_ROLLBACK_EVIDENCE")
	if path == "" {
		t.Fatal("HOSTED_CHECKOUT_ROLLBACK_EVIDENCE is required")
	}
	raw, err := json.Marshal(evidence)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(temporary, path); err != nil {
		t.Fatal(err)
	}
}

func readWebRollbackEvidence(t *testing.T) webRollbackEvidence {
	t.Helper()
	path := os.Getenv("HOSTED_CHECKOUT_ROLLBACK_EVIDENCE")
	if path == "" {
		t.Fatal("HOSTED_CHECKOUT_ROLLBACK_EVIDENCE is required")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var evidence webRollbackEvidence
	if err := json.Unmarshal(raw, &evidence); err != nil {
		t.Fatal(err)
	}
	if evidence.Organization == "" || evidence.PurchaseID == "" || evidence.CheckoutOrigin == "" || evidence.CheckoutPath == "" || evidence.CheckoutToken == "" {
		t.Fatal("hosted web rollback evidence is incomplete")
	}
	return evidence
}
