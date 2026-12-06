package backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
)

// memoryStore is a versioned bucket: every put adds a version, as Backblaze
// B2 does.
type memoryStore struct {
	objects []OffsiteObject
	data    map[string][]byte
	next    int
	failPut error
}

func newMemoryStore() *memoryStore { return &memoryStore{data: map[string][]byte{}} }

func (m *memoryStore) list(_ context.Context, prefix string) ([]OffsiteObject, error) {
	var out []OffsiteObject
	for _, object := range m.objects {
		if strings.HasPrefix(object.Key, prefix) {
			out = append(out, object)
		}
	}
	return out, nil
}

func (m *memoryStore) put(_ context.Context, key string, body io.Reader) error {
	data, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	if m.failPut != nil {
		return m.failPut
	}
	for i := range m.objects {
		if m.objects[i].Key == key {
			m.objects[i].Latest = false
		}
	}
	m.next++
	version := fmt.Sprintf("v%d", m.next)
	m.objects = append(m.objects, OffsiteObject{Key: key, VersionID: version, Size: int64(len(data)), Latest: true, Modified: time.Now()})
	m.data[key+"@"+version] = data
	return nil
}

func (m *memoryStore) latest(key string) *OffsiteObject {
	for i := range m.objects {
		if m.objects[i].Key == key && m.objects[i].Latest {
			return &m.objects[i]
		}
	}
	return nil
}

func (m *memoryStore) size(_ context.Context, key string) (int64, error) {
	if object := m.latest(key); object != nil {
		return object.Size, nil
	}
	return 0, errors.New("not found")
}

func (m *memoryStore) remove(_ context.Context, target OffsiteObject) error {
	for i, object := range m.objects {
		if object.Key == target.Key && object.VersionID == target.VersionID {
			m.objects = append(m.objects[:i], m.objects[i+1:]...)
			delete(m.data, object.Key+"@"+object.VersionID)
			return nil
		}
	}
	return errors.New("no such version")
}

func (m *memoryStore) get(_ context.Context, key string) (io.ReadCloser, int64, error) {
	object := m.latest(key)
	if object == nil {
		return nil, 0, errors.New("not found")
	}
	data := m.data[key+"@"+object.VersionID]
	return io.NopCloser(bytes.NewReader(data)), int64(len(data)), nil
}

func (m *memoryStore) keys() []string {
	var out []string
	for _, object := range m.objects {
		out = append(out, object.Key+"@"+object.VersionID)
	}
	sort.Strings(out)
	return out
}

func testOffsite(t *testing.T) (*OffsiteConfig, *age.HybridIdentity) {
	t.Helper()
	identity, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return &OffsiteConfig{Bucket: "b", Prefix: "shiori/", Recipients: []age.Recipient{identity.Recipient()}, Keep: 2, Limit: 1 << 30}, identity
}

func writeBackup(t *testing.T, dir, name string, size int) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, bytes.Repeat([]byte{byte(len(name))}, size), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUploadOffsiteEncryptsAndKeepsNewest(t *testing.T) {
	cfg, identity := testOffsite(t)
	store := newMemoryStore()
	dir := t.TempDir()
	names := []string{"shiori-20261201T010000Z-aaaa.tar.gz", "shiori-20261202T010000Z-bbbb.tar.gz", "shiori-20261203T010000Z-cccc.tar.gz"}
	var last OffsiteResult
	for _, name := range names {
		var err error
		if last, err = uploadOffsite(context.Background(), cfg, store, writeBackup(t, dir, name, 200_000)); err != nil {
			t.Fatal(err)
		}
	}
	// An unrelated object under the prefix is never touched.
	if err := store.put(context.Background(), "shiori/notes.txt", strings.NewReader("keep me")); err != nil {
		t.Fatal(err)
	}
	if _, err := uploadOffsite(context.Background(), cfg, store, filepath.Join(dir, names[2])); err != nil {
		t.Fatal(err) // a retry of the same backup replaces its own copy
	}
	got := store.keys()
	want := []string{"shiori/notes.txt@v4", "shiori/shiori-20261202T010000Z-bbbb.tar.gz.age@v2", "shiori/shiori-20261203T010000Z-cccc.tar.gz.age@v5"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("bucket holds %v, want %v", got, want)
	}

	if last.Key != "shiori/"+names[2]+".age" || len(last.SHA256) != 64 || last.Bytes <= 200_000 {
		t.Fatalf("unexpected result %+v", last)
	}
	reader, _, _ := store.get(context.Background(), last.Key)
	plain, err := age.Decrypt(reader, identity)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(plain)
	if !bytes.Equal(data, bytes.Repeat([]byte{byte(len(names[2]))}, 200_000)) {
		t.Fatal("decrypted copy differs from the backup")
	}
}

func TestUploadOffsiteStaysUnderLimit(t *testing.T) {
	cfg, _ := testOffsite(t)
	cfg.Keep = 10
	store := newMemoryStore()
	dir := t.TempDir()
	size := 100_000
	cfg.Limit = 3*encryptedSize(int64(size), 1) + 10
	for day := 1; day <= 5; day++ {
		name := fmt.Sprintf("shiori-202612%02dT010000Z-abcd.tar.gz", day)
		if _, err := uploadOffsite(context.Background(), cfg, store, writeBackup(t, dir, name, size)); err != nil {
			t.Fatal(err)
		}
		_, _, total := copies(store.objects, cfg.Prefix)
		if total > cfg.Limit {
			t.Fatalf("day %d: bucket holds %d bytes, limit %d", day, total, cfg.Limit)
		}
	}
	keys, _, _ := copies(store.objects, cfg.Prefix)
	if len(keys) != 3 || !strings.Contains(keys[0], "20261203") {
		t.Fatalf("kept %v, want the newest three", keys)
	}

	// A copy that cannot fit beside one older copy fails and removes nothing.
	cfg.Limit = encryptedSize(int64(size), 1) + 10
	before := store.keys()
	_, err := uploadOffsite(context.Background(), cfg, store, writeBackup(t, dir, "shiori-20261206T010000Z-abcd.tar.gz", size))
	if err == nil || !strings.Contains(err.Error(), "SHIORI_OFFSITE_LIMIT") {
		t.Fatalf("expected a limit error, got %v", err)
	}
	if strings.Join(store.keys(), ",") == strings.Join(before, ",") {
		t.Fatal("expected the oldest copies beyond one to be removed to make room")
	}
	if keys, _, _ := copies(store.objects, cfg.Prefix); len(keys) != 1 {
		t.Fatalf("expected one older copy to survive, got %v", keys)
	}
}

func TestUploadOffsiteFailureKeepsOldCopies(t *testing.T) {
	cfg, _ := testOffsite(t)
	store := newMemoryStore()
	dir := t.TempDir()
	if _, err := uploadOffsite(context.Background(), cfg, store, writeBackup(t, dir, "shiori-20261201T010000Z-aaaa.tar.gz", 1000)); err != nil {
		t.Fatal(err)
	}
	store.failPut = errors.New("network down")
	if _, err := uploadOffsite(context.Background(), cfg, store, writeBackup(t, dir, "shiori-20261202T010000Z-bbbb.tar.gz", 1000)); err == nil {
		t.Fatal("expected the upload to fail")
	}
	if got := store.keys(); len(got) != 1 {
		t.Fatalf("a failed upload changed the bucket: %v", got)
	}
}

func TestParseBytes(t *testing.T) {
	for raw, want := range map[string]int64{"9GB": 9e9, "500 MB": 5e8, "2GiB": 2 << 30, "1048576": 1 << 20, "1.5GB": 15e8} {
		if got, err := ParseBytes(raw); err != nil || got != want {
			t.Errorf("ParseBytes(%q) = %d, %v; want %d", raw, got, err, want)
		}
	}
	for _, raw := range []string{"", "GB", "-1GB", "nine"} {
		if _, err := ParseBytes(raw); err == nil {
			t.Errorf("ParseBytes(%q) should fail", raw)
		}
	}
}

func TestLoadOffsite(t *testing.T) {
	identity, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	// A classic X25519 key (the example from the age README) is not accepted.
	const classic = "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p"
	set := func(env map[string]string) {
		for _, key := range []string{"ENDPOINT", "BUCKET", "REGION", "PREFIX", "ACCESS_KEY_ID", "SECRET_ACCESS_KEY", "SECRET_ACCESS_KEY_FILE", "RECIPIENTS", "KEEP", "LIMIT"} {
			t.Setenv("SHIORI_OFFSITE_"+key, env[key])
		}
	}
	valid := map[string]string{
		"ENDPOINT": "s3.us-east-005.backblazeb2.com", "BUCKET": "shiori-offsite", "ACCESS_KEY_ID": "id",
		"SECRET_ACCESS_KEY": "secret", "RECIPIENTS": identity.Recipient().String(),
	}
	set(nil)
	if cfg, err := LoadOffsite(); cfg != nil || err != nil {
		t.Fatalf("offsite should be off without an endpoint: %v %v", cfg, err)
	}
	set(valid)
	cfg, err := LoadOffsite()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Endpoint != "s3.us-east-005.backblazeb2.com" || !cfg.Secure || cfg.Region != "us-east-005" || cfg.Prefix != "shiori/" ||
		cfg.Keep != defaultOffsiteKeep || cfg.Limit != defaultOffsiteLimit {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	withFile := map[string]string{"ENDPOINT": "http://127.0.0.1:58333", "SECRET_ACCESS_KEY": "", "SECRET_ACCESS_KEY_FILE": secret, "KEEP": "3", "LIMIT": "2GB"}
	for key, value := range valid {
		if _, ok := withFile[key]; !ok {
			withFile[key] = value
		}
	}
	set(withFile)
	if cfg, err = LoadOffsite(); err != nil || cfg.Secure || cfg.SecretAccessKey != "from-file" || cfg.Keep != 3 || cfg.Limit != 2e9 {
		t.Fatalf("unexpected config %+v, %v", cfg, err)
	}

	for field, value := range map[string]string{
		"BUCKET": "", "ACCESS_KEY_ID": "", "RECIPIENTS": classic, "KEEP": "0", "LIMIT": "10KB",
		"PREFIX": "/abs/", "ENDPOINT": "ftp://example.com",
	} {
		broken := map[string]string{}
		for key, v := range valid {
			broken[key] = v
		}
		broken[field] = value
		set(broken)
		if _, err := LoadOffsite(); err == nil {
			t.Errorf("%s=%q should be rejected", field, value)
		}
	}
}

func TestDecryptArchive(t *testing.T) {
	cfg, identity := testOffsite(t)
	dir := t.TempDir()
	var sealed bytes.Buffer
	writer, err := age.Encrypt(&sealed, cfg.Recipients...)
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(writer, "archive bytes")
	writer.Close()
	source := filepath.Join(dir, "copy.tar.gz.age")
	key := filepath.Join(dir, "key.txt")
	os.WriteFile(source, sealed.Bytes(), 0o600)
	os.WriteFile(key, []byte(identity.String()+"\n"), 0o600)
	plain, err := DecryptArchive(source, key, filepath.Join(dir, "scratch"))
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(plain); string(data) != "archive bytes" {
		t.Fatalf("decrypted %q", data)
	}

	other, _ := age.GenerateHybridIdentity()
	os.WriteFile(key, []byte(other.String()+"\n"), 0o600)
	if _, err := DecryptArchive(source, key, filepath.Join(dir, "scratch")); err == nil {
		t.Fatal("a different key must not decrypt the copy")
	}
}
