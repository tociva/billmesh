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
)

func TestBillmeshBaselineFromFreshDatabase(t *testing.T) {
	ctx := context.Background()
	databaseURL := requireDatabaseURL(t)
	databaseName := "billmesh_migration_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	const schema = "configured_test_schema"
	temporaryURL := databaseURLWithNameAndSchema(t, databaseURL, databaseName, schema)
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

	require.NoError(t, database.Migrate(ctx, temporaryURL, schema, "up"))

	pool, err := pgxpool.New(ctx, temporaryURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	var currentSchema string
	require.NoError(t, pool.QueryRow(ctx, `SELECT current_schema()`).Scan(&currentSchema))
	require.Equal(t, schema, currentSchema)
	requireMigrationVersion(t, ctx, pool, 1)
	for _, table := range []string{"checkout_sessions", "credit_pack_purchases", "product_checkout_configurations"} {
		var exists bool
		require.NoError(t, pool.QueryRow(ctx,
			`SELECT to_regclass($1) IS NOT NULL`, table).Scan(&exists))
		require.True(t, exists, table)
	}
	var leakedIntoPublic bool
	require.NoError(t, pool.QueryRow(ctx, `SELECT to_regclass('public.checkout_sessions') IS NOT NULL`).Scan(&leakedIntoPublic))
	require.False(t, leakedIntoPublic)
	for _, column := range []string{"provider_order_id", "provider_receipt", "checkout_confirmation_hash", "checkout_confirmed_at"} {
		requireColumnAbsent(t, ctx, pool, "payments", column)
	}
	for _, column := range []string{"provider_object_id", "provider_idempotency_reference"} {
		requireColumnPresent(t, ctx, pool, "payments", column)
	}
	for _, table := range []string{"provider_events", "reconciliation_attempts", "reconciliation_issues"} {
		requireColumnPresent(t, ctx, pool, table, "provider_object_id")
		requireColumnAbsent(t, ctx, pool, table, "provider_order_id")
	}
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

func databaseURLWithNameAndSchema(t *testing.T, rawURL, databaseName, schema string) string {
	t.Helper()
	parsed, err := url.Parse(databaseURLWithName(t, rawURL, databaseName))
	require.NoError(t, err)
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func requireMigrationVersion(t *testing.T, ctx context.Context, pool *pgxpool.Pool, expected int64) {
	t.Helper()
	var version int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT version_id FROM public.goose_db_version
		WHERE is_applied ORDER BY id DESC LIMIT 1`).Scan(&version))
	require.Equal(t, expected, version)
}

func requireColumnPresent(t *testing.T, ctx context.Context, pool *pgxpool.Pool, table, column string) {
	t.Helper()
	var exists bool
	require.NoError(t, pool.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM information_schema.columns
		WHERE table_schema=current_schema() AND table_name=$1 AND column_name=$2
	)`, table, column).Scan(&exists))
	require.True(t, exists, table+"."+column)
}

func requireColumnAbsent(t *testing.T, ctx context.Context, pool *pgxpool.Pool, table, column string) {
	t.Helper()
	var exists bool
	require.NoError(t, pool.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM information_schema.columns
		WHERE table_schema=current_schema() AND table_name=$1 AND column_name=$2
	)`, table, column).Scan(&exists))
	require.False(t, exists, table+"."+column)
}
