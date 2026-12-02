package app

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

const checkoutDatabaseMaxAttempts = 3

type checkoutDatabaseRetryPolicy struct {
	maxAttempts int
	baseDelay   time.Duration
	wait        func(context.Context, time.Duration) error
}

var defaultCheckoutDatabaseRetryPolicy = checkoutDatabaseRetryPolicy{
	maxAttempts: checkoutDatabaseMaxAttempts,
	baseDelay:   10 * time.Millisecond,
	wait: func(ctx context.Context, delay time.Duration) error {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	},
}

// retryCheckoutDatabaseOperation retries only idempotent checkout transaction
// bodies. Serialization/deadlock errors are safe because PostgreSQL rolled the
// transaction back. Connection failures are retried only when pgx guarantees
// that no data reached the server. Ambiguous commit results are never retried.
func retryCheckoutDatabaseOperation(ctx context.Context, operation func() error) error {
	return retryCheckoutDatabaseOperationWithPolicy(ctx, operation, defaultCheckoutDatabaseRetryPolicy)
}

func retryCheckoutDatabaseOperationWithPolicy(ctx context.Context, operation func() error, policy checkoutDatabaseRetryPolicy) error {
	if operation == nil {
		return errors.New("checkout database operation is required")
	}
	if policy.maxAttempts < 1 || policy.baseDelay < 0 || policy.wait == nil {
		return errors.New("checkout database retry policy is invalid")
	}
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := operation()
		if err == nil || attempt >= policy.maxAttempts || !retryableCheckoutDatabaseError(err) {
			return err
		}
		delay := policy.baseDelay * time.Duration(1<<(attempt-1))
		if err := policy.wait(ctx, delay); err != nil {
			return err
		}
	}
}

func retryableCheckoutDatabaseError(err error) bool {
	if err == nil {
		return false
	}
	if pgconn.SafeToRetry(err) {
		return true
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	switch pgErr.Code {
	case "40001", // serialization_failure
		"40P01", // deadlock_detected
		"57P01", // admin_shutdown during failover
		"57P02", // crash_shutdown
		"57P03": // cannot_connect_now during recovery
		return true
	default:
		return false
	}
}
