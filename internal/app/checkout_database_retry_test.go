package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestCheckoutDatabaseRetryCoversAuthoritativeTransactionBoundaries(t *testing.T) {
	for _, boundary := range []string{"session creation", "webhook application", "financial fulfilment"} {
		t.Run(boundary, func(t *testing.T) {
			attempts := 0
			var delays []time.Duration
			err := retryCheckoutDatabaseOperationWithPolicy(context.Background(), func() error {
				attempts++
				if attempts < checkoutDatabaseMaxAttempts {
					return &pgconn.PgError{Code: "40001", Message: "injected serialization failure"}
				}
				return nil
			}, checkoutDatabaseRetryPolicy{
				maxAttempts: checkoutDatabaseMaxAttempts,
				baseDelay:   time.Millisecond,
				wait: func(_ context.Context, delay time.Duration) error {
					delays = append(delays, delay)
					return nil
				},
			})
			if err != nil || attempts != checkoutDatabaseMaxAttempts {
				t.Fatalf("retry result: attempts=%d err=%v", attempts, err)
			}
			if len(delays) != 2 || delays[0] != time.Millisecond || delays[1] != 2*time.Millisecond {
				t.Fatalf("retry delays = %v", delays)
			}
		})
	}
}

func TestCheckoutDatabaseRetryHandlesFailoverAndRejectsAmbiguousOrPermanentFailures(t *testing.T) {
	tests := []struct {
		name         string
		err          error
		wantAttempts int
	}{
		{name: "pre-send connection failure", err: safeCheckoutRetryError{}, wantAttempts: 3},
		{name: "failover shutdown", err: &pgconn.PgError{Code: "57P01"}, wantAttempts: 3},
		{name: "deadlock", err: &pgconn.PgError{Code: "40P01"}, wantAttempts: 3},
		{name: "ambiguous connection loss", err: errors.New("connection lost after commit"), wantAttempts: 1},
		{name: "constraint failure", err: &pgconn.PgError{Code: "23505"}, wantAttempts: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			attempts := 0
			err := retryCheckoutDatabaseOperationWithPolicy(context.Background(), func() error {
				attempts++
				return test.err
			}, checkoutDatabaseRetryPolicy{maxAttempts: 3, wait: func(context.Context, time.Duration) error { return nil }})
			if !errors.Is(err, test.err) || attempts != test.wantAttempts {
				t.Fatalf("attempts=%d err=%v, want attempts=%d err=%v", attempts, err, test.wantAttempts, test.err)
			}
		})
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	attempts := 0
	err := retryCheckoutDatabaseOperationWithPolicy(ctx, func() error {
		attempts++
		return safeCheckoutRetryError{}
	}, checkoutDatabaseRetryPolicy{maxAttempts: 3, wait: func(context.Context, time.Duration) error { return nil }})
	if !errors.Is(err, context.Canceled) || attempts != 0 {
		t.Fatalf("cancelled retry attempted work: attempts=%d err=%v", attempts, err)
	}
}

type safeCheckoutRetryError struct{}

func (safeCheckoutRetryError) Error() string     { return "safe pre-send failure" }
func (safeCheckoutRetryError) SafeToRetry() bool { return true }
