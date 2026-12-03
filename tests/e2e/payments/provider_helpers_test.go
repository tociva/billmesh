//go:build e2e

package payments_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tociva/billmesh/tests/testkit"
)

func e2ePool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	databaseURL := os.Getenv("BILLMESH_E2E_DATABASE_URL")
	if databaseURL == "" {
		t.Fatal("BILLMESH_E2E_DATABASE_URL is required")
	}
	pool, err := pgxpool.New(context.Background(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func setRazorpayBehavior(t *testing.T, h *testkit.HTTP, behavior map[string]any) {
	t.Helper()
	raw, err := json.Marshal(behavior)
	if err != nil {
		t.Fatal(err)
	}
	response, err := h.Client.Post(h.MockURL+"/test/razorpay/behavior", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(response.Body)
		t.Fatalf("set Razorpay behavior: status=%d body=%s", response.StatusCode, body)
	}
}
