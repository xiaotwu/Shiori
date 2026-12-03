package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/xiaotwu/shiori/server/internal/db"
)

// RestoreResult says what Restore replaced.
type RestoreResult struct {
	Manifest Manifest
	// PreviousFiles is where the files that were in place before the restore
	// were moved. Delete it once the restored instance looks right.
	PreviousFiles string
}

// Restore replaces the database and, when the archive has them, the stored
// files with the contents of an archive. Run it while Shiori is stopped.
// The database is restored in one transaction; the old files are moved
// aside, not deleted.
func Restore(ctx context.Context, cfg Config, archivePath string, binarySchema int) (RestoreResult, error) {
	file, err := os.Open(archivePath)
	if err != nil {
		return RestoreResult{}, err
	}
	defer file.Close()

	scratchParent := cfg.Dir
	if scratchParent == "" {
		scratchParent = os.TempDir()
	}
	if err := os.MkdirAll(scratchParent, 0o700); err != nil {
		return RestoreResult{}, err
	}
	work, err := os.MkdirTemp(scratchParent, ".restore-")
	if err != nil {
		return RestoreResult{}, err
	}
	defer os.RemoveAll(work)

	// Stage the files next to the live directory so the final swap is a rename.
	var staged string
	if cfg.StorageDir != "" {
		if err := os.MkdirAll(filepath.Dir(cfg.StorageDir), 0o700); err != nil {
			return RestoreResult{}, err
		}
		if staged, err = os.MkdirTemp(filepath.Dir(cfg.StorageDir), ".restore-files-"); err != nil {
			return RestoreResult{}, err
		}
		defer os.RemoveAll(staged)
	}

	manifest, hasFiles, err := extract(file, work, staged)
	if err != nil {
		return RestoreResult{}, err
	}
	if manifest.Format != formatV1 {
		return RestoreResult{}, fmt.Errorf("unsupported backup format %d", manifest.Format)
	}
	if manifest.SchemaVersion > binarySchema {
		return RestoreResult{}, fmt.Errorf("the backup has database schema %d; this Shiori supports up to %d. Restore it with a newer Shiori", manifest.SchemaVersion, binarySchema)
	}
	if manifest.IncludesFiles && cfg.StorageDir == "" {
		return RestoreResult{}, errors.New("the backup holds stored files but SHIORI_STORAGE_DIR is not set")
	}

	if err := runPostgres(ctx, cfg.DatabaseURL, "pg_restore", "--clean", "--if-exists", "--no-owner", "--no-privileges",
		"--single-transaction", "--exit-on-error", filepath.Join(work, dumpName)); err != nil {
		return RestoreResult{}, err
	}

	if err := settleRestoredHistory(ctx); err != nil {
		return RestoreResult{}, fmt.Errorf("the database was restored, but its backup history could not be updated: %w", err)
	}

	result := RestoreResult{Manifest: manifest}
	if hasFiles || manifest.IncludesFiles {
		previous := cfg.StorageDir + ".before-restore-" + time.Now().UTC().Format("20060102T150405Z")
		if err := os.Rename(cfg.StorageDir, previous); err == nil {
			result.PreviousFiles = previous
		} else if !errors.Is(err, fs.ErrNotExist) {
			return result, fmt.Errorf("the database was restored, but the current files could not be moved aside: %w", err)
		}
		if err := os.Rename(staged, cfg.StorageDir); err != nil {
			return result, fmt.Errorf("the database was restored, but the files could not be put in place: %w", err)
		}
	}
	return result, nil
}

// settleRestoredHistory closes the history row of the backup that was being
// written when the dump was taken. Left "running", it would block new
// backups until the stale-run timeout.
func settleRestoredHistory(ctx context.Context) error {
	var present bool
	if err := db.Pool().QueryRow(ctx, `SELECT to_regclass('shiori_backups') IS NOT NULL`).Scan(&present); err != nil || !present {
		return err
	}
	_, err := db.Pool().Exec(ctx, `
		UPDATE shiori_backups SET status = 'failed', finished_at = statement_timestamp(),
			error = 'Interrupted: this instance was restored from a backup.'
		WHERE status IN ('queued', 'running')
	`)
	return err
}

// extract unpacks the manifest and dump into work and stored files into
// staged. It accepts regular files with clean relative names only.
func extract(source io.Reader, work, staged string) (Manifest, bool, error) {
	compressed, err := gzip.NewReader(source)
	if err != nil {
		return Manifest{}, false, fmt.Errorf("not a Shiori backup: %w", err)
	}
	archive := tar.NewReader(compressed)
	var manifest Manifest
	var sawManifest, sawDump, hasFiles bool
	var filesRoot *os.Root
	if staged != "" {
		if filesRoot, err = os.OpenRoot(staged); err != nil {
			return Manifest{}, false, err
		}
		defer filesRoot.Close()
	}
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Manifest{}, false, fmt.Errorf("read backup: %w", err)
		}
		if header.Typeflag != tar.TypeReg || !fs.ValidPath(header.Name) || strings.Contains(header.Name, `\`) {
			return Manifest{}, false, fmt.Errorf("backup has an unexpected entry %q", header.Name)
		}
		switch {
		case header.Name == manifestName:
			if err := json.NewDecoder(io.LimitReader(archive, 1<<16)).Decode(&manifest); err != nil {
				return Manifest{}, false, fmt.Errorf("read backup manifest: %w", err)
			}
			sawManifest = true
		case header.Name == dumpName:
			if err := writeFile(nil, filepath.Join(work, dumpName), archive); err != nil {
				return Manifest{}, false, err
			}
			sawDump = true
		case strings.HasPrefix(header.Name, filesPrefix):
			if filesRoot == nil {
				return Manifest{}, false, errors.New("the backup holds stored files but SHIORI_STORAGE_DIR is not set")
			}
			name := filepath.FromSlash(strings.TrimPrefix(header.Name, filesPrefix))
			if dir := filepath.Dir(name); dir != "." {
				if err := filesRoot.MkdirAll(dir, 0o700); err != nil {
					return Manifest{}, false, err
				}
			}
			if err := writeFile(filesRoot, name, archive); err != nil {
				return Manifest{}, false, err
			}
			hasFiles = true
		default:
			return Manifest{}, false, fmt.Errorf("backup has an unexpected entry %q", header.Name)
		}
	}
	if !sawManifest || !sawDump {
		return Manifest{}, false, errors.New("not a Shiori backup: the manifest or database dump is missing")
	}
	return manifest, hasFiles, nil
}

func writeFile(root *os.Root, name string, data io.Reader) error {
	var file *os.File
	var err error
	if root != nil {
		file, err = root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	} else {
		file, err = os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	}
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, data); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}
