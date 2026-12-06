package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/xiaotwu/shiori/server/internal/db"
)

// syncOffsite copies the newest successful backup to the bucket if it has
// not been copied yet. A failed copy is retried an hour later; a copy that
// has run for three hours belongs to a worker that is gone.
func syncOffsite(ctx context.Context, cfg Config) {
	if cfg.Offsite == nil {
		return
	}
	var (
		id   uuid.UUID
		name string
	)
	err := db.Pool().QueryRow(ctx, `
		UPDATE shiori_backups SET offsite_status = 'uploading', offsite_attempted_at = statement_timestamp(), offsite_error = ''
		WHERE id = (SELECT id FROM shiori_backups WHERE status = 'succeeded' ORDER BY created_at DESC LIMIT 1)
			AND (offsite_status IS NULL
				OR (offsite_status = 'failed' AND offsite_attempted_at < statement_timestamp() - $1::interval)
				OR (offsite_status = 'uploading' AND offsite_attempted_at < statement_timestamp() - INTERVAL '3 hours'))
		RETURNING id, file_name
	`, offsiteRetry).Scan(&id, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return
	}
	if err != nil {
		log.Printf("Offsite copy: %v", err)
		return
	}
	result, err := copyOffsite(ctx, cfg, name)
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if result.Key != "" {
		if err != nil {
			log.Printf("Offsite copy %s: %v", result.Key, err)
		}
		log.Printf("Offsite copy stored: %s (%d bytes)", result.Key, result.Bytes)
		if _, err := db.Pool().Exec(recordCtx, `
			UPDATE shiori_backups SET offsite_status = 'uploaded', offsite_key = $2, offsite_bytes = $3, offsite_sha256 = $4,
				offsite_at = statement_timestamp()
			WHERE id = $1
		`, id, result.Key, result.Bytes, result.SHA256); err != nil {
			log.Printf("Offsite copy %s was stored but not recorded: %v", result.Key, err)
		}
		return
	}
	message := err.Error()
	if len(message) > 500 {
		message = message[:500] + "…"
	}
	log.Printf("Offsite copy failed: %s", message)
	_, _ = db.Pool().Exec(recordCtx, `
		UPDATE shiori_backups SET offsite_status = 'failed', offsite_error = $2 WHERE id = $1
	`, id, message)
}

func copyOffsite(ctx context.Context, cfg Config, name string) (OffsiteResult, error) {
	if !fileNamePattern.MatchString(name) {
		return OffsiteResult{}, fmt.Errorf("unexpected backup name %q", name)
	}
	store, err := openOffsite(cfg.Offsite)
	if err != nil {
		return OffsiteResult{}, err
	}
	// Uploading a few gigabytes over a home connection takes a while, but
	// not forever.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	return uploadOffsite(ctx, cfg.Offsite, store, filepath.Join(cfg.Dir, name))
}

// CheckOffsite writes, reads back and removes a small object, to prove the
// settings and the key's permissions work before the first real copy.
func CheckOffsite(ctx context.Context, cfg *OffsiteConfig) error {
	store, err := openOffsite(cfg)
	if err != nil {
		return err
	}
	key := cfg.Prefix + ".shiori-check"
	if err := store.put(ctx, key, strings.NewReader("Shiori can write here.\n")); err != nil {
		return fmt.Errorf("write a test object (the key needs write access to the bucket): %w", err)
	}
	reader, _, err := store.get(ctx, key)
	if err != nil {
		return fmt.Errorf("read the test object back (the key needs read access): %w", err)
	}
	_, err = io.Copy(io.Discard, reader)
	reader.Close()
	if err != nil {
		return fmt.Errorf("read the test object back: %w", err)
	}
	objects, err := store.list(ctx, key)
	if err != nil {
		return fmt.Errorf("list the bucket (the key needs list access): %w", err)
	}
	for _, object := range objects {
		if object.Key != key {
			continue
		}
		if err := store.remove(ctx, object); err != nil {
			return fmt.Errorf("remove the test object (the key needs delete access, so old copies can be removed): %w", err)
		}
	}
	return nil
}

// ListOffsite returns the copies in the bucket, newest first, and the bytes
// the prefix holds with all versions counted.
func ListOffsite(ctx context.Context, cfg *OffsiteConfig) ([]OffsiteObject, int64, error) {
	store, err := openOffsite(cfg)
	if err != nil {
		return nil, 0, err
	}
	objects, err := store.list(ctx, cfg.Prefix)
	if err != nil {
		return nil, 0, err
	}
	keys, versions, total := copies(objects, cfg.Prefix)
	out := make([]OffsiteObject, 0, len(keys))
	for i := len(keys) - 1; i >= 0; i-- {
		for _, version := range versions[keys[i]] {
			if version.Latest && !version.Marker {
				out = append(out, version)
			}
		}
	}
	return out, total, nil
}

// FetchOffsite downloads one copy, still encrypted, to a new file.
func FetchOffsite(ctx context.Context, cfg *OffsiteConfig, name, destination string) (int64, error) {
	name = strings.TrimPrefix(name, cfg.Prefix)
	if !offsiteNamePattern.MatchString(name) {
		return 0, errors.New("name a copy as shiori offsite list shows it, such as shiori-20261206T010000Z-1a2b3c4d.tar.gz.age")
	}
	store, err := openOffsite(cfg)
	if err != nil {
		return 0, err
	}
	reader, size, err := store.get(ctx, cfg.Prefix+name)
	if err != nil {
		return 0, err
	}
	defer reader.Close()
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	written, err := io.Copy(out, reader)
	if err == nil && written != size {
		err = fmt.Errorf("downloaded %d of %d bytes", written, size)
	}
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(destination)
		return 0, err
	}
	return written, nil
}

// DecryptArchive decrypts an offsite copy into a new private file in dir
// and returns its path. The caller removes it. An identityFile of "-"
// reads the private key from standard input, so it never has to be copied
// into a container.
func DecryptArchive(source, identityFile, dir string) (string, error) {
	keys := os.Stdin
	if identityFile != "-" {
		file, err := os.Open(identityFile)
		if err != nil {
			return "", err
		}
		defer file.Close()
		keys = file
	}
	identities, err := age.ParseIdentities(io.LimitReader(keys, 64<<10))
	if err != nil {
		return "", fmt.Errorf("read the age private key: %w", err)
	}
	in, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer in.Close()
	plain, err := age.Decrypt(in, identities...)
	if err != nil {
		return "", fmt.Errorf("decrypt %s (is this the private key the copy was encrypted to?): %w", filepath.Base(source), err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	out, err := os.CreateTemp(dir, ".decrypted-*.tar.gz")
	if err != nil {
		return "", err
	}
	_, err = io.Copy(out, plain)
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(out.Name())
		return "", err
	}
	return out.Name(), nil
}
