// Package db owns the pgx pool and the migration runner. The runner executes the
// vendored prisma/migrations/*/migration.sql files verbatim (they are plain SQL,
// verified against the reference schema) and mirrors Prisma's bookkeeping so the
// reference toolchain can keep operating on the same database afterwards.
package db

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations
var migrationsFS embed.FS

type DB struct {
	Pool   *pgxpool.Pool
	Schema string
}

// SchemaFromURL extracts `?schema=` from DATABASE_URL (Prisma's convention,
// src/lib/prisma.ts:868-878). Empty means the default search_path.
func SchemaFromURL(databaseURL string) string {
	u, err := url.Parse(databaseURL)
	if err != nil {
		return ""
	}
	return u.Query().Get("schema")
}

// Connect opens a pool against DATABASE_URL. When the URL carries ?schema= the
// pool runs with that search_path for every connection.
func Connect(ctx context.Context, databaseURL string) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, err
	}
	// Pool sizing is env-driven so a small host can cap it: MAX_CONNS bounds the
	// total, MIN_CONNS keeps a warm floor. Defaults match the reference's
	// Prisma pool (num_cpus * 2 + 1, capped at 10) for a 4-core box.
	cfg.MaxConns = int32(envInt("DB_MAX_CONNS", 10))
	cfg.MinConns = int32(envInt("DB_MIN_CONNS", 0))
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.HealthCheckPeriod = time.Minute
	// UMAMI_SQL_TRACE=1 logs one line per statement with its duration: the
	// measurement used to decide whether the send path is round-trip bound.
	if os.Getenv("UMAMI_SQL_TRACE") == "1" {
		cfg.ConnConfig.Tracer = &sqlTracer{}
	}

	schema := SchemaFromURL(databaseURL)
	if schema != "" {
		if cfg.ConnConfig.RuntimeParams == nil {
			cfg.ConnConfig.RuntimeParams = map[string]string{}
		}
		cfg.ConnConfig.RuntimeParams["search_path"] = schema
	}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &DB{Pool: pool, Schema: schema}, nil
}

func (d *DB) Close() {
	if d.Pool != nil {
		d.Pool.Close()
	}
}

func migrationNames(fsys fs.FS) ([]string, error) {
	entries, err := fs.ReadDir(fsys, "migrations")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// Migrate applies every vendored migration that has not been recorded yet.
//
// It writes two bookkeeping records per migration:
//   - `_prisma_migrations` (id=uuid, checksum=sha256(file)), exactly the shape
//     `prisma migrate deploy` writes, so the reference toolchain reports
//     "No pending migrations to apply." instead of re-creating the schema;
//   - `schema_migrations`, our own ledger (name + checksum + applied_at).
func (d *DB) Migrate(ctx context.Context) error {
	names, err := migrationNames(migrationsFS)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return errors.New("no vendored migrations found")
	}

	if _, err := d.Pool.Exec(ctx, `
		create table if not exists schema_migrations (
			name       varchar(255) primary key,
			checksum   varchar(64) not null,
			applied_at timestamptz not null default now()
		)`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}
	if _, err := d.Pool.Exec(ctx, `
		create table if not exists "_prisma_migrations" (
			id                  varchar(36) not null primary key,
			checksum            varchar(64) not null,
			finished_at         timestamptz,
			migration_name      varchar(255) not null,
			logs                text,
			rolled_back_at      timestamptz,
			started_at          timestamptz not null default now(),
			applied_steps_count integer not null default 0
		)`); err != nil {
		return fmt.Errorf("create _prisma_migrations: %w", err)
	}

	applied, err := d.appliedSet(ctx)
	if err != nil {
		return err
	}

	for _, name := range names {
		if applied[name] {
			continue
		}
		rel := "migrations/" + name + "/migration.sql"
		sqlBytes, err := fs.ReadFile(migrationsFS, rel)
		if err != nil {
			return fmt.Errorf("read %s: %w", rel, err)
		}
		log.Printf("db: applying migration %s", name)
		if err := d.applyOne(ctx, name, sha256Hex(sqlBytes), string(sqlBytes)); err != nil {
			return fmt.Errorf("migration %s: %w", name, err)
		}
	}
	return nil
}

// appliedSet returns the union of both ledgers: our own schema_migrations and
// Prisma's _prisma_migrations (finished, not rolled back).
//
// Reading only schema_migrations was a real defect: a database already migrated
// by Prisma (the takeover case — an existing umami deployment) looked empty, so
// the runner replayed 01_init and died on `relation "user" already exists`
// (42P07). The union makes either ledger sufficient.
func (d *DB) appliedSet(ctx context.Context) (map[string]bool, error) {
	rows, err := d.Pool.Query(ctx, `
		select name from schema_migrations
		union
		select migration_name from "_prisma_migrations"
		where finished_at is not null and rolled_back_at is null`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	applied := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		applied[n] = true
	}
	return applied, rows.Err()
}

// applyOne mirrors `prisma migrate deploy`: the migration SQL and the bookkeeping
// row commit together, so a failed migration leaves nothing behind.
func (d *DB) applyOne(ctx context.Context, name, checksum, sqlBody string) error {
	tx, err := d.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// The migration files contain many statements; pgx sends them through the
	// simple protocol with Exec, which PostgreSQL accepts inside a transaction.
	if _, err := tx.Exec(ctx, sqlBody); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`insert into schema_migrations (name, checksum) values ($1, $2)`, name, checksum); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		insert into "_prisma_migrations"
			(id, checksum, finished_at, migration_name, logs, rolled_back_at, started_at, applied_steps_count)
		values ($1, $2, now(), $3, null, null, now(), 1)`,
		uuid.NewString(), checksum, name); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Pending lists migrations that are not applied yet (used for startup logging).
func Pending(ctx context.Context, d *DB) ([]string, error) {
	names, err := migrationNames(migrationsFS)
	if err != nil {
		return nil, err
	}
	applied, err := d.appliedSet(ctx)
	if err != nil {
		if strings.Contains(err.Error(), "does not exist") {
			return names, nil
		}
		return nil, err
	}
	var pending []string
	for _, n := range names {
		if !applied[n] {
			pending = append(pending, n)
		}
	}
	return pending, nil
}

// CountMigrations reports how many vendored migrations exist (for logs/tests).
func CountMigrations() int {
	names, err := migrationNames(migrationsFS)
	if err != nil {
		return 0
	}
	return len(names)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Tx runs fn inside a transaction.
func (d *DB) Tx(ctx context.Context, fn func(pgx.Tx) error) error {
	tx, err := d.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// envInt reads a positive integer environment variable with a default; a
// malformed value keeps the default rather than failing startup.
func envInt(name string, def int) int {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

// sqlTracer counts and logs statements (development only).
type sqlTracer struct{}

type sqlTraceQueryKey struct{}

func (t *sqlTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	ctx = context.WithValue(ctx, sqlTraceStartKey{}, time.Now())
	return context.WithValue(ctx, sqlTraceQueryKey{}, data.SQL)
}

func (t *sqlTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	start, _ := ctx.Value(sqlTraceStartKey{}).(time.Time)
	q, _ := ctx.Value(sqlTraceQueryKey{}).(string)
	oneLine := strings.ReplaceAll(strings.TrimSpace(data.CommandTag.String()), "\n", " ")
	log.Printf("SQL %7.2fms %s tag=%s", float64(time.Since(start).Microseconds())/1000.0,
		truncateSQL(q), oneLine)
}

type sqlTraceStartKey struct{}

func truncateSQL(q string) string {
	q = strings.Join(strings.Fields(q), " ")
	if len(q) > 90 {
		return q[:90] + "..."
	}
	return q
}
