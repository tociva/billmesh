//go:build performance

package performance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tociva/billmesh/tests/testkit"
)

type fixture struct {
	base, mock, database, token, account, creditPack string
	client                                           *http.Client
	wallets                                          []string
	tokens                                           []string
	sequence                                         atomic.Uint64
}

func BenchmarkPerformancePlan(b *testing.B) {
	f := newFixture(b)
	cases := append(testkit.Cases(b, "PERF", "P"), testkit.OptionalCases(b, "LIVE", "P")...)
	for _, tc := range cases {
		tc := tc
		b.Run(tc.ID, func(b *testing.B) {
			switch tc.ID {
			case "PERF-001":
				benchmarkReservations(b, f, false)
			case "PERF-002":
				benchmarkReservations(b, f, true)
			case "PERF-003":
				benchmarkIndependentWallets(b, f)
			case "PERF-004":
				benchmarkUsageBatches(b, f)
			case "PERF-005":
				benchmarkBalanceDuringMetering(b, f)
			case "PERF-006":
				benchmarkSSEConnections(b, f, false)
			case "PERF-007":
				benchmarkSlowWebhookIsolation(b, f)
			case "PERF-008", "PERF-009", "PERF-010", "PERF-011":
				b.Skip("requires an external fault-injection runner with service lifecycle control")
			case "PERF-012":
				benchmarkLedgerReconciliation(b, f)
			case "PERF-013":
				benchmarkReservationAndSettlement(b, f)
			case "PERF-014":
				benchmarkRazorpayOrders(b, f)
			case "PERF-015":
				benchmarkRazorpayCapturedWebhooks(b, f)
			case "PERF-016":
				benchmarkHostedCheckoutCreation(b, f)
			case "PERF-017":
				benchmarkHostedCheckoutReadsLaunchAndPolling(b, f)
			case "PERF-018":
				benchmarkHostedCheckoutWebhookBurst(b, f)
			case "PERF-019":
				benchmarkHostedCheckoutExpiry(b, f)
			case "PERF-020":
				benchmarkHostedCheckoutReconciliation(b, f)
			case "LIVE-017":
				benchmarkSSEConnections(b, f, true)
			default:
				b.Fatalf("no performance implementation for %s", tc.ID)
			}
		})
	}
}

func newFixture(b *testing.B) *fixture {
	b.Helper()
	base := strings.TrimRight(os.Getenv("BILLMESH_BASE_URL"), "/")
	mock := strings.TrimRight(os.Getenv("MOCK_SERVER_URL"), "/")
	database := os.Getenv("DATABASE_URL")
	if base == "" || mock == "" || database == "" {
		b.Fatal("BILLMESH_BASE_URL, MOCK_SERVER_URL, and DATABASE_URL are required")
	}
	transport := &http.Transport{MaxIdleConns: 128, MaxIdleConnsPerHost: 128, MaxConnsPerHost: 128, IdleConnTimeout: 30 * time.Second, ResponseHeaderTimeout: 5 * time.Second}
	f := &fixture{base: base, mock: mock, database: database, client: &http.Client{Transport: transport, Timeout: 10 * time.Second}}
	b.Cleanup(transport.CloseIdleConnections)
	f.token = f.issueToken(b, "performance-0")
	f.account = f.create(b, http.MethodPost, "/v1/accounts", map[string]any{"name": "Performance Account", "external_ref": f.unique("account")})
	product := f.productID(b, "daybook")
	f.creditPack = f.creditPackID(b, "daybook")
	for i := range 8 {
		account := f.account
		if i > 0 {
			org := fmt.Sprintf("performance-%d", i)
			f.token = f.issueToken(b, org)
			account = f.create(b, http.MethodPost, "/v1/accounts", map[string]any{"name": fmt.Sprintf("Performance Account %d", i+1), "external_ref": f.unique("account")})
		}
		wallet := f.create(b, http.MethodPost, "/v1/wallets", map[string]any{"account_id": account, "product_id": product})
		f.require(b, http.StatusOK, http.MethodPost, "/v1/wallets/"+wallet+"/grants", map[string]any{"source": "performance", "operation_ref": f.unique("grant"), "amount": int64(1_000_000_000)})
		f.wallets = append(f.wallets, wallet)
		f.tokens = append(f.tokens, f.token)
	}
	f.token = f.tokens[0]
	return f
}

func benchmarkReservations(b *testing.B, f *fixture, parallel bool) {
	var reservationsMu sync.Mutex
	reservations := make([]string, 0, b.N)
	run := func() error {
		id, err := f.reserve(f.wallets[0], 1)
		if err != nil {
			return err
		}
		reservationsMu.Lock()
		reservations = append(reservations, id)
		reservationsMu.Unlock()
		return nil
	}
	benchmarkRequests(b, parallel, run)
	for _, id := range reservations {
		f.require(b, http.StatusOK, http.MethodPost, "/v1/reservations/"+id+"/release", nil)
	}
}

func benchmarkIndependentWallets(b *testing.B, f *fixture) {
	var next atomic.Uint64
	benchmarkRequests(b, true, func() error {
		index := next.Add(1) % uint64(len(f.wallets))
		wallet, token := f.wallets[index], f.tokens[index]
		id, err := f.reserveWithToken(wallet, token, 1)
		if err != nil {
			return err
		}
		return f.expectWithToken(token, http.StatusOK, http.MethodPost, "/v1/reservations/"+id+"/release", nil)
	})
}

func benchmarkUsageBatches(b *testing.B, f *fixture) {
	benchmarkRequests(b, false, func() error {
		reservation, err := f.reserve(f.wallets[0], 1)
		if err != nil {
			return err
		}
		events := make([]map[string]any, 10)
		for i := range events {
			events[i] = map[string]any{"event_id": f.unique("usage"), "reservation_id": reservation, "meter": "workflow.execution", "quantity": 0, "application": "daybook"}
		}
		if err := f.expect(http.StatusAccepted, http.MethodPost, "/v1/usage-events", events); err != nil {
			return err
		}
		return f.expect(http.StatusOK, http.MethodPost, "/v1/reservations/"+reservation+"/release", nil)
	})
}

func benchmarkBalanceDuringMetering(b *testing.B, f *fixture) {
	reservation, err := f.reserve(f.wallets[0], 1)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = f.expect(http.StatusOK, http.MethodPost, "/v1/reservations/"+reservation+"/release", nil) })
	benchmarkRequests(b, true, func() error {
		if err := f.expect(http.StatusAccepted, http.MethodPost, "/v1/usage-events", map[string]any{"event_id": f.unique("meter"), "reservation_id": reservation, "meter": "workflow.execution", "quantity": 0, "application": "daybook"}); err != nil {
			return err
		}
		return f.expect(http.StatusOK, http.MethodGet, "/v1/wallets/"+f.wallets[0], nil)
	})
}

func benchmarkSSEConnections(b *testing.B, f *fixture, slow bool) {
	count := b.N
	if slow && count < 8 {
		count = 8
	}
	b.ResetTimer()
	var wg sync.WaitGroup
	errCh := make(chan error, count)
	for i := range count {
		token := f.tokens[i%len(f.tokens)]
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, f.base+"/v1/events", nil)
			req.Header.Set("Authorization", "Bearer "+token)
			resp, err := f.client.Do(req)
			if err != nil {
				errCh <- err
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				errCh <- fmt.Errorf("SSE status %d", resp.StatusCode)
			}
		}()
	}
	wg.Wait()
	b.StopTimer()
	close(errCh)
	for err := range errCh {
		if err != nil {
			b.Fatal(err)
		}
	}
	if slow {
		f.require(b, http.StatusOK, http.MethodGet, "/v1/wallets/"+f.wallets[0], nil)
	}
}

func benchmarkSlowWebhookIsolation(b *testing.B, f *fixture) {
	f.requireMock(b, http.StatusNoContent, "/test/receiver-delay", map[string]any{"milliseconds": 250})
	b.Cleanup(func() {
		_ = f.expectMock(http.StatusNoContent, "/test/receiver-delay", map[string]any{"milliseconds": 0})
	})
	f.require(b, http.StatusCreated, http.MethodPost, "/v1/webhooks", map[string]any{"target_url": "https://mock-external:8090/receivers/daybook", "secret": "performance-secret-0123456789abcdef"})
	benchmarkRequests(b, false, func() error {
		if err := f.expect(http.StatusOK, http.MethodPost, "/v1/wallets/"+f.wallets[0]+"/grants", map[string]any{"source": "performance", "operation_ref": f.unique("webhook"), "amount": 1}); err != nil {
			return err
		}
		return f.expect(http.StatusOK, http.MethodGet, "/v1/wallets/"+f.wallets[0], nil)
	})
}

func benchmarkLedgerReconciliation(b *testing.B, f *fixture) {
	benchmarkRequests(b, true, func() error {
		id, err := f.reserve(f.wallets[0], 1)
		if err != nil {
			return err
		}
		return f.expect(http.StatusOK, http.MethodPost, "/v1/reservations/"+id+"/settle", map[string]any{"actual": 1})
	})
	pool, err := pgxpool.New(context.Background(), f.database)
	if err != nil {
		b.Fatal(err)
	}
	defer pool.Close()
	var available, reserved, ledgerAvailable, ledgerReserved int64
	err = pool.QueryRow(context.Background(), `SELECT w.available,w.reserved,COALESCE(sum(l.available_delta),0),COALESCE(sum(l.reserved_delta),0) FROM wallets w LEFT JOIN credit_ledger l ON l.wallet_id=w.id WHERE w.id=$1 GROUP BY w.id`, f.wallets[0]).Scan(&available, &reserved, &ledgerAvailable, &ledgerReserved)
	if err != nil {
		b.Fatal(err)
	}
	if available != ledgerAvailable || reserved != ledgerReserved {
		b.Fatalf("ledger mismatch: wallet=(%d,%d) ledger=(%d,%d)", available, reserved, ledgerAvailable, ledgerReserved)
	}
}

func benchmarkReservationAndSettlement(b *testing.B, f *fixture) {
	benchmarkRequests(b, false, func() error {
		id, err := f.reserve(f.wallets[0], 1)
		if err != nil {
			return err
		}
		return f.expect(http.StatusOK, http.MethodPost, "/v1/reservations/"+id+"/settle", map[string]any{"actual": 1})
	})
}

type razorpayBenchmarkOrder struct {
	PaymentID string `json:"payment_id"`
	Checkout  struct {
		ClientConfig struct {
			OrderID     string `json:"order_id"`
			AmountMinor int64  `json:"amount_minor"`
			Currency    string `json:"currency"`
		} `json:"client_config"`
	} `json:"checkout"`
}

func benchmarkRazorpayOrders(b *testing.B, f *fixture) {
	benchmarkRequests(b, true, func() error {
		status, raw, err := f.requestWithTokenAndHeaders(f.token, http.MethodPost, "/v1/payments/orders",
			map[string]any{"credit_pack_id": f.creditPack}, http.Header{"Idempotency-Key": []string{f.unique("checkout")}})
		if err != nil {
			return err
		}
		if status != http.StatusCreated {
			return fmt.Errorf("create Razorpay order status %d: %s", status, raw)
		}
		var order razorpayBenchmarkOrder
		if err := json.Unmarshal(raw, &order); err != nil {
			return fmt.Errorf("decode Razorpay order: %w", err)
		}
		if order.PaymentID == "" || order.Checkout.ClientConfig.OrderID == "" {
			return fmt.Errorf("Razorpay order omitted identifiers: %s", raw)
		}
		return nil
	})
}

func benchmarkRazorpayCapturedWebhooks(b *testing.B, f *fixture) {
	b.StopTimer()
	fixtures := make([]testkit.RazorpayWebhookFixture, b.N)
	for index := range b.N {
		status, raw, err := f.requestWithTokenAndHeaders(f.token, http.MethodPost, "/v1/payments/orders",
			map[string]any{"credit_pack_id": f.creditPack}, http.Header{"Idempotency-Key": []string{f.unique("webhook-order")}})
		if err != nil || status != http.StatusCreated {
			b.Fatalf("prepare Razorpay order: status=%d err=%v body=%s", status, err, raw)
		}
		var order razorpayBenchmarkOrder
		if err := json.Unmarshal(raw, &order); err != nil {
			b.Fatal(err)
		}
		if order.PaymentID == "" || order.Checkout.ClientConfig.OrderID == "" ||
			order.Checkout.ClientConfig.AmountMinor <= 0 || order.Checkout.ClientConfig.Currency == "" {
			b.Fatalf("prepared Razorpay order is incomplete: %s", raw)
		}
		paymentID := f.unique("provider-payment")
		f.requireMock(b, http.StatusNoContent, "/test/razorpay/payments", map[string]any{
			"id": paymentID, "order_id": order.Checkout.ClientConfig.OrderID, "status": "captured",
			"amount": order.Checkout.ClientConfig.AmountMinor, "currency": order.Checkout.ClientConfig.Currency,
		})
		fixtures[index] = testkit.RazorpayPaymentCaptured(
			f.unique("provider-event"), order.Checkout.ClientConfig.OrderID, paymentID,
			order.Checkout.ClientConfig.AmountMinor, order.Checkout.ClientConfig.Currency,
		)
	}
	var next atomic.Uint64
	benchmarkRequests(b, true, func() error {
		index := int(next.Add(1) - 1)
		return f.postRazorpayWebhook(fixtures[index])
	})
}

const (
	hostedBenchmarkSuccessURL = "https://app.daybook.test/billing/success"
	hostedBenchmarkCancelURL  = "https://app.daybook.test/billing/cancel"
)

type hostedBenchmarkPurchase struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Checkout *struct {
		URL string `json:"url"`
	} `json:"checkout"`
}

func benchmarkHostedCheckoutCreation(b *testing.B, f *fixture) {
	benchmarkRequests(b, true, func() error {
		_, err := f.createHostedPurchase()
		return err
	})
}

func benchmarkHostedCheckoutReadsLaunchAndPolling(b *testing.B, f *fixture) {
	b.StopTimer()
	purchases := f.prepareHostedPurchases(b, b.N)
	var next atomic.Uint64
	benchmarkRequests(b, true, func() error {
		index := int(next.Add(1) - 1)
		purchase := purchases[index]
		token, err := hostedToken(purchase.Checkout.URL)
		if err != nil {
			return err
		}
		if status, raw, err := f.requestHosted(token, http.MethodGet, "/v1/hosted-checkout/session", nil); err != nil || status != http.StatusOK {
			return fmt.Errorf("hosted session read: status=%d err=%v body=%s", status, err, raw)
		}
		if status, raw, err := f.requestHosted(token, http.MethodPost, "/v1/hosted-checkout/session/launch", nil); err != nil || status != http.StatusOK {
			return fmt.Errorf("hosted launch: status=%d err=%v body=%s", status, err, raw)
		}
		return f.expect(http.StatusOK, http.MethodGet, "/v1/credit-pack-purchases/"+purchase.ID, nil)
	})
}

func benchmarkHostedCheckoutWebhookBurst(b *testing.B, f *fixture) {
	b.StopTimer()
	purchases := f.prepareHostedPurchases(b, b.N)
	pool := f.databasePool(b)
	defer pool.Close()
	fixtures := make([]testkit.RazorpayWebhookFixture, b.N)
	for index, purchase := range purchases {
		orderID, amount, currency := f.hostedProviderObject(b, pool, purchase.ID)
		paymentID := f.unique("hosted-provider-payment")
		f.requireMock(b, http.StatusNoContent, "/test/razorpay/payments", map[string]any{
			"id": paymentID, "order_id": orderID, "status": "captured", "amount": amount, "currency": currency,
		})
		fixtures[index] = testkit.RazorpayPaymentCaptured(f.unique("hosted-provider-event"), orderID, paymentID, amount, currency)
	}
	var next atomic.Uint64
	benchmarkRequests(b, true, func() error {
		return f.postRazorpayWebhook(fixtures[int(next.Add(1)-1)])
	})
}

func benchmarkHostedCheckoutExpiry(b *testing.B, f *fixture) {
	b.StopTimer()
	purchases := f.prepareHostedPurchases(b, b.N)
	pool := f.databasePool(b)
	defer pool.Close()
	for _, purchase := range purchases {
		expiresAt := time.Now().UTC().Add(-time.Hour)
		createdAt := expiresAt.Add(-time.Hour)
		processingDeadline := expiresAt.Add(24 * time.Hour)
		ctx := context.Background()
		err := func() error {
			tx, err := pool.Begin(ctx)
			if err != nil {
				return err
			}
			defer tx.Rollback(ctx) // No-op after Commit.
			if _, err = tx.Exec(ctx, `UPDATE credit_pack_purchases
				SET created_at=$2,checkout_expires_at=$3 WHERE id=$1`, purchase.ID, createdAt, expiresAt); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, `UPDATE payments SET checkout_expires_at=$2
				WHERE id=(SELECT payment_id FROM checkout_sessions WHERE credit_pack_purchase_id=$1)`, purchase.ID, expiresAt); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, `UPDATE checkout_sessions
				SET created_at=$2,expires_at=$3,processing_deadline_at=$4
				WHERE credit_pack_purchase_id=$1`, purchase.ID, createdAt, expiresAt, processingDeadline); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}()
		if err != nil {
			b.Fatal(err)
		}
	}
	var next atomic.Uint64
	benchmarkRequests(b, true, func() error {
		return f.waitForHostedPurchaseStatus(purchases[int(next.Add(1)-1)].ID, "expired", 5*time.Second)
	})
}

func benchmarkHostedCheckoutReconciliation(b *testing.B, f *fixture) {
	b.StopTimer()
	purchases := f.prepareHostedPurchases(b, b.N)
	pool := f.databasePool(b)
	defer pool.Close()
	for _, purchase := range purchases {
		orderID, amount, currency := f.hostedProviderObject(b, pool, purchase.ID)
		paymentID := f.unique("reconciled-provider-payment")
		f.requireMock(b, http.StatusNoContent, "/test/razorpay/payments", map[string]any{
			"id": paymentID, "order_id": orderID, "status": "captured", "amount": amount, "currency": currency,
		})
		if _, err := pool.Exec(context.Background(), `UPDATE payments SET reconciliation_next_attempt_at=now()-interval '1 second'
			WHERE provider_object_id=$1`, orderID); err != nil {
			b.Fatal(err)
		}
	}
	var next atomic.Uint64
	benchmarkRequests(b, true, func() error {
		return f.waitForHostedPurchaseStatus(purchases[int(next.Add(1)-1)].ID, "completed", 5*time.Second)
	})
}

func benchmarkRequests(b *testing.B, parallel bool, operation func() error) {
	b.Helper()
	var failures atomic.Int64
	var first error
	var mu sync.Mutex
	run := func() {
		if err := operation(); err != nil {
			failures.Add(1)
			mu.Lock()
			if first == nil {
				first = err
			}
			mu.Unlock()
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	if parallel {
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				run()
			}
		})
	} else {
		for range b.N {
			run()
		}
	}
	b.StopTimer()
	if failures.Load() != 0 {
		b.Fatalf("%d benchmark requests failed; first failure: %v", failures.Load(), first)
	}
}

func (f *fixture) issueToken(b *testing.B, org string) string {
	raw, _ := json.Marshal(map[string]any{
		"sub":         "performance:" + org,
		"org_id":      org,
		"app":         "daybook",
		"environment": "production",
		"actor_type":  "user",
		"permissions": []string{"billing:read", "billing:write", "billing:admin", "credits:grant", "credits:reserve", "credits:settle"},
	})
	resp, err := f.client.Post(f.mock+"/test/token", "application/json", bytes.NewReader(raw))
	if err != nil {
		b.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&out) != nil || out.AccessToken == "" {
		b.Fatal("fake issuer did not return a token")
	}
	return out.AccessToken
}

func (f *fixture) productID(b *testing.B, slug string) string {
	status, raw, err := f.request(http.MethodGet, "/v1/catalog?product="+slug, nil)
	if err != nil || status != http.StatusOK {
		b.Fatalf("get product catalogue: status=%d err=%v body=%s", status, err, raw)
	}
	var catalogue struct {
		Product struct {
			ID   string `json:"id"`
			Slug string `json:"slug"`
		} `json:"product"`
	}
	if err := json.Unmarshal(raw, &catalogue); err != nil {
		b.Fatalf("decode product catalogue: %v", err)
	}
	if catalogue.Product.ID == "" || catalogue.Product.Slug != slug {
		b.Fatalf("product %s not found in catalogue: %s", slug, raw)
	}
	return catalogue.Product.ID
}

func (f *fixture) creditPackID(b *testing.B, product string) string {
	status, raw, err := f.request(http.MethodGet, "/v1/catalog?product="+product, nil)
	if err != nil || status != http.StatusOK {
		b.Fatalf("get credit pack catalogue: status=%d err=%v body=%s", status, err, raw)
	}
	var catalogue struct {
		CreditPacks []struct {
			ID string `json:"id"`
		} `json:"credit_packs"`
	}
	if err := json.Unmarshal(raw, &catalogue); err != nil || len(catalogue.CreditPacks) == 0 || catalogue.CreditPacks[0].ID == "" {
		b.Fatalf("credit pack not found for %s: %s", product, raw)
	}
	return catalogue.CreditPacks[0].ID
}

func (f *fixture) create(b *testing.B, method, path string, body any) string {
	status, raw, err := f.request(method, path, body)
	if err != nil || status != http.StatusCreated {
		b.Fatalf("%s %s: status=%d err=%v body=%s", method, path, status, err, raw)
	}
	var out struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(raw, &out) != nil || out.ID == "" {
		b.Fatalf("%s %s returned no id: %s", method, path, raw)
	}
	return out.ID
}

func (f *fixture) reserve(wallet string, amount int64) (string, error) {
	return f.reserveWithToken(wallet, f.token, amount)
}

func (f *fixture) reserveWithToken(wallet, token string, amount int64) (string, error) {
	status, raw, err := f.requestWithToken(token, http.MethodPost, "/v1/wallets/"+wallet+"/reservations", map[string]any{"execution_id": f.unique("execution"), "operation_seq": 0, "amount": amount})
	if err != nil {
		return "", err
	}
	if status != http.StatusCreated {
		return "", fmt.Errorf("reserve status %d: %s", status, raw)
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.ID == "" {
		return "", fmt.Errorf("decode reservation: %w", err)
	}
	return out.ID, nil
}

func (f *fixture) require(b *testing.B, want int, method, path string, body any) {
	b.Helper()
	if err := f.expect(want, method, path, body); err != nil {
		b.Fatal(err)
	}
}

func (f *fixture) expect(want int, method, path string, body any) error {
	return f.expectWithToken(f.token, want, method, path, body)
}

func (f *fixture) expectWithToken(token string, want int, method, path string, body any) error {
	status, raw, err := f.requestWithToken(token, method, path, body)
	if err != nil {
		return err
	}
	if status != want {
		return fmt.Errorf("%s %s: want %d, got %d: %s", method, path, want, status, raw)
	}
	return nil
}

func (f *fixture) request(method, path string, body any) (int, []byte, error) {
	return f.requestWithToken(f.token, method, path, body)
}

func (f *fixture) requireMock(b *testing.B, want int, path string, body any) {
	b.Helper()
	if err := f.expectMock(want, path, body); err != nil {
		b.Fatal(err)
	}
}

func (f *fixture) expectMock(want int, path string, body any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	resp, err := f.client.Post(f.mock+path, "application/json", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != want {
		return fmt.Errorf("POST %s: want %d, got %d: %s", path, want, resp.StatusCode, data)
	}
	return nil
}

func (f *fixture) requestWithToken(token, method, path string, body any) (int, []byte, error) {
	return f.requestWithTokenAndHeaders(token, method, path, body, nil)
}

func (f *fixture) requestWithTokenAndHeaders(token, method, path string, body any, headers http.Header) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, f.base+path, reader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for name, values := range headers {
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, err
}

func (f *fixture) postRazorpayWebhook(fixture testkit.RazorpayWebhookFixture) error {
	req, err := http.NewRequest(http.MethodPost, f.base+"/v1/payments/webhook", bytes.NewReader(fixture.Raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Razorpay-Event-Id", fixture.EventID)
	req.Header.Set("X-Razorpay-Signature", testkit.RazorpayWebhookSignature(fixture.Raw, "test-webhook-secret"))
	resp, err := f.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("Razorpay webhook: want 204, got %d: %s", resp.StatusCode, raw)
	}
	return nil
}

func (f *fixture) createHostedPurchase() (hostedBenchmarkPurchase, error) {
	status, raw, err := f.requestWithTokenAndHeaders(f.token, http.MethodPost, "/v1/credit-pack-purchases", map[string]any{
		"credit_pack_id": f.creditPack,
		"success_url":    hostedBenchmarkSuccessURL,
		"cancel_url":     hostedBenchmarkCancelURL,
	}, http.Header{"Idempotency-Key": []string{f.unique("hosted-checkout")}})
	if err != nil {
		return hostedBenchmarkPurchase{}, err
	}
	if status != http.StatusCreated {
		return hostedBenchmarkPurchase{}, fmt.Errorf("create hosted purchase status %d: %s", status, raw)
	}
	var purchase hostedBenchmarkPurchase
	if err := json.Unmarshal(raw, &purchase); err != nil {
		return hostedBenchmarkPurchase{}, err
	}
	if purchase.ID == "" || purchase.Status != "requires_payment" || purchase.Checkout == nil || purchase.Checkout.URL == "" {
		return hostedBenchmarkPurchase{}, fmt.Errorf("hosted purchase response is incomplete: %s", raw)
	}
	return purchase, nil
}

func (f *fixture) prepareHostedPurchases(b *testing.B, count int) []hostedBenchmarkPurchase {
	b.Helper()
	purchases := make([]hostedBenchmarkPurchase, count)
	for index := range purchases {
		purchase, err := f.createHostedPurchase()
		if err != nil {
			b.Fatal(err)
		}
		purchases[index] = purchase
	}
	return purchases
}

func hostedToken(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	const prefix = "/session/"
	if !strings.HasPrefix(parsed.Path, prefix) || len(parsed.Path) == len(prefix) {
		return "", fmt.Errorf("hosted checkout URL has no token")
	}
	return strings.TrimPrefix(parsed.Path, prefix), nil
}

func (f *fixture) requestHosted(token, method, path string, body any) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, f.base+path, reader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Checkout "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, err
}

func (f *fixture) databasePool(b *testing.B) *pgxpool.Pool {
	b.Helper()
	pool, err := pgxpool.New(context.Background(), f.database)
	if err != nil {
		b.Fatal(err)
	}
	return pool
}

func (f *fixture) hostedProviderObject(b *testing.B, pool *pgxpool.Pool, purchaseID string) (string, int64, string) {
	b.Helper()
	var orderID, currency string
	var amount int64
	if err := pool.QueryRow(context.Background(), `SELECT p.provider_object_id,p.amount_minor,p.currency
		FROM payments p JOIN checkout_sessions cs ON cs.payment_id=p.id WHERE cs.credit_pack_purchase_id=$1`, purchaseID).
		Scan(&orderID, &amount, &currency); err != nil {
		b.Fatal(err)
	}
	return orderID, amount, currency
}

func (f *fixture) waitForHostedPurchaseStatus(id, wanted string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		status, raw, err := f.request(http.MethodGet, "/v1/credit-pack-purchases/"+id, nil)
		if err != nil {
			return err
		}
		if status != http.StatusOK {
			return fmt.Errorf("poll hosted purchase status %d: %s", status, raw)
		}
		var purchase hostedBenchmarkPurchase
		if err := json.Unmarshal(raw, &purchase); err != nil {
			return err
		}
		if purchase.Status == wanted {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Errorf("hosted purchase %s did not reach %s", id, wanted)
}

func (f *fixture) unique(prefix string) string {
	return fmt.Sprintf("perf-%s-%d-%d", prefix, time.Now().UnixNano(), f.sequence.Add(1))
}
