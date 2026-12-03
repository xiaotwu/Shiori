package storage

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// SignedPathPrefix is where the API serves local objects to holders of a
// signed link. It stands in for an S3 presigned URL.
const SignedPathPrefix = "/api/files/"

const (
	localObjectsDir  = "objects"
	localTempDir     = ".tmp"
	localSigningFile = "signing-key"
)

// ErrInvalidSignature means a signed link is malformed, forged or expired.
var ErrInvalidSignature = errors.New("invalid or expired file link")

// localStore keeps objects as files under one directory. os.Root confines
// every operation to that directory, symlinks included.
type localStore struct {
	root       *os.Root
	signingKey []byte
}

// InitLocal stores objects under dir, creating it on first start. A small
// team needs no object server: dir is usually a Docker volume.
func InitLocal(dir string) error {
	store, err := openLocal(dir, true)
	if err != nil {
		return err
	}
	activeBucket.Store(&Bucket{store: store})
	return nil
}

// OpenExistingLocal checks that dir already holds a readable object store.
func OpenExistingLocal(dir string) (*Bucket, error) {
	store, err := openLocal(dir, false)
	if err != nil {
		return nil, err
	}
	return &Bucket{store: store}, nil
}

func openLocal(dir string, create bool) (*localStore, error) {
	if dir == "" {
		return nil, errors.New("storage directory is empty")
	}
	objects := filepath.Join(dir, localObjectsDir)
	keyPath := filepath.Join(dir, localSigningFile)
	if create {
		if err := os.MkdirAll(filepath.Join(objects, localTempDir), 0o700); err != nil {
			return nil, fmt.Errorf("create storage directory: %w", err)
		}
	}
	root, err := os.OpenRoot(objects)
	if err != nil {
		return nil, fmt.Errorf("open storage directory: %w", err)
	}
	key, err := os.ReadFile(keyPath)
	if errors.Is(err, fs.ErrNotExist) && create {
		key, err = createSigningKey(keyPath)
	}
	if err != nil {
		_ = root.Close()
		return nil, fmt.Errorf("read storage signing key: %w", err)
	}
	if len(key) < 32 {
		_ = root.Close()
		return nil, errors.New("storage signing key is too short")
	}
	return &localStore{root: root, signingKey: key}, nil
}

// createSigningKey writes a random key once. If two processes race, the
// loser reads the winner's key, so both sign links the same way.
func createSigningKey(keyPath string) ([]byte, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(keyPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return os.ReadFile(keyPath)
	}
	if err != nil {
		return nil, err
	}
	if _, err := file.Write(key); err != nil {
		_ = file.Close()
		return nil, err
	}
	return key, file.Close()
}

// objectPath maps an object key to a relative file name. Keys are the
// slash-separated names the server already uses with S3.
func objectPath(key string) (string, error) {
	if !fs.ValidPath(key) || key == "." || strings.Contains(key, `\`) || strings.HasPrefix(key, ".") {
		return "", fmt.Errorf("invalid object key %q", key)
	}
	return filepath.FromSlash(key), nil
}

func (s *localStore) put(_ context.Context, key string, reader io.Reader, size int64, _ string) error {
	name, err := objectPath(key)
	if err != nil {
		return err
	}
	if dir := filepath.Dir(name); dir != "." {
		if err := s.root.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return err
	}
	temp := filepath.Join(localTempDir, hex.EncodeToString(suffix))
	file, err := s.root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	written, err := io.Copy(file, reader)
	if err == nil && size >= 0 && written != size {
		err = fmt.Errorf("wrote %d bytes, expected %d", written, size)
	}
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = s.root.Rename(temp, name)
	}
	if err != nil {
		_ = s.root.Remove(temp)
	}
	return err
}

func (s *localStore) open(_ context.Context, key string) (io.ReadSeekCloser, int64, error) {
	name, err := objectPath(key)
	if err != nil {
		return nil, 0, err
	}
	file, err := s.root.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, ErrObjectNotFound
	}
	if err != nil {
		return nil, 0, fmt.Errorf("open storage object: %w", err)
	}
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = ErrObjectNotFound
	}
	if err != nil {
		_ = file.Close()
		return nil, 0, err
	}
	return file, info.Size(), nil
}

// remove matches S3: deleting a missing object succeeds.
func (s *localStore) remove(_ context.Context, key string) error {
	name, err := objectPath(key)
	if err != nil {
		return err
	}
	if err := s.root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (s *localStore) list(ctx context.Context, prefix string) ([]string, error) {
	// Walk only the directory the prefix lives in; S3 prefixes need not end
	// at a slash, so the last element is matched as a string prefix.
	start := "."
	if dir := path.Dir(prefix); prefix != "" && dir != "." {
		if !fs.ValidPath(dir) {
			return nil, fmt.Errorf("invalid object prefix %q", prefix)
		}
		start = dir
	}
	var files []string
	err := fs.WalkDir(s.root.FS(), start, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && name == start {
				return fs.SkipAll
			}
			return err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if entry.IsDir() {
			if name == localTempDir {
				return fs.SkipDir
			}
			return nil
		}
		if entry.Type().IsRegular() && strings.HasPrefix(name, prefix) {
			files = append(files, name)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

func (s *localStore) presign(_ context.Context, key string, expiry time.Duration) (string, error) {
	if _, err := objectPath(key); err != nil {
		return "", err
	}
	expires := strconv.FormatInt(time.Now().Add(expiry).Unix(), 10)
	segments := strings.Split(key, "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	query := url.Values{"expires": {expires}, "signature": {s.sign(key, expires)}}
	return SignedPathPrefix + strings.Join(segments, "/") + "?" + query.Encode(), nil
}

func (s *localStore) sign(key, expires string) string {
	mac := hmac.New(sha256.New, s.signingKey)
	_, _ = io.WriteString(mac, key+"\n"+expires)
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifySignedLink checks a link made by GetPresignedURL on local storage.
func VerifySignedLink(key, expires, signature string, now time.Time) error {
	bucket := activeBucket.Load()
	if bucket == nil {
		return errNotInitialized
	}
	store, ok := bucket.store.(*localStore)
	if !ok {
		return ErrInvalidSignature
	}
	deadline, err := strconv.ParseInt(expires, 10, 64)
	if err != nil || now.Unix() > deadline {
		return ErrInvalidSignature
	}
	if !hmac.Equal([]byte(signature), []byte(store.sign(key, expires))) {
		return ErrInvalidSignature
	}
	return nil
}
