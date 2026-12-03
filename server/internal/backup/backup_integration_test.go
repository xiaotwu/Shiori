package backup

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/xiaotwu/shiori/server/internal/config"
	"github.com/xiaotwu/shiori/server/internal/db"
)

// scratchDatabase creates an empty database for one test, so pg_dump and
// pg_restore --clean never touch anything else on the server.
func scratchDatabase(t *testing.T, ctx context.Context) string {
	t.Helper()
	dsn := config.Env("SHIORI_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set SHIORI_TEST_DATABASE_URL to run the PostgreSQL integration test")
	}
	for _, tool := range []string{"pg_dump", "pg_restore"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("%s is required for backup tests", tool)
		}
	}
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	name := "shiori_backup_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	identifier := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+identifier); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		if _, err := admin.Exec(cleanup, "DROP DATABASE IF EXISTS "+identifier+" WITH (FORCE)"); err != nil {
			t.Errorf("drop test database: %v", err)
		}
		_ = admin.Close(cleanup)
	})
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + name
	return parsed.String()
}

func useDatabase(t *testing.T, ctx context.Context, dsn string) {
	t.Helper()
	db.Close()
	if err := db.InitContext(ctx, dsn); err != nil {
		t.Fatal(err)
	}
}

func TestBackupAndRestoreRoundTrip(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	source := scratchDatabase(t, ctx)
	useDatabase(t, ctx, source)
	t.Cleanup(db.Close)
	if err := db.MigrateContext(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool().Exec(ctx, `INSERT INTO users (email, password_hash, display_name, avatar_color)
		VALUES ('kept@example.test', 'x', 'Kept', '#000000')`); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	storageDir := filepath.Join(root, "files")
	if err := os.MkdirAll(filepath.Join(storageDir, "objects", "assets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(storageDir, "objects", ".tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storageDir, "objects", "assets", "a"), []byte("image bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storageDir, "objects", ".tmp", "partial"), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Dir: filepath.Join(root, "backups"), Keep: 2, StorageDir: storageDir, DatabaseURL: source}

	record, err := RunNow(ctx, cfg, db.RequiredSchema())
	if err != nil || record.Status != "succeeded" || record.FileName == nil {
		t.Fatalf("backup %+v %v", record, err)
	}
	if _, err := RunNow(ctx, cfg, db.RequiredSchema()); err != nil {
		t.Fatal(err)
	}
	if _, err := RunNow(ctx, cfg, db.RequiredSchema()); err != nil {
		t.Fatal(err)
	}
	history, err := List(ctx, 10)
	if err != nil || len(history) != 2 {
		t.Fatalf("retention kept %d backups, want 2: %v", len(history), err)
	}
	archives, _ := filepath.Glob(filepath.Join(cfg.Dir, "shiori-*.tar.gz"))
	if len(archives) != 2 {
		t.Fatalf("%d archive files on disk, want 2", len(archives))
	}

	// Restore into a different, empty database and files directory.
	target := scratchDatabase(t, ctx)
	useDatabase(t, ctx, target)
	restoredFiles := filepath.Join(root, "restored", "files")
	if err := os.MkdirAll(restoredFiles, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(restoredFiles, "old"), []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	restoreCfg := Config{Dir: cfg.Dir, Keep: 5, StorageDir: restoredFiles, DatabaseURL: target}
	if _, err := Restore(ctx, restoreCfg, archives[0], db.RequiredSchema()-1); err == nil || !strings.Contains(err.Error(), "newer Shiori") {
		t.Fatalf("an older binary restored a newer schema: %v", err)
	}
	result, err := Restore(ctx, restoreCfg, archives[0], db.RequiredSchema())
	if err != nil {
		t.Fatal(err)
	}
	var email string
	if err := db.Pool().QueryRow(ctx, `SELECT email FROM users`).Scan(&email); err != nil || email != "kept@example.test" {
		t.Fatalf("restored user %q %v", email, err)
	}
	if err := db.CheckSchema(ctx); err != nil {
		t.Fatalf("restored schema: %v", err)
	}
	// The dump caught its own backup mid-run; that row must not block new ones.
	var pending int
	if err := db.Pool().QueryRow(ctx, `SELECT count(*) FROM shiori_backups WHERE status IN ('queued', 'running')`).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("%d backups left pending after restore: %v", pending, err)
	}
	if _, err := RunNow(ctx, restoreCfg, db.RequiredSchema()); err != nil {
		t.Fatalf("could not back up the restored instance: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(restoredFiles, "objects", "assets", "a")); err != nil || string(got) != "image bytes" {
		t.Fatalf("restored file %q %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(restoredFiles, "objects", ".tmp", "partial")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a partial upload was backed up: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(result.PreviousFiles, "old")); err != nil || string(got) != "before" {
		t.Fatalf("previous files were not kept aside: %q %v", got, err)
	}
}

func TestSchedulerQueuesOneBackupAtATime(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	dsn := scratchDatabase(t, ctx)
	useDatabase(t, ctx, dsn)
	t.Cleanup(db.Close)
	if err := db.MigrateContext(ctx); err != nil {
		t.Fatal(err)
	}
	var actor uuid.UUID
	if err := db.Pool().QueryRow(ctx, `INSERT INTO users (email, password_hash, display_name, avatar_color)
		VALUES ('admin@example.test', 'x', 'Admin', '#000000') RETURNING id`).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	if _, err := Request(ctx, actor); err != nil {
		t.Fatal(err)
	}
	if _, err := Request(ctx, actor); !errors.Is(err, ErrPending) {
		t.Fatalf("queued a second backup while one was pending: %v", err)
	}

	cfg := Config{Dir: t.TempDir(), Interval: 24 * time.Hour, Keep: 3, DatabaseURL: dsn}
	if err := step(ctx, cfg, db.RequiredSchema()); err != nil {
		t.Fatal(err)
	}
	history, err := List(ctx, 10)
	if err != nil || len(history) != 1 || history[0].Status != "succeeded" || history[0].Trigger != "manual" {
		t.Fatalf("after the first step %+v %v", history, err)
	}
	// A fresh success means no scheduled backup is due yet.
	if err := step(ctx, cfg, db.RequiredSchema()); err != nil {
		t.Fatal(err)
	}
	if history, _ = List(ctx, 10); len(history) != 1 {
		t.Fatalf("scheduled a backup too early: %+v", history)
	}
	// Once the last success is older than the interval, one is scheduled.
	if _, err := db.Pool().Exec(ctx, `UPDATE shiori_backups SET created_at = created_at - INTERVAL '25 hours'`); err != nil {
		t.Fatal(err)
	}
	if err := step(ctx, cfg, db.RequiredSchema()); err != nil {
		t.Fatal(err)
	}
	if history, _ = List(ctx, 10); len(history) != 2 || history[0].Trigger != "schedule" || history[0].Status != "succeeded" {
		t.Fatalf("no scheduled backup after the interval: %+v", history)
	}
}
