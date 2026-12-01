//go:build integration

package migrations_test

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/tociva/billmesh/internal/database"
	"github.com/tociva/billmesh/tests/testkit"
)

func TestHostedCheckoutMigrationFromFreshDatabase(t *testing.T) {
	ctx := context.Background()
	databaseURL := requireDatabaseURL(t)
	databaseName := "billmesh_migration_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	temporaryURL := databaseURLWithName(t, databaseURL, databaseName)
	adminURL := databaseURLWithName(t, databaseURL, "postgres")

	admin, err := pgxpool.New(ctx, adminURL)
	require.NoError(t, err)
	t.Cleanup(admin.Close)

	_, err = admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{databaseName}.Sanitize())
	require.NoError(t, err)
	t.Cleanup(func() {
		_, terminateErr := admin.Exec(ctx, `SELECT pg_terminate_backend(pid)
			FROM pg_stat_activity WHERE datname=$1 AND pid<>pg_backend_pid()`, databaseName)
		if terminateErr != nil {
			t.Errorf("terminate temporary database connections: %v", terminateErr)
		}
		if _, dropErr := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{databaseName}.Sanitize()); dropErr != nil {
			t.Errorf("drop temporary database: %v", dropErr)
		}
	})

	require.NoError(t, database.Migrate(ctx, temporaryURL, "up"))

	pool, err := pgxpool.New(ctx, temporaryURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	requireMigrationVersion(t, ctx, pool, 29)
	for _, table := range []string{"checkout_sessions", "credit_pack_purchases"} {
		var exists bool
		require.NoError(t, pool.QueryRow(ctx,
			`SELECT to_regclass('billmesh.'||$1) IS NOT NULL`, table).Scan(&exists))
		require.True(t, exists, table)
	}
}

func TestHostedCheckoutMigrationUpgradeAndRollback(t *testing.T) {
	ctx := context.Background()
	databaseURL := requireDatabaseURL(t)
	pool, err := pgxpool.New(ctx, databaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	requireMigrationVersion(t, ctx, pool, 29)
	testkit.Truncate(t, pool)

	accountID := uuid.New()
	paymentID := uuid.New()
	operationRef := "hosted-rollback-guard-" + uuid.NewString()
	_, err = pool.Exec(ctx, `INSERT INTO billing_accounts(id,name,external_ref)
		VALUES($1,'Hosted migration rollback guard',$2)`, accountID, "migration-guard-"+uuid.NewString())
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO payments(
		id,account_id,provider,status,amount_minor,currency,operation_ref,purpose,
		provider_environment,provider_merchant_account,checkout_contract
	) VALUES($1,$2,'razorpay','created',500,'INR',$3,'credit_pack_purchase',
		'test','merchant-test','hosted_v1')`, paymentID, accountID, operationRef)
	require.NoError(t, err)

	require.NoError(t, database.Migrate(ctx, databaseURL, "down"))
	requireMigrationVersion(t, ctx, pool, 28)
	require.NoError(t, database.Migrate(ctx, databaseURL, "down"))
	requireMigrationVersion(t, ctx, pool, 27)
	err = database.Migrate(ctx, databaseURL, "down")
	require.ErrorContains(t, err, "cannot roll back hosted checkout migration while hosted_v1 payments contain evidence")
	requireMigrationVersion(t, ctx, pool, 27)

	_, err = pool.Exec(ctx, `DELETE FROM payments WHERE id=$1`, paymentID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `DELETE FROM billing_accounts WHERE id=$1`, accountID)
	require.NoError(t, err)

	legacyAccountID := uuid.New()
	legacyPaymentID := uuid.New()
	legacyOperationRef := "hosted-upgrade-" + uuid.NewString()
	legacyOrderID := "order_" + strings.ReplaceAll(uuid.NewString(), "-", "")

	t.Cleanup(func() {
		if migrateErr := database.Migrate(ctx, databaseURL, "up"); migrateErr != nil {
			t.Errorf("restore migration 29 during cleanup: %v", migrateErr)
			return
		}
		if _, deleteErr := pool.Exec(ctx, `DELETE FROM payments WHERE id=$1`, legacyPaymentID); deleteErr != nil {
			t.Errorf("delete legacy payment fixture: %v", deleteErr)
		}
		if _, deleteErr := pool.Exec(ctx, `DELETE FROM billing_accounts WHERE id=$1`, legacyAccountID); deleteErr != nil {
			t.Errorf("delete legacy account fixture: %v", deleteErr)
		}
	})

	require.NoError(t, database.Migrate(ctx, databaseURL, "down"))
	requireMigrationVersion(t, ctx, pool, 26)
	requireTableAbsent(t, ctx, pool, "checkout_sessions")

	_, err = pool.Exec(ctx, `INSERT INTO billing_accounts(id,name,external_ref)
		VALUES($1,'Hosted migration legacy account',$2)`, legacyAccountID, "migration-legacy-"+uuid.NewString())
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO payments(
		id,account_id,provider,provider_order_id,status,amount_minor,currency,
		operation_ref,purpose,provider_receipt,provider_environment
	) VALUES($1,$2,'razorpay',$3,'created',500,'INR',$4,'subscription',$5,'test')`,
		legacyPaymentID, legacyAccountID, legacyOrderID, legacyOperationRef, "receipt-"+uuid.NewString()[:8])
	require.NoError(t, err)

	require.NoError(t, database.Migrate(ctx, databaseURL, "up"))
	requireMigrationVersion(t, ctx, pool, 29)

	var purpose, contract, merchantAccount, providerObjectID string
	require.NoError(t, pool.QueryRow(ctx, `SELECT purpose,checkout_contract,
		provider_merchant_account,provider_object_id FROM payments WHERE id=$1`, legacyPaymentID).
		Scan(&purpose, &contract, &merchantAccount, &providerObjectID))
	require.Equal(t, "subscription_transition", purpose)
	require.Equal(t, "legacy_provider", contract)
	require.Equal(t, "legacy-unscoped", merchantAccount)
	require.Equal(t, legacyOrderID, providerObjectID)

	require.NoError(t, database.Migrate(ctx, databaseURL, "down"))
	requireMigrationVersion(t, ctx, pool, 28)
	require.NoError(t, database.Migrate(ctx, databaseURL, "down"))
	requireMigrationVersion(t, ctx, pool, 27)
	require.NoError(t, database.Migrate(ctx, databaseURL, "down"))
	requireMigrationVersion(t, ctx, pool, 26)
	requireTableAbsent(t, ctx, pool, "checkout_sessions")

	var restoredPurpose, restoredOrderID string
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT purpose,provider_order_id FROM payments WHERE id=$1`, legacyPaymentID).
		Scan(&restoredPurpose, &restoredOrderID))
	require.Equal(t, "subscription", restoredPurpose)
	require.Equal(t, legacyOrderID, restoredOrderID)

	require.NoError(t, database.Migrate(ctx, databaseURL, "up"))
	requireMigrationVersion(t, ctx, pool, 29)
}

func requireDatabaseURL(t *testing.T) string {
	t.Helper()
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		t.Fatal("DATABASE_URL is required")
	}
	return databaseURL
}

func databaseURLWithName(t *testing.T, rawURL, databaseName string) string {
	t.Helper()
	parsed, err := url.Parse(rawURL)
	require.NoError(t, err)
	parsed.Path = "/" + databaseName
	return parsed.String()
}

func requireMigrationVersion(t *testing.T, ctx context.Context, pool *pgxpool.Pool, expected int64) {
	t.Helper()
	var version int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT version_id FROM public.goose_db_version
		WHERE is_applied ORDER BY id DESC LIMIT 1`).Scan(&version))
	require.Equal(t, expected, version)
}

func requireTableAbsent(t *testing.T, ctx context.Context, pool *pgxpool.Pool, table string) {
	t.Helper()
	var exists bool
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT to_regclass('billmesh.'||$1) IS NOT NULL`, table).Scan(&exists))
	require.False(t, exists, table)
}
