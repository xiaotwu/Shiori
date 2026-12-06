package backup

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/xiaotwu/shiori/server/internal/config"
	"github.com/xiaotwu/shiori/server/internal/db"
)

// testOffsiteBucket points offsite copies at a fresh prefix in the local S3
// fixture, and removes what the test leaves behind.
func testOffsiteBucket(t *testing.T, ctx context.Context) *OffsiteConfig {
	t.Helper()
	endpoint := config.Env("SHIORI_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("set SHIORI_TEST_S3_ENDPOINT for the isolated local S3 fixture")
	}
	if host, _, err := net.SplitHostPort(endpoint); err != nil || (host != "127.0.0.1" && host != "localhost" && host != "::1") {
		t.Fatal("SHIORI_TEST_S3_ENDPOINT must be a loopback address with a port")
	}
	identity, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(t.TempDir(), "offsite.agekey")
	if err := os.WriteFile(keyFile, []byte(identity.String()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHIORI_TEST_OFFSITE_IDENTITY", keyFile)
	cfg := &OffsiteConfig{
		Endpoint: endpoint, Bucket: config.Env("SHIORI_TEST_S3_BUCKET"), Prefix: "offsite-test-" + uuid.NewString()[:8] + "/",
		AccessKeyID: config.Env("SHIORI_TEST_S3_ACCESS_KEY"), SecretAccessKey: config.Env("SHIORI_TEST_S3_SECRET_KEY"),
		Recipients: []age.Recipient{identity.Recipient()}, Keep: 2, Limit: 1 << 30,
	}
	client, err := minio.New(endpoint, &minio.Options{Creds: credentials.NewStaticV4(cfg.AccessKeyID, cfg.SecretAccessKey, "")})
	if err != nil {
		t.Fatal(err)
	}
	if exists, err := client.BucketExists(ctx, cfg.Bucket); err != nil {
		t.Fatal(err)
	} else if !exists {
		if err := client.MakeBucket(ctx, cfg.Bucket, minio.MakeBucketOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		for object := range client.ListObjects(cleanup, cfg.Bucket, minio.ListObjectsOptions{Prefix: cfg.Prefix, Recursive: true}) {
			if object.Err == nil {
				_ = client.RemoveObject(cleanup, cfg.Bucket, object.Key, minio.RemoveObjectOptions{})
			}
		}
	})
	return cfg
}

func TestOffsiteCopyFetchAndRestore(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	offsite := testOffsiteBucket(t, ctx)
	if err := CheckOffsite(ctx, offsite); err != nil {
		t.Fatalf("check: %v", err)
	}

	source := scratchDatabase(t, ctx)
	useDatabase(t, ctx, source)
	t.Cleanup(db.Close)
	if err := db.MigrateContext(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool().Exec(ctx, `INSERT INTO users (email, password_hash, display_name, avatar_color)
		VALUES ('offsite@example.test', 'x', 'Offsite', '#000000')`); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	storageDir := filepath.Join(root, "files")
	if err := os.MkdirAll(filepath.Join(storageDir, "objects", "assets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storageDir, "objects", "assets", "a"), []byte("offsite image"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Dir: filepath.Join(root, "backups"), Keep: 5, StorageDir: storageDir, DatabaseURL: source, Offsite: offsite}

	// Three backups: each is copied as it finishes, and the bucket keeps two.
	var newest Record
	for range 3 {
		record, err := RunNow(ctx, cfg, db.RequiredSchema())
		if err != nil || record.Status != "succeeded" {
			t.Fatalf("backup %+v %v", record, err)
		}
		if record.OffsiteStatus == nil || *record.OffsiteStatus != "uploaded" || record.OffsiteSHA256 == nil || *record.OffsiteBytes <= *record.SizeBytes {
			t.Fatalf("offsite copy not recorded: %+v", record)
		}
		newest = record
		time.Sleep(1100 * time.Millisecond) // backup names carry the second
	}
	copies, _, err := ListOffsite(ctx, offsite)
	if err != nil || len(copies) != 2 || copies[0].Key != *newest.OffsiteKey {
		t.Fatalf("bucket holds %+v (%v), want the newest two", copies, err)
	}
	// Nothing new to copy: another pass leaves the record alone.
	syncOffsite(ctx, cfg)
	if again, _ := Get(ctx, newest.ID); again.OffsiteAt == nil || !again.OffsiteAt.Equal(*newest.OffsiteAt) {
		t.Fatalf("the same backup was copied twice: %+v", again)
	}

	fetched := filepath.Join(root, "fetched.tar.gz.age")
	if _, err := FetchOffsite(ctx, offsite, copies[0].Name(offsite.Prefix), fetched); err != nil {
		t.Fatal(err)
	}
	if _, err := FetchOffsite(ctx, offsite, "../etc/passwd", filepath.Join(root, "x")); err == nil {
		t.Fatal("fetch accepted a name outside the copies")
	}

	target := scratchDatabase(t, ctx)
	useDatabase(t, ctx, target)
	restoredFiles := filepath.Join(root, "restored", "files")
	restoreCfg := Config{Dir: filepath.Join(root, "restore-scratch"), Keep: 5, StorageDir: restoredFiles, DatabaseURL: target}
	plain, err := DecryptArchive(fetched, os.Getenv("SHIORI_TEST_OFFSITE_IDENTITY"), restoreCfg.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(plain)
	if _, err := Restore(ctx, restoreCfg, plain, db.RequiredSchema()); err != nil {
		t.Fatal(err)
	}
	var email string
	if err := db.Pool().QueryRow(ctx, `SELECT email FROM users`).Scan(&email); err != nil || email != "offsite@example.test" {
		t.Fatalf("restored user %q %v", email, err)
	}
	if got, err := os.ReadFile(filepath.Join(restoredFiles, "objects", "assets", "a")); err != nil || string(got) != "offsite image" {
		t.Fatalf("restored file %q %v", got, err)
	}
}

func TestOffsiteFailureIsRecordedAndRetried(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	offsite := testOffsiteBucket(t, ctx)
	dsn := scratchDatabase(t, ctx)
	useDatabase(t, ctx, dsn)
	t.Cleanup(db.Close)
	if err := db.MigrateContext(ctx); err != nil {
		t.Fatal(err)
	}
	broken := *offsite
	broken.SecretAccessKey = "wrong"
	cfg := Config{Dir: t.TempDir(), Keep: 3, DatabaseURL: dsn, Offsite: &broken}
	record, err := RunNow(ctx, cfg, db.RequiredSchema())
	if err != nil || record.Status != "succeeded" {
		t.Fatalf("backup %+v %v", record, err)
	}
	if record.OffsiteStatus == nil || *record.OffsiteStatus != "failed" || record.OffsiteError == "" {
		t.Fatalf("a failed copy was not recorded: %+v", record)
	}
	// Not retried within the hour, even with good settings.
	cfg.Offsite = offsite
	syncOffsite(ctx, cfg)
	if again, _ := Get(ctx, record.ID); *again.OffsiteStatus != "failed" {
		t.Fatalf("retried too soon: %+v", again)
	}
	if _, err := db.Pool().Exec(ctx, `UPDATE shiori_backups SET offsite_attempted_at = offsite_attempted_at - INTERVAL '2 hours'`); err != nil {
		t.Fatal(err)
	}
	syncOffsite(ctx, cfg)
	if again, _ := Get(ctx, record.ID); *again.OffsiteStatus != "uploaded" || again.OffsiteError != "" {
		t.Fatalf("not retried after the hour: %+v", again)
	}
	if !strings.HasPrefix(*record.FileName, "shiori-") {
		t.Fatalf("unexpected backup name %q", *record.FileName)
	}
}
