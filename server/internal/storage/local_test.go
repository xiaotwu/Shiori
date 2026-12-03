package storage

import (
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func useLocal(t *testing.T) string {
	t.Helper()
	previous := activeBucket.Swap(nil)
	t.Cleanup(func() { activeBucket.Store(previous) })
	dir := t.TempDir()
	if err := InitLocal(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLocalStorageRoundTrip(t *testing.T) {
	useLocal(t)
	ctx := context.Background()
	for _, key := range []string{"exports/room-1/board.pdf", "exports/room-2/a b.png", "assets/x"} {
		if _, err := UploadFile(ctx, key, strings.NewReader(key), int64(len(key)), "application/octet-stream"); err != nil {
			t.Fatalf("upload %s: %v", key, err)
		}
	}

	reader, size, err := OpenFile(ctx, "exports/room-2/a b.png")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(reader)
	_ = reader.Close()
	if string(data) != "exports/room-2/a b.png" || size != int64(len(data)) {
		t.Fatalf("read %q (size %d)", data, size)
	}

	for prefix, want := range map[string][]string{
		"":               {"assets/x", "exports/room-1/board.pdf", "exports/room-2/a b.png"},
		"exports/":       {"exports/room-1/board.pdf", "exports/room-2/a b.png"},
		"exports/room-1": {"exports/room-1/board.pdf"},
		"missing/":       nil,
	} {
		got, err := ListFiles(ctx, prefix)
		if err != nil {
			t.Fatalf("list %q: %v", prefix, err)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("list %q = %v, want %v", prefix, got, want)
		}
	}

	if err := DeleteFile(ctx, "assets/x"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteFile(ctx, "assets/x"); err != nil {
		t.Fatalf("deleting a missing object: %v", err)
	}
	if _, _, err := OpenFile(ctx, "assets/x"); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("open deleted object: %v", err)
	}
}

func TestLocalStorageRejectsEscapingKeys(t *testing.T) {
	dir := useLocal(t)
	if err := os.WriteFile(filepath.Join(dir, "outside"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, filepath.Join(dir, localObjectsDir, "link")); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, key := range []string{"../outside", "/etc/passwd", "a//b", `a\..\b`, ".tmp/x", "", "link/outside", "link/signing-key"} {
		if _, _, err := OpenFile(ctx, key); err == nil {
			t.Errorf("opened %q", key)
		}
		if _, err := UploadFile(ctx, key, strings.NewReader("x"), 1, ""); err == nil {
			t.Errorf("wrote %q", key)
		}
	}
}

func TestLocalStorageRejectsShortWrites(t *testing.T) {
	useLocal(t)
	if _, err := UploadFile(context.Background(), "a/b", strings.NewReader("abc"), 5, ""); err == nil {
		t.Fatal("accepted a body shorter than its declared size")
	}
	if _, _, err := OpenFile(context.Background(), "a/b"); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("partial upload is visible: %v", err)
	}
}

func TestLocalSignedLinks(t *testing.T) {
	dir := useLocal(t)
	link, err := GetPresignedURL(context.Background(), "exports/room-1/a b.pdf", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	key := strings.TrimPrefix(parsed.Path, SignedPathPrefix)
	if key != "exports/room-1/a b.pdf" {
		t.Fatalf("link path %q", parsed.Path)
	}
	expires, signature := parsed.Query().Get("expires"), parsed.Query().Get("signature")
	now := time.Now()
	if err := VerifySignedLink(key, expires, signature, now); err != nil {
		t.Fatal(err)
	}
	for name, check := range map[string]func() error{
		"other key": func() error { return VerifySignedLink("exports/room-2/a b.pdf", expires, signature, now) },
		"expired":   func() error { return VerifySignedLink(key, expires, signature, now.Add(2*time.Minute)) },
		"extended":  func() error { return VerifySignedLink(key, expires+"0", signature, now) },
		"forged":    func() error { return VerifySignedLink(key, expires, strings.Repeat("0", 64), now) },
	} {
		if err := check(); !errors.Is(err, ErrInvalidSignature) {
			t.Errorf("%s link: %v", name, err)
		}
	}

	// A restart keeps the signing key, so links stay valid.
	if err := InitLocal(dir); err != nil {
		t.Fatal(err)
	}
	if err := VerifySignedLink(key, expires, signature, now); err != nil {
		t.Fatalf("link broke after restart: %v", err)
	}
}

func TestOpenExistingLocalDoesNotCreate(t *testing.T) {
	if _, err := OpenExistingLocal(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("opened a storage directory that does not exist")
	}
}
