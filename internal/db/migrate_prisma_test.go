package db

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// TestMigrateFromPrismaDatabase covers the takeover direction the stage 1–6
// checks never exercised: a database that Prisma migrated first, then the Go
// runner takes over. Before the ledger union this replayed 01_init and failed
// with 42P07 (relation "user" already exists).
//
// The test is an integration test: set UMAMI_IT=1 with a reachable PostgreSQL
// (UMAMI_IT_DSN, default postgresql://umami@127.0.0.1:55432/postgres) and the
// reference checkout that has prisma/migrations + node_modules
// (UMAMI_REF_DIR, default ~/workspace/builds/umami-ref).
func TestMigrateFromPrismaDatabase(t *testing.T) {
	if os.Getenv("UMAMI_IT") != "1" {
		t.Skip("integration test: set UMAMI_IT=1")
	}
	dsn := envOr("UMAMI_IT_DSN", "postgresql://umami@127.0.0.1:55432/postgres")
	refDir := envOr("UMAMI_REF_DIR", os.Getenv("HOME")+"/workspace/builds/umami-ref")
	scratch := "umami_it_prisma_takeover"

	admin, err := pgx.Connect(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer admin.Close(context.Background())
	for _, stmt := range []string{
		`drop database if exists ` + scratch + ` with (force)`,
		`create database ` + scratch,
	} {
		if _, err := admin.Exec(context.Background(), stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	scratchDSN := replaceDatabase(dsn, scratch)

	// 1. Prisma migrates the database *only up to migration 20*: a copied
	//    migrations directory with 01..20 and the reference's prisma setup.
	work := filepath.Join(os.Getenv("HOME"), ".cache", "umami-it-prisma")
	if err := os.RemoveAll(work); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(work, "prisma"), 0o755); err != nil {
		t.Fatal(err)
	}
	srcMigrations := filepath.Join(refDir, "prisma", "migrations")
	entries, err := os.ReadDir(srcMigrations)
	if err != nil {
		t.Fatalf("read %s: %v", srcMigrations, err)
	}
	kept := 0
	for _, e := range entries {
		if !e.IsDir() || migrationIndex(e.Name()) > 20 {
			continue
		}
		from := filepath.Join(srcMigrations, e.Name())
		to := filepath.Join(work, "prisma", "migrations", e.Name())
		if err := copyTree(from, to); err != nil {
			t.Fatal(err)
		}
		kept++
	}
	if kept != 20 {
		t.Fatalf("expected 20 migrations copied, got %d", kept)
	}
	copyFile(t, filepath.Join(refDir, "prisma", "schema.prisma"), filepath.Join(work, "prisma", "schema.prisma"))
	copyFile(t, filepath.Join(refDir, "prisma.config.ts"), filepath.Join(work, "prisma.config.ts"))
	if err := linkNodeModules(refDir, work); err != nil {
		t.Fatal(err)
	}

	prismaDeploy(t, work, scratchDSN)

	// 2. Seed a row so data preservation is observable.
	conn, err := pgx.Connect(context.Background(), scratchDSN)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(context.Background(),
		`insert into "user" (user_id, username, password, role)
		 values ('11111111-1111-4111-8111-111111111111', 'takeover', 'x', 'admin')`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	conn.Close(context.Background())

	var before int
	checkConn, _ := pgx.Connect(context.Background(), scratchDSN)
	if err := checkConn.QueryRow(context.Background(), `select count(*) from "user"`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	checkConn.Close(context.Background())

	// 3. The Go runner takes over: it must apply exactly 21..27.
	d, err := Connect(context.Background(), scratchDSN)
	if err != nil {
		t.Fatalf("connect scratch: %v", err)
	}
	defer d.Close()
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate after prisma: %v", err)
	}

	checkConn, _ = pgx.Connect(context.Background(), scratchDSN)
	defer checkConn.Close(context.Background())
	var after int
	if err := checkConn.QueryRow(context.Background(), `select count(*) from "user"`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("data changed: %d rows before, %d after", before, after)
	}
	var goLedger, prismaLedger int
	_ = checkConn.QueryRow(context.Background(), `select count(*) from schema_migrations`).Scan(&goLedger)
	_ = checkConn.QueryRow(context.Background(),
		`select count(*) from "_prisma_migrations" where finished_at is not null`).Scan(&prismaLedger)
	// schema_migrations records only what *this* runner applied (21..27); the
	// Prisma ledger keeps all 27. The union is what makes a second run a no-op.
	if goLedger != 7 || prismaLedger != 27 {
		t.Fatalf("ledgers: schema_migrations=%d _prisma_migrations=%d, want 7/27", goLedger, prismaLedger)
	}
	var replayed int
	_ = checkConn.QueryRow(context.Background(),
		`select count(*) from schema_migrations where name < '21'`).Scan(&replayed)
	if replayed != 0 {
		t.Fatalf("runner re-recorded %d pre-existing migrations", replayed)
	}
	// A second Migrate() must be a no-op (the union sees both ledgers).
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("second migrate: %v", err)
	}

	// 4. Prisma itself must agree there is nothing left to apply.
	out := prismaDeployRaw(t, work, scratchDSN)
	if !strings.Contains(out, "No pending migrations to apply") {
		t.Fatalf("prisma disagreed after the takeover:\n%s", out)
	}

	_, _ = admin.Exec(context.Background(), `drop database if exists `+scratch+` with (force)`)
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func replaceDatabase(dsn, name string) string {
	i := strings.LastIndex(dsn, "/")
	return dsn[:i+1] + name
}

// migrationIndex reads the numeric prefix of "07_add_x".
func migrationIndex(name string) int {
	n := 0
	for _, r := range name {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func copyTree(from, to string) error {
	return filepath.Walk(from, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		dst := filepath.Join(to, rel)
		if info.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o644)
	})
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func linkNodeModules(refDir, work string) error {
	return os.Symlink(filepath.Join(refDir, "node_modules"), filepath.Join(work, "node_modules"))
}

func prismaDeploy(t *testing.T, work, dsn string) {
	t.Helper()
	out := prismaDeployRaw(t, work, dsn)
	if !strings.Contains(out, "successfully applied") && !strings.Contains(out, "No pending migrations") {
		t.Fatalf("prisma deploy failed:\n%s", out)
	}
}

func prismaDeployRaw(t *testing.T, work, dsn string) string {
	t.Helper()
	cmd := exec.Command("npx", "--no-install", "prisma", "migrate", "deploy")
	cmd.Dir = work
	cmd.Env = append(os.Environ(),
		"DATABASE_URL="+dsn,
		"PRISMA_SCHEMA_ENGINE_BINARY="+os.Getenv("HOME")+"/workspace/tools/prisma-engines/schema-engine",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("prisma migrate deploy: %v\n%s", err, out)
	}
	return string(out)
}

var _ = fmt.Sprintf
