package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xiaotwu/shiori/server/internal/config"
)

func TestLoadConfig(t *testing.T) {
	t.Setenv("SHIORI_BACKUP_DIR", "")
	t.Setenv("SHIORI_BACKUP_INTERVAL", "")
	t.Setenv("SHIORI_BACKUP_KEEP", "")
	cfg, err := LoadConfig(&config.Config{StorageDir: "/data/files"})
	if err != nil || cfg.Enabled() || cfg.Interval != 24*time.Hour || cfg.Keep != 7 || cfg.StorageDir != "/data/files" {
		t.Fatalf("defaults %+v %v", cfg, err)
	}
	t.Setenv("SHIORI_BACKUP_DIR", "/data/backups")
	t.Setenv("SHIORI_BACKUP_INTERVAL", "0")
	t.Setenv("SHIORI_BACKUP_KEEP", "3")
	if cfg, err = LoadConfig(&config.Config{}); err != nil || !cfg.Enabled() || cfg.Interval != 0 || cfg.Keep != 3 {
		t.Fatalf("on-request config %+v %v", cfg, err)
	}
	for key, bad := range map[string]string{"SHIORI_BACKUP_INTERVAL": "10m", "SHIORI_BACKUP_KEEP": "0"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, bad)
			if _, err := LoadConfig(&config.Config{}); err == nil {
				t.Fatalf("accepted %s=%s", key, bad)
			}
		})
	}
}

type entry struct {
	name     string
	typeflag byte
	body     string
}

func archiveOf(t *testing.T, entries ...entry) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	compressed := gzip.NewWriter(&out)
	archive := tar.NewWriter(compressed)
	for _, e := range entries {
		header := &tar.Header{Name: e.name, Typeflag: e.typeflag, Mode: 0o600, Size: int64(len(e.body))}
		if e.typeflag == tar.TypeSymlink {
			header.Linkname, header.Size = "/etc/passwd", 0
		}
		if err := archive.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if header.Size > 0 {
			if _, err := archive.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	return &out
}

var (
	goodManifest = entry{manifestName, tar.TypeReg, `{"format":1,"schemaVersion":24,"includesFiles":true}`}
	goodDump     = entry{dumpName, tar.TypeReg, "PGDMP"}
)

func TestExtractAcceptsABackup(t *testing.T) {
	work, staged := t.TempDir(), t.TempDir()
	manifest, hasFiles, err := extract(archiveOf(t, goodManifest, goodDump,
		entry{"files/objects/assets/v1/abc", tar.TypeReg, "image"},
		entry{"files/signing-key", tar.TypeReg, strings.Repeat("k", 32)},
	), work, staged)
	if err != nil || manifest.SchemaVersion != 24 || !hasFiles {
		t.Fatalf("manifest %+v files=%v err=%v", manifest, hasFiles, err)
	}
	if got, err := os.ReadFile(filepath.Join(staged, "objects", "assets", "v1", "abc")); err != nil || string(got) != "image" {
		t.Fatalf("staged file %q %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(work, dumpName)); err != nil || string(got) != "PGDMP" {
		t.Fatalf("dump %q %v", got, err)
	}
}

func TestExtractRejectsUnsafeEntries(t *testing.T) {
	for name, bad := range map[string]entry{
		"parent path":   {"files/../../escape", tar.TypeReg, "x"},
		"absolute path": {"/etc/cron.d/x", tar.TypeReg, "x"},
		"symlink":       {"files/link", tar.TypeSymlink, ""},
		"unknown":       {"notes.txt", tar.TypeReg, "x"},
		"duplicate":     {"files/a", tar.TypeReg, "x"},
	} {
		t.Run(name, func(t *testing.T) {
			entries := []entry{goodManifest, goodDump, bad}
			if name == "duplicate" {
				entries = append(entries, bad)
			}
			if _, _, err := extract(archiveOf(t, entries...), t.TempDir(), t.TempDir()); err == nil {
				t.Fatal("extracted an unsafe archive")
			}
		})
	}
	if _, _, err := extract(archiveOf(t, goodManifest), t.TempDir(), t.TempDir()); err == nil {
		t.Fatal("accepted an archive without a database dump")
	}
	if _, _, err := extract(strings.NewReader("not gzip"), t.TempDir(), t.TempDir()); err == nil {
		t.Fatal("accepted a file that is not a backup")
	}
}

func TestOpenOnlyServesBackupNames(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{Dir: dir}
	name := "shiori-20261203T000000Z-0a1b2c3d.tar.gz"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := Open(cfg, name)
	if err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
	for _, bad := range []string{"../shiori-x.tar.gz", "signing-key", "shiori-x.tar.gz/../../etc"} {
		if _, err := Open(cfg, bad); err == nil {
			t.Errorf("opened %q", bad)
		}
	}
}
