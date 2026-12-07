//go:build integration

package payments_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/tociva/billmesh/tests/testkit"
)

type hostedPersistenceFixture struct {
	accountID  uuid.UUID
	productID  uuid.UUID
	packID     uuid.UUID
	purchaseID uuid.UUID
	paymentID  uuid.UUID
	expiresAt  time.Time
}

func TestHostedCheckoutFreshSchemaRejectsUnpinnedPayments(t *testing.T) {
	pool := testkit.Database(t)
	testkit.Truncate(t, pool)
	ctx := context.Background()

	for _, table := range []string{"checkout_sessions", "credit_pack_purchases"} {
		var exists bool
		require.NoError(t, pool.QueryRow(ctx, `SELECT to_regclass('billmesh.'||$1) IS NOT NULL`, table).Scan(&exists))
		require.True(t, exists, table)
	}

	accountID := insertHostedAccount(t, ctx, pool)
	var paymentID uuid.UUID
	err := pool.QueryRow(ctx, `INSERT INTO payments(
		account_id,provider,status,amount_minor,currency,operation_ref
	) VALUES($1,'razorpay','created',500,'INR',$2) RETURNING id`, accountID, "unpinned-"+uuid.NewString()).Scan(&paymentID)
	require.Error(t, err)

	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO payments(
		account_id,provider,provider_environment,provider_merchant_account,status,amount_minor,currency,operation_ref
	) VALUES($1,'razorpay','test','acc_test','created',500,'INR',$2) RETURNING id`, accountID, "hosted-"+uuid.NewString()).Scan(&paymentID))
	var purpose, contract, merchant string
	require.NoError(t, pool.QueryRow(ctx, `SELECT purpose,checkout_contract,provider_merchant_account
		FROM payments WHERE id=$1`, paymentID).Scan(&purpose, &contract, &merchant))
	require.Equal(t, "credit_pack_purchase", purpose)
	require.Equal(t, "hosted_v1", contract)
	require.Equal(t, "acc_test", merchant)
}

func TestHostedCheckoutConstraintsAndSnapshotMatching(t *testing.T) {
	pool := testkit.Database(t)
	testkit.Truncate(t, pool)
	ctx := context.Background()

	valid := insertHostedFixture(t, ctx, pool)
	require.NoError(t, insertHostedSession(ctx, pool, valid, uuid.New(), bytes32(1), "open", "", valid.expiresAt, 500, "INR", "create", "valid"))

	cases := []struct {
		name   string
		mutate func(*hostedPersistenceFixture) (state, failure string, expiry time.Time, amount int64, currency, operation, key string, token []byte)
	}{
		{
			name: "token hash length",
			mutate: func(f *hostedPersistenceFixture) (string, string, time.Time, int64, string, string, string, []byte) {
				return "open", "", f.expiresAt, 500, "INR", "create", "token-length", make([]byte, 31)
			},
		},
		{
			name: "amount mismatch",
			mutate: func(f *hostedPersistenceFixture) (string, string, time.Time, int64, string, string, string, []byte) {
				return "open", "", f.expiresAt, 501, "INR", "create", "amount", bytes32(2)
			},
		},
		{
			name: "currency mismatch",
			mutate: func(f *hostedPersistenceFixture) (string, string, time.Time, int64, string, string, string, []byte) {
				return "open", "", f.expiresAt, 500, "USD", "create", "currency", bytes32(3)
			},
		},
		{
			name: "expiry mismatch",
			mutate: func(f *hostedPersistenceFixture) (string, string, time.Time, int64, string, string, string, []byte) {
				return "open", "", f.expiresAt.Add(time.Minute), 500, "INR", "create", "expiry", bytes32(4)
			},
		},
		{
			name: "terminal state without failure code",
			mutate: func(f *hostedPersistenceFixture) (string, string, time.Time, int64, string, string, string, []byte) {
				return "expired", "", f.expiresAt, 500, "INR", "create", "state", bytes32(5)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := insertHostedFixture(t, ctx, pool)
			state, failure, expiry, amount, currency, operation, key, token := tc.mutate(&fixture)
			err := insertHostedSession(ctx, pool, fixture, uuid.New(), token, state, failure, expiry, amount, currency, operation, key)
			require.Error(t, err)
		})
	}

	t.Run("account ownership mismatch", func(t *testing.T) {
		fixture := insertHostedFixture(t, ctx, pool)
		fixture.accountID = insertHostedAccount(t, ctx, pool)
		require.Error(t, insertHostedSession(ctx, pool, fixture, uuid.New(), bytes32(6), "open", "", fixture.expiresAt, 500, "INR", "create", "ownership"))
	})

	t.Run("provider pin mismatch", func(t *testing.T) {
		fixture := insertHostedFixture(t, ctx, pool)
		_, err := pool.Exec(ctx, `UPDATE payments SET provider_merchant_account='other-merchant' WHERE id=$1`, fixture.paymentID)
		require.NoError(t, err)
		require.Error(t, insertHostedSession(ctx, pool, fixture, uuid.New(), bytes32(7), "open", "", fixture.expiresAt, 500, "INR", "create", "provider-pin"))
	})

	t.Run("purpose and subject mismatch", func(t *testing.T) {
		fixture := insertHostedFixture(t, ctx, pool)
		require.Error(t, insertHostedSessionForPurpose(ctx, pool, fixture, uuid.New(), bytes32(8), "open", "", fixture.expiresAt, 500, "INR", "create", "purpose", "subscription_transition"))
	})
}

func TestHostedCheckoutUniqueness(t *testing.T) {
	pool := testkit.Database(t)
	testkit.Truncate(t, pool)
	ctx := context.Background()

	t.Run("token hash", func(t *testing.T) {
		first := insertHostedFixture(t, ctx, pool)
		second := insertHostedFixture(t, ctx, pool)
		token := bytes32(11)
		require.NoError(t, insertHostedSession(ctx, pool, first, uuid.New(), token, "completed", "", first.expiresAt, 500, "INR", "create", "first"))
		require.Error(t, insertHostedSession(ctx, pool, second, uuid.New(), token, "completed", "", second.expiresAt, 500, "INR", "create", "second"))
	})

	t.Run("idempotency identity", func(t *testing.T) {
		fixture := insertHostedFixture(t, ctx, pool)
		require.NoError(t, insertHostedSession(ctx, pool, fixture, uuid.New(), bytes32(12), "completed", "", fixture.expiresAt, 500, "INR", "retry", "same-key"))
		fixture.paymentID = insertHostedPayment(t, ctx, pool, fixture.accountID, "retry-"+uuid.NewString())
		require.Error(t, insertHostedSession(ctx, pool, fixture, uuid.New(), bytes32(13), "completed", "", fixture.expiresAt, 500, "INR", "retry", "same-key"))
	})

	t.Run("one active session", func(t *testing.T) {
		fixture := insertHostedFixture(t, ctx, pool)
		require.NoError(t, insertHostedSession(ctx, pool, fixture, uuid.New(), bytes32(14), "open", "", fixture.expiresAt, 500, "INR", "create", "active-1"))
		fixture.paymentID = insertHostedPayment(t, ctx, pool, fixture.accountID, "active-"+uuid.NewString())
		require.Error(t, insertHostedSession(ctx, pool, fixture, uuid.New(), bytes32(15), "open", "", fixture.expiresAt, 500, "INR", "retry", "active-2"))
	})
}

func TestHostedCheckoutCreationRollsBackPartiallyCreatedRows(t *testing.T) {
	pool := testkit.Database(t)
	testkit.Truncate(t, pool)
	ctx := context.Background()
	accountID, productID, packID := insertHostedCatalogue(t, ctx, pool)
	purchaseID, paymentID := uuid.New(), uuid.New()
	operationRef := "transaction-" + uuid.NewString()
	expiresAt := time.Now().UTC().Add(30 * time.Minute)

	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx)
	require.NoError(t, insertCreditPurchase(ctx, tx, purchaseID, accountID, productID, packID, expiresAt, "transaction"))
	require.NoError(t, insertPayment(ctx, tx, paymentID, accountID, operationRef))
	fixture := hostedPersistenceFixture{accountID: accountID, productID: productID, packID: packID, purchaseID: purchaseID, paymentID: paymentID, expiresAt: expiresAt}
	require.Error(t, insertHostedSession(ctx, tx, fixture, uuid.New(), make([]byte, 31), "open", "", expiresAt, 500, "INR", "create", "transaction"))
	require.NoError(t, tx.Rollback(ctx))

	var purchases, payments int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM credit_pack_purchases WHERE id=$1`, purchaseID).Scan(&purchases))
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM payments WHERE operation_ref=$1`, operationRef).Scan(&payments))
	require.Zero(t, purchases)
	require.Zero(t, payments)
}

func TestConcurrentHostedCheckoutCreationProducesOneUsableSession(t *testing.T) {
	pool := testkit.Database(t)
	testkit.Truncate(t, pool)
	ctx := context.Background()
	accountID, productID, packID := insertHostedCatalogue(t, ctx, pool)
	purchaseID := uuid.New()
	expiresAt := time.Now().UTC().Add(30 * time.Minute)
	require.NoError(t, insertCreditPurchase(ctx, pool, purchaseID, accountID, productID, packID, expiresAt, "concurrent"))

	start := make(chan struct{})
	errors := make(chan error, 2)
	var wg sync.WaitGroup
	for index := 0; index < 2; index++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			tx, err := pool.Begin(ctx)
			if err != nil {
				errors <- err
				return
			}
			defer tx.Rollback(ctx)
			paymentID := uuid.New()
			operationRef := fmt.Sprintf("concurrent-%d-%s", index, uuid.NewString())
			if err := insertPayment(ctx, tx, paymentID, accountID, operationRef); err != nil {
				errors <- err
				return
			}
			fixture := hostedPersistenceFixture{accountID: accountID, productID: productID, packID: packID, purchaseID: purchaseID, paymentID: paymentID, expiresAt: expiresAt}
			if err := insertHostedSession(ctx, tx, fixture, uuid.New(), bytes32(byte(20+index)), "open", "", expiresAt, 500, "INR", "create", fmt.Sprintf("concurrent-%d", index)); err != nil {
				errors <- err
				return
			}
			errors <- tx.Commit(ctx)
		}(index)
	}
	close(start)
	wg.Wait()
	close(errors)

	var successes, failures int
	for err := range errors {
		if err == nil {
			successes++
		} else {
			failures++
		}
	}
	require.Equal(t, 1, successes)
	require.Equal(t, 1, failures)

	var sessions, payments int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM checkout_sessions WHERE credit_pack_purchase_id=$1`, purchaseID).Scan(&sessions))
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM payments WHERE operation_ref LIKE 'concurrent-%'`).Scan(&payments))
	require.Equal(t, 1, sessions)
	require.Equal(t, 1, payments)
}

func TestConcurrentHostedSubscriptionCheckoutCreationProducesOneUsableSession(t *testing.T) {
	pool := testkit.Database(t)
	testkit.Truncate(t, pool)
	ctx := context.Background()
	fixture := insertHostedTransitionSubject(t, ctx, pool, "concurrent-transition")

	start := make(chan struct{})
	errors := make(chan error, 2)
	var wg sync.WaitGroup
	for index := 0; index < 2; index++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			tx, err := pool.Begin(ctx)
			if err != nil {
				errors <- err
				return
			}
			defer tx.Rollback(ctx)
			paymentID := uuid.New()
			operationRef := fmt.Sprintf("concurrent-transition-%d-%s", index, uuid.NewString())
			if err := insertTransitionPayment(ctx, tx, paymentID, fixture.accountID, fixture.transitionID, operationRef); err != nil {
				errors <- err
				return
			}
			if err := insertHostedTransitionSession(ctx, tx, fixture, paymentID, uuid.New(), bytes32(byte(40+index)), "open", "", "create", fmt.Sprintf("concurrent-%d", index)); err != nil {
				errors <- err
				return
			}
			errors <- tx.Commit(ctx)
		}(index)
	}
	close(start)
	wg.Wait()
	close(errors)

	var successes, failures int
	for err := range errors {
		if err == nil {
			successes++
		} else {
			failures++
		}
	}
	require.Equal(t, 1, successes)
	require.Equal(t, 1, failures)

	var sessions, payments int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM checkout_sessions WHERE subscription_transition_id=$1`, fixture.transitionID).Scan(&sessions))
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM payments WHERE transition_id=$1`, fixture.transitionID).Scan(&payments))
	require.Equal(t, 1, sessions)
	require.Equal(t, 1, payments)
}

type hostedTransitionFixture struct {
	accountID, productID, planID, transitionID uuid.UUID
	expiresAt                                  time.Time
}

func insertHostedTransitionSubject(t *testing.T, ctx context.Context, pool *pgxpool.Pool, key string) hostedTransitionFixture {
	t.Helper()
	accountID := insertHostedAccount(t, ctx, pool)
	var productID uuid.UUID
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO products(slug,name) VALUES($1,'Hosted subscription product') RETURNING id`, "hosted-subscription-"+uuid.NewString()).Scan(&productID))
	planFamily := "hosted-paid"
	var planID uuid.UUID
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO plans(
		product_id,slug,plan_family_id,name,price_minor,currency,included_credits,billing_interval,billing_model
	) VALUES($1,$2,$3,'Hosted paid plan',500,'INR',100,'monthly','paid') RETURNING id`,
		productID, "hosted-plan-"+uuid.NewString(), planFamily).Scan(&planID))
	expiresAt := time.Now().UTC().Add(30 * time.Minute)
	transitionID := uuid.New()
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO subscription_transitions(
		id,account_id,product_id,target_plan_id,target_plan_family_id,target_plan_version,target_plan_name,
		target_plan_description,billing_model,price_minor,currency,billing_interval,included_credits,
		entitlements,operation,effective,status,idempotency_key,request_hash,checkout_expires_at
	) VALUES($1,$2,$3,$4,$5,1,'Hosted paid plan','', 'paid',500,'INR','monthly',100,
		'{}'::jsonb,'activate','immediate','requires_payment',$6,$7,$8) RETURNING id`,
		transitionID, accountID, productID, planID, planFamily, key, repeatHex('a'), expiresAt).Scan(&transitionID))
	return hostedTransitionFixture{
		accountID: accountID, productID: productID, planID: planID,
		transitionID: transitionID, expiresAt: expiresAt,
	}
}

func insertTransitionPayment(ctx context.Context, executor sqlExecutor, paymentID, accountID, transitionID uuid.UUID, operationRef string) error {
	_, err := executor.Exec(ctx, `INSERT INTO payments(
		id,account_id,provider,status,amount_minor,currency,operation_ref,purpose,transition_id,
		provider_environment,provider_merchant_account,checkout_contract
	) VALUES($1,$2,'razorpay','created',500,'INR',$3,'subscription_transition',$4,'test','merchant-test','hosted_v1')`,
		paymentID, accountID, operationRef, transitionID)
	return err
}

func insertHostedTransitionSession(ctx context.Context, executor sqlExecutor, fixture hostedTransitionFixture, paymentID, sessionID uuid.UUID,
	token []byte, state, failure, operation, key string) error {
	var failureValue any
	if failure != "" {
		failureValue = failure
	}
	_, err := executor.Exec(ctx, `INSERT INTO checkout_sessions(
		id,purpose,subscription_transition_id,account_id,product_id,application,environment,
		payment_id,amount_minor,currency,state,failure_code,token_hash,checkout_base_url,success_url,cancel_url,
		branding_snapshot,provider,provider_environment,provider_merchant_account,
		operation,idempotency_key,request_hash,expires_at,processing_deadline_at
	) VALUES($1,'subscription_transition',$2,$3,$4,'daybook','test',$5,500,'INR',$6,$7,$8,'https://checkout.billme.sh',
		'https://daybook.example/success','https://daybook.example/cancel','{}'::jsonb,
		'razorpay','test','merchant-test',$9,$10,$11,$12::timestamptz,$12::timestamptz+interval '24 hours')`,
		sessionID, fixture.transitionID, fixture.accountID, fixture.productID, paymentID,
		state, failureValue, token, operation, key, repeatHex('b'), fixture.expiresAt)
	return err
}

func insertHostedFixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool) hostedPersistenceFixture {
	t.Helper()
	accountID, productID, packID := insertHostedCatalogue(t, ctx, pool)
	purchaseID := uuid.New()
	expiresAt := time.Now().UTC().Add(30 * time.Minute)
	require.NoError(t, insertCreditPurchase(ctx, pool, purchaseID, accountID, productID, packID, expiresAt, uuid.NewString()))
	paymentID := insertHostedPayment(t, ctx, pool, accountID, "hosted-"+uuid.NewString())
	return hostedPersistenceFixture{accountID: accountID, productID: productID, packID: packID, purchaseID: purchaseID, paymentID: paymentID, expiresAt: expiresAt}
}

func insertHostedCatalogue(t *testing.T, ctx context.Context, pool *pgxpool.Pool) (uuid.UUID, uuid.UUID, uuid.UUID) {
	t.Helper()
	accountID := insertHostedAccount(t, ctx, pool)
	var productID uuid.UUID
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO products(slug,name) VALUES($1,'Hosted checkout product') RETURNING id`, "hosted-"+uuid.NewString()).Scan(&productID))
	var packID uuid.UUID
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO credit_packs(product_id,slug,name,credits,price_minor,currency)
		VALUES($1,$2,'Hosted checkout pack',100,500,'INR') RETURNING id`, productID, "pack-"+uuid.NewString()).Scan(&packID))
	return accountID, productID, packID
}

func insertHostedAccount(t *testing.T, ctx context.Context, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	var accountID uuid.UUID
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO billing_accounts(name,external_ref) VALUES('Hosted checkout account',$1) RETURNING id`, "account-"+uuid.NewString()).Scan(&accountID))
	return accountID
}

func insertHostedPayment(t *testing.T, ctx context.Context, pool *pgxpool.Pool, accountID uuid.UUID, operationRef string) uuid.UUID {
	t.Helper()
	paymentID := uuid.New()
	require.NoError(t, insertPayment(ctx, pool, paymentID, accountID, operationRef))
	return paymentID
}

type sqlExecutor interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func insertPayment(ctx context.Context, executor sqlExecutor, paymentID, accountID uuid.UUID, operationRef string) error {
	_, err := executor.Exec(ctx, `INSERT INTO payments(
		id,account_id,provider,status,amount_minor,currency,operation_ref,purpose,
		provider_environment,provider_merchant_account,checkout_contract
	) VALUES($1,$2,'razorpay','created',500,'INR',$3,'credit_pack_purchase','test','merchant-test','hosted_v1')`,
		paymentID, accountID, operationRef)
	return err
}

func insertCreditPurchase(ctx context.Context, executor sqlExecutor, purchaseID, accountID, productID, packID uuid.UUID, expiresAt time.Time, key string) error {
	_, err := executor.Exec(ctx, `INSERT INTO credit_pack_purchases(
		id,account_id,product_id,credit_pack_id,application,environment,credits,
		amount_minor,currency,status,idempotency_key,request_hash,checkout_expires_at
	) VALUES($1,$2,$3,$4,'daybook','test',100,500,'INR','requires_payment',$5,$6,$7)`,
		purchaseID, accountID, productID, packID, key, repeatHex('a'), expiresAt)
	return err
}

func insertHostedSession(ctx context.Context, executor sqlExecutor, fixture hostedPersistenceFixture, sessionID uuid.UUID, token []byte, state, failure string, expiresAt time.Time, amount int64, currency, operation, key string) error {
	return insertHostedSessionForPurpose(ctx, executor, fixture, sessionID, token, state, failure, expiresAt, amount, currency, operation, key, "credit_pack_purchase")
}

func insertHostedSessionForPurpose(ctx context.Context, executor sqlExecutor, fixture hostedPersistenceFixture, sessionID uuid.UUID, token []byte, state, failure string, expiresAt time.Time, amount int64, currency, operation, key, purpose string) error {
	var failureValue any
	if failure != "" {
		failureValue = failure
	}
	_, err := executor.Exec(ctx, `INSERT INTO checkout_sessions(
		id,purpose,credit_pack_purchase_id,account_id,product_id,application,environment,
		payment_id,amount_minor,currency,state,failure_code,token_hash,checkout_base_url,success_url,cancel_url,
		branding_snapshot,provider,provider_environment,provider_merchant_account,
		operation,idempotency_key,request_hash,expires_at,processing_deadline_at
	) VALUES($1,$2,$3,$4,$5,'daybook','test',$6,$7,$8,$9,$10,$11,'https://checkout.billme.sh',
		'https://daybook.example/success','https://daybook.example/cancel','{}'::jsonb,
		'razorpay','test','merchant-test',$12,$13,$14,$15::timestamptz,$15::timestamptz+interval '24 hours')`,
		sessionID, purpose, fixture.purchaseID, fixture.accountID, fixture.productID, fixture.paymentID,
		amount, currency, state, failureValue, token, operation, key, repeatHex('b'), expiresAt)
	return err
}

func bytes32(value byte) []byte {
	result := make([]byte, 32)
	for index := range result {
		result[index] = value
	}
	return result
}

func repeatHex(value byte) string {
	return strings.Repeat(string([]byte{value}), 64)
}
