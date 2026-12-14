package database

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

const schemaPlaceholder = "{{schema}}"

var schemaNamePattern = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

type schemaMigrationFS struct {
	fs.FS
	quotedSchema string
}

type renderedMigrationFile struct {
	*bytes.Reader
	info fs.FileInfo
}

func (f *renderedMigrationFile) Close() error               { return nil }
func (f *renderedMigrationFile) Stat() (fs.FileInfo, error) { return f.info, nil }

type renderedMigrationFileInfo struct {
	fs.FileInfo
	size int64
}

func (i renderedMigrationFileInfo) Size() int64 { return i.size }

func (m schemaMigrationFS) Open(name string) (fs.File, error) {
	file, err := m.FS.Open(name)
	if err != nil {
		return nil, err
	}
	if filepath.Ext(name) != ".sql" {
		return file, nil
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	raw, err := io.ReadAll(file)
	if err != nil {
		file.Close()
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	rendered := bytes.ReplaceAll(raw, []byte(schemaPlaceholder), []byte(m.quotedSchema))
	if bytes.Contains(rendered, []byte(schemaPlaceholder)) {
		return nil, fmt.Errorf("migration %q contains an unresolved schema placeholder", name)
	}
	return &renderedMigrationFile{
		Reader: bytes.NewReader(rendered),
		info:   renderedMigrationFileInfo{FileInfo: info, size: int64(len(rendered))},
	}, nil
}

func Open(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	cfg, err := poolConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database URL: %w", err)
	}
	configurePoolLimits(cfg)
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return pool, nil
}

func configurePoolLimits(cfg *pgxpool.Config) {
	cfg.MaxConns = 20
	cfg.MinConns = 2
	cfg.MaxConnLifetime = time.Hour
	cfg.MaxConnIdleTime = 15 * time.Minute
}

func poolConfig(databaseURL string) (*pgxpool.Config, error) {
	schema, err := schemaFromDatabaseURL(databaseURL)
	if err != nil {
		return nil, err
	}
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, err
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = quoteSchema(schema)
	return cfg, nil
}

func Migrate(ctx context.Context, databaseURL, command string) error {
	schema, err := schemaFromDatabaseURL(databaseURL)
	if err != nil {
		return fmt.Errorf("configure database schema: %w", err)
	}
	quotedSchema := quoteSchema(schema)
	sub, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		return err
	}
	goose.SetBaseFS(schemaMigrationFS{FS: sub, quotedSchema: quotedSchema})
	// The version table must be available before the baseline creates the
	// configured application schema.
	goose.SetTableName("public.goose_db_version")
	migrationURL, err := withSearchPath(databaseURL, quotedSchema+",public")
	if err != nil {
		return fmt.Errorf("configure migration database URL: %w", err)
	}
	db, err := goose.OpenDBWithDriver("pgx", migrationURL)
	if err != nil {
		return fmt.Errorf("open migration database: %w", err)
	}
	defer db.Close()
	switch command {
	case "up":
		return goose.UpContext(ctx, db, ".")
	case "down":
		return goose.DownContext(ctx, db, ".")
	case "status":
		return goose.StatusContext(ctx, db, ".")
	default:
		return fmt.Errorf("unsupported migration command %q", command)
	}
}

func schemaFromDatabaseURL(databaseURL string) (string, error) {
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		return "", fmt.Errorf("parse database URL: %w", err)
	}
	values, ok := parsed.Query()["search_path"]
	if !ok || len(values) != 1 || values[0] == "" {
		return "", errors.New("DATABASE_URL search_path must contain exactly one schema name")
	}
	schema := values[0]
	if strings.TrimSpace(schema) != schema || !schemaNamePattern.MatchString(schema) {
		return "", errors.New("DATABASE_URL search_path must be a valid PostgreSQL schema name")
	}
	return schema, nil
}

func quoteSchema(schema string) string {
	return pgx.Identifier{schema}.Sanitize()
}

func withSearchPath(databaseURL, searchPath string) (string, error) {
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		return "", err
	}
	query := parsed.Query()
	query.Set("search_path", searchPath)
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}
