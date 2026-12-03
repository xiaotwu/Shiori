package db

import (
	"context"
	"fmt"
	"io/fs"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/xiaotwu/shiori/server/internal/config"
)

// Every embedded SQL file must be registered once, in numeric order, so a
// new migration cannot ship without running and none can be skipped.
func TestMigrationListMatchesEmbeddedFiles(t *testing.T) {
	files, err := fs.Glob(migrationFiles, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != len(migrations) {
		t.Fatalf("%d embedded files, %d registered migrations", len(files), len(migrations))
	}
	for index, path := range migrations {
		if files[index] != path {
			t.Fatalf("migration %d is %s, embedded file is %s", index+1, path, files[index])
		}
		if want := fmt.Sprintf("migrations/%03d_", index+1); !strings.HasPrefix(path, want) {
			t.Fatalf("migration %d is named %s, want prefix %s", index+1, path, want)
		}
	}
}

// migrationDatabase points the package pool at a fresh, empty schema.
func migrationDatabase(t *testing.T) (context.Context, *pgx.Conn, string) {
	t.Helper()
	dsn := config.Env("SHIORI_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set SHIORI_TEST_DATABASE_URL to run the PostgreSQL migration tests")
	}
	isolated, err := url.Parse(dsn)
	if err != nil || (isolated.Scheme != "postgres" && isolated.Scheme != "postgresql") {
		t.Fatal("SHIORI_TEST_DATABASE_URL must be a PostgreSQL URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := pgx.Identifier{"shiori_migration_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")}.Sanitize()
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if _, err := admin.Exec(cleanupCtx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); err != nil {
			t.Errorf("drop test schema: %v", err)
		}
		_ = admin.Close(cleanupCtx)
	})
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	params := isolated.Query()
	params.Set("search_path", strings.Trim(schema, `"`))
	isolated.RawQuery = params.Encode()
	if err := InitContext(ctx, isolated.String()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(Close)
	return ctx, admin, schema
}

func TestMigrateFreshDatabaseIsIdempotentAndSerialized(t *testing.T) {
	ctx, _, _ := migrationDatabase(t)

	// Two replicas starting together must both succeed without double-applying.
	errs := make(chan error, 2)
	for range 2 {
		go func() { errs <- MigrateContext(ctx) }()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if err := MigrateContext(ctx); err != nil {
		t.Fatalf("re-running migrations: %v", err)
	}
	if err := CheckSchema(ctx); err != nil {
		t.Fatal(err)
	}
	installed, required, err := SchemaVersions(ctx)
	if err != nil || installed != len(migrations) || required != len(migrations) {
		t.Fatalf("installed=%d required=%d err=%v, want %d", installed, required, err, len(migrations))
	}
}

func TestMigrateRefusesNewerOrGappedHistory(t *testing.T) {
	ctx, admin, schema := migrationDatabase(t)
	if err := MigrateContext(ctx); err != nil {
		t.Fatal(err)
	}

	newer := len(migrations) + 1
	if _, err := admin.Exec(ctx, "INSERT INTO "+schema+".openjam_schema_migrations (version) VALUES ($1)", newer); err != nil {
		t.Fatal(err)
	}
	if err := MigrateContext(ctx); err == nil || !strings.Contains(err.Error(), "binary supports") {
		t.Fatalf("migrating a newer schema: %v", err)
	}

	if _, err := admin.Exec(ctx, "DELETE FROM "+schema+".openjam_schema_migrations WHERE version = 2"); err != nil {
		t.Fatal(err)
	}
	if err := CheckSchema(ctx); err == nil || !strings.Contains(err.Error(), "gaps") {
		t.Fatalf("checking a gapped history: %v", err)
	}
}
