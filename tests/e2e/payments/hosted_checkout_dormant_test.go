//go:build dormant

package payments_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tociva/billmesh/tests/testkit"
)

func TestTEST007HostedCheckoutDormantProfile(t *testing.T) {
	h := testkit.NewHTTP(t)
	token := h.IssueToken(t, testkit.Unique("dormant-checkout"), "daybook", []string{"billing:read", "billing:write"}, nil)

	status, raw, _ := h.JSONWithHeaders(t, http.MethodPost, "/v1/credit-pack-purchases", map[string]any{}, token, http.Header{
		"Idempotency-Key": []string{testkit.Unique("dormant-checkout")},
	})
	if status != http.StatusServiceUnavailable {
		t.Fatalf("dormant checkout creation status = %d, want %d: %s", status, http.StatusServiceUnavailable, raw)
	}
	var response struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(raw, &response); err != nil || response.Code != "checkout_not_configured" {
		t.Fatalf("dormant checkout response must fail closed: %s", raw)
	}

	status, _, headers := h.JSONWithHeaders(t, http.MethodOptions, "/v1/hosted-checkout/session", nil, "", http.Header{
		"Origin": []string{"https://checkout.billme.sh"},
	})
	if status != http.StatusNoContent || headers.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("dormant hosted UI preflight status=%d allow-origin=%q", status, headers.Get("Access-Control-Allow-Origin"))
	}

	databaseURL := os.Getenv("BILLMESH_E2E_DATABASE_URL")
	pool, err := pgxpool.New(context.Background(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var tableReady bool
	var sessions int
	if err := pool.QueryRow(context.Background(), `SELECT to_regclass('billmesh.checkout_sessions') IS NOT NULL`).Scan(&tableReady); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM billmesh.checkout_sessions`).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if !tableReady || sessions != 0 {
		t.Fatalf("dormant schema ready=%t checkout sessions=%d, want ready schema with no emitted sessions", tableReady, sessions)
	}
}
