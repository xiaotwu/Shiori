// Package backup writes and restores whole-instance backups: one .tar.gz with
// a PostgreSQL dump and, for local file storage, the stored files.
package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/xiaotwu/shiori/server/internal/config"
)

const (
	manifestName = "manifest.json"
	dumpName     = "database.dump"
	filesPrefix  = "files/"
	formatV1     = 1
)

// fileNamePattern matches the names Create writes, and nothing a caller
// could use to reach outside the backup directory.
var fileNamePattern = regexp.MustCompile(`^shiori-[0-9A-Za-z-]+\.tar\.gz$`)

// Config says where backups go and how often the worker takes them.
type Config struct {
	Dir         string
	Interval    time.Duration // zero: only on request
	Keep        int
	StorageDir  string // local file storage to include; empty for S3
	DatabaseURL string
	Offsite     *OffsiteConfig // encrypted copies in a bucket; nil when off
}

func (c Config) Enabled() bool { return c.Dir != "" }

// LoadConfig reads SHIORI_BACKUP_DIR, SHIORI_BACKUP_INTERVAL and
// SHIORI_BACKUP_KEEP. Without a directory, built-in backups are off.
func LoadConfig(cfg *config.Config) (Config, error) {
	out := Config{
		Dir: config.Env("SHIORI_BACKUP_DIR"), Interval: 24 * time.Hour, Keep: 7,
		StorageDir: cfg.StorageDir, DatabaseURL: cfg.DatabaseURL,
	}
	if raw := strings.TrimSpace(config.Env("SHIORI_BACKUP_INTERVAL")); raw != "" {
		interval, err := time.ParseDuration(raw)
		if raw == "0" {
			interval, err = 0, nil
		}
		if err != nil || (interval != 0 && interval < time.Hour) {
			return Config{}, errors.New("SHIORI_BACKUP_INTERVAL must be 0 or a duration of at least 1h, such as 24h")
		}
		out.Interval = interval
	}
	if raw := strings.TrimSpace(config.Env("SHIORI_BACKUP_KEEP")); raw != "" {
		keep, err := strconv.Atoi(raw)
		if err != nil || keep < 1 || keep > 365 {
			return Config{}, errors.New("SHIORI_BACKUP_KEEP must be between 1 and 365")
		}
		out.Keep = keep
	}
	offsite, err := LoadOffsite()
	if err != nil {
		return Config{}, err
	}
	if offsite != nil && out.Dir == "" {
		return Config{}, errors.New("offsite copies need built-in backups: set SHIORI_BACKUP_DIR too")
	}
	out.Offsite = offsite
	return out, nil
}

// Manifest describes one archive.
type Manifest struct {
	Format        int       `json:"format"`
	CreatedAt     time.Time `json:"createdAt"`
	SchemaVersion int       `json:"schemaVersion"`
	IncludesFiles bool      `json:"includesFiles"`
}

// postgresCommand runs a PostgreSQL client with the password in the
// environment, not on the command line where other processes can read it.
func postgresCommand(ctx context.Context, databaseURL, name string, args ...string) (*exec.Cmd, error) {
	parsed, err := url.Parse(databaseURL)
	if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") {
		return nil, errors.New("backups need a postgres:// DATABASE_URL")
	}
	env := os.Environ()
	if parsed.User != nil {
		if password, ok := parsed.User.Password(); ok {
			env = append(env, "PGPASSWORD="+password)
		}
		parsed.User = url.User(parsed.User.Username())
	}
	cmd := exec.CommandContext(ctx, name, append(args, "--dbname="+parsed.String())...)
	cmd.Env = env
	return cmd, nil
}

func runPostgres(ctx context.Context, databaseURL, name string, args ...string) error {
	cmd, err := postgresCommand(ctx, databaseURL, name, args...)
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if len(detail) > 400 {
			detail = detail[:400] + "…"
		}
		return fmt.Errorf("%s failed: %w: %s", name, err, detail)
	}
	return nil
}

func randomSuffix() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Create writes a new archive into cfg.Dir and returns its file name and
// size. The archive appears only once it is complete.
func Create(ctx context.Context, cfg Config, schemaVersion int) (string, int64, error) {
	if !cfg.Enabled() {
		return "", 0, errors.New("SHIORI_BACKUP_DIR is not set")
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return "", 0, err
	}
	work, err := os.MkdirTemp(cfg.Dir, ".partial-")
	if err != nil {
		return "", 0, err
	}
	defer os.RemoveAll(work)

	dump := filepath.Join(work, dumpName)
	if err := runPostgres(ctx, cfg.DatabaseURL, "pg_dump", "--format=custom", "--no-owner", "--no-privileges", "--file="+dump); err != nil {
		return "", 0, err
	}

	name := "shiori-" + time.Now().UTC().Format("20060102T150405Z") + "-" + randomSuffix() + ".tar.gz"
	partial := filepath.Join(work, name)
	file, err := os.OpenFile(partial, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", 0, err
	}
	err = writeArchive(ctx, file, cfg, dump, Manifest{
		Format: formatV1, CreatedAt: time.Now().UTC(), SchemaVersion: schemaVersion, IncludesFiles: cfg.StorageDir != "",
	})
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", 0, err
	}
	info, err := os.Stat(partial)
	if err != nil {
		return "", 0, err
	}
	if err := os.Rename(partial, filepath.Join(cfg.Dir, name)); err != nil {
		return "", 0, err
	}
	return name, info.Size(), nil
}

func writeArchive(ctx context.Context, out io.Writer, cfg Config, dump string, manifest Manifest) error {
	compressed := gzip.NewWriter(out)
	archive := tar.NewWriter(compressed)
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := addBytes(archive, manifestName, manifestJSON); err != nil {
		return err
	}
	if err := addFile(archive, dumpName, dump); err != nil {
		return err
	}
	if cfg.StorageDir != "" {
		root := os.DirFS(cfg.StorageDir)
		err := fs.WalkDir(root, ".", func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			// Temporary uploads are never part of a consistent copy.
			if entry.IsDir() && path.Base(name) == ".tmp" {
				return fs.SkipDir
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			return addFile(archive, filesPrefix+name, filepath.Join(cfg.StorageDir, filepath.FromSlash(name)))
		})
		if err != nil {
			return fmt.Errorf("copy stored files: %w", err)
		}
	}
	if err := archive.Close(); err != nil {
		return err
	}
	return compressed.Close()
}

func addBytes(archive *tar.Writer, name string, data []byte) error {
	if err := archive.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(data)), ModTime: time.Now()}); err != nil {
		return err
	}
	_, err := archive.Write(data)
	return err
}

func addFile(archive *tar.Writer, name, source string) error {
	file, err := os.Open(source)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if err := archive.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: info.Size(), ModTime: info.ModTime()}); err != nil {
		return err
	}
	// A file that grows while it is copied is cut at its size when listed,
	// so the header stays truthful.
	_, err = io.CopyN(archive, file, info.Size())
	return err
}

// Open returns a finished archive from the backup directory for download.
func Open(cfg Config, name string) (*os.File, error) {
	if !fileNamePattern.MatchString(name) {
		return nil, fs.ErrNotExist
	}
	root, err := os.OpenRoot(cfg.Dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.Open(name)
}

func remove(cfg Config, name string) error {
	if !fileNamePattern.MatchString(name) {
		return fs.ErrNotExist
	}
	err := os.Remove(filepath.Join(cfg.Dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
