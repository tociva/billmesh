package database

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRuntimeConnectionsUseConfiguredSchema(t *testing.T) {
	cfg, err := poolConfig("postgres://user:password@localhost:5432/billmesh?sslmode=disable", "billmesh_dev")
	require.NoError(t, err)

	require.Equal(t, `"billmesh_dev"`, cfg.ConnConfig.RuntimeParams["search_path"])
}

func TestRuntimeDatabasePoolHasFiniteConnectionLimits(t *testing.T) {
	cfg, err := poolConfig("postgres://user:password@localhost:5432/billmesh?sslmode=disable", "billmesh_test")
	require.NoError(t, err)
	configurePoolLimits(cfg)

	require.Equal(t, int32(20), cfg.MaxConns)
	require.Equal(t, int32(2), cfg.MinConns)
	require.Equal(t, time.Hour, cfg.MaxConnLifetime)
	require.Equal(t, 15*time.Minute, cfg.MaxConnIdleTime)
}

func TestDatabaseSchemaValidation(t *testing.T) {
	valid63Characters := "s" + strings.Repeat("a", 62)
	for name, tc := range map[string]struct {
		schema  string
		wantErr string
	}{
		"valid": {
			schema: "billmesh_dev",
		},
		"valid maximum length": {
			schema: valid63Characters,
		},
		"missing": {
			schema:  "",
			wantErr: "valid PostgreSQL schema name",
		},
		"schema list": {
			schema:  "one,public",
			wantErr: "valid PostgreSQL schema name",
		},
		"SQL fragment": {
			schema:  "one;DROP SCHEMA public",
			wantErr: "valid PostgreSQL schema name",
		},
		"leading digit": {
			schema:  "1schema",
			wantErr: "valid PostgreSQL schema name",
		},
		"too long": {
			schema:  valid63Characters + "a",
			wantErr: "valid PostgreSQL schema name",
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := validateSchemaName(tc.schema)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestMigrationURLUsesConfiguredSchemaThenPublic(t *testing.T) {
	databaseURL, err := withSearchPath(
		"postgres://user:password@localhost:5432/billmesh?sslmode=disable&search_path=billmesh_dev",
		quoteSchema("billmesh_dev")+",public",
	)
	require.NoError(t, err)

	parsed, err := url.Parse(databaseURL)
	require.NoError(t, err)
	require.Equal(t, "disable", parsed.Query().Get("sslmode"))
	require.Equal(t, `"billmesh_dev",public`, parsed.Query().Get("search_path"))
}
