package database

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRuntimeConnectionsUseURLSchema(t *testing.T) {
	cfg, err := poolConfig("postgres://user:password@localhost:5432/billmesh?sslmode=disable&search_path=billmesh_dev")
	require.NoError(t, err)

	require.Equal(t, `"billmesh_dev"`, cfg.ConnConfig.RuntimeParams["search_path"])
}

func TestRuntimeDatabasePoolHasFiniteConnectionLimits(t *testing.T) {
	cfg, err := poolConfig("postgres://user:password@localhost:5432/billmesh?sslmode=disable&search_path=billmesh_test")
	require.NoError(t, err)
	configurePoolLimits(cfg)

	require.Equal(t, int32(20), cfg.MaxConns)
	require.Equal(t, int32(2), cfg.MinConns)
	require.Equal(t, time.Hour, cfg.MaxConnLifetime)
	require.Equal(t, 15*time.Minute, cfg.MaxConnIdleTime)
}

func TestDatabaseURLSchemaValidation(t *testing.T) {
	valid63Characters := "s" + strings.Repeat("a", 62)
	for name, tc := range map[string]struct {
		databaseURL string
		want        string
		wantErr     string
	}{
		"valid": {
			databaseURL: "postgres://user:password@localhost:5432/billmesh?search_path=billmesh_dev",
			want:        "billmesh_dev",
		},
		"valid maximum length": {
			databaseURL: "postgres://user:password@localhost:5432/billmesh?search_path=" + valid63Characters,
			want:        valid63Characters,
		},
		"missing": {
			databaseURL: "postgres://user:password@localhost:5432/billmesh",
			wantErr:     "exactly one schema name",
		},
		"empty": {
			databaseURL: "postgres://user:password@localhost:5432/billmesh?search_path=",
			wantErr:     "exactly one schema name",
		},
		"duplicate": {
			databaseURL: "postgres://user:password@localhost:5432/billmesh?search_path=one&search_path=two",
			wantErr:     "exactly one schema name",
		},
		"schema list": {
			databaseURL: "postgres://user:password@localhost:5432/billmesh?search_path=one%2Cpublic",
			wantErr:     "valid PostgreSQL schema name",
		},
		"SQL fragment": {
			databaseURL: "postgres://user:password@localhost:5432/billmesh?search_path=one%3BDROP+SCHEMA+public",
			wantErr:     "valid PostgreSQL schema name",
		},
		"leading digit": {
			databaseURL: "postgres://user:password@localhost:5432/billmesh?search_path=1schema",
			wantErr:     "valid PostgreSQL schema name",
		},
		"too long": {
			databaseURL: "postgres://user:password@localhost:5432/billmesh?search_path=" + valid63Characters + "a",
			wantErr:     "valid PostgreSQL schema name",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := schemaFromDatabaseURL(tc.databaseURL)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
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
