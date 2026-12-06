package backup

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/xiaotwu/shiori/server/internal/db"
)

// ErrPending means a backup is already queued or running.
var ErrPending = errors.New("a backup is already queued or running")

// Record is one row of backup history.
type Record struct {
	ID          uuid.UUID  `json:"id"`
	Trigger     string     `json:"trigger"`
	Status      string     `json:"status"`
	FileName    *string    `json:"fileName,omitempty"`
	SizeBytes   *int64     `json:"sizeBytes,omitempty"`
	Error       string     `json:"error,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	StartedAt   *time.Time `json:"startedAt,omitempty"`
	FinishedAt  *time.Time `json:"finishedAt,omitempty"`
	RequestedBy *uuid.UUID `json:"requestedBy,omitempty"`
	// Offsite is the encrypted copy in the bucket, when offsite copies are on.
	OffsiteStatus *string    `json:"offsiteStatus,omitempty"` // uploading, uploaded, failed
	OffsiteKey    *string    `json:"offsiteKey,omitempty"`
	OffsiteBytes  *int64     `json:"offsiteBytes,omitempty"`
	OffsiteSHA256 *string    `json:"offsiteSha256,omitempty"`
	OffsiteError  string     `json:"offsiteError,omitempty"`
	OffsiteAt     *time.Time `json:"offsiteAt,omitempty"`
}

const recordColumns = `id, trigger, status, file_name, size_bytes, error, created_at, started_at, finished_at, requested_by,
	offsite_status, offsite_key, offsite_bytes, offsite_sha256, offsite_error, offsite_at`

func scanRecord(row pgx.Row) (Record, error) {
	var r Record
	err := row.Scan(&r.ID, &r.Trigger, &r.Status, &r.FileName, &r.SizeBytes, &r.Error, &r.CreatedAt, &r.StartedAt, &r.FinishedAt, &r.RequestedBy,
		&r.OffsiteStatus, &r.OffsiteKey, &r.OffsiteBytes, &r.OffsiteSHA256, &r.OffsiteError, &r.OffsiteAt)
	return r, err
}

func List(ctx context.Context, limit int) ([]Record, error) {
	rows, err := db.Pool().Query(ctx, `SELECT `+recordColumns+` FROM shiori_backups ORDER BY created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Record, error) { return scanRecord(row) })
}

func Get(ctx context.Context, id uuid.UUID) (Record, error) {
	return scanRecord(db.Pool().QueryRow(ctx, `SELECT `+recordColumns+` FROM shiori_backups WHERE id = $1`, id))
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// Request queues a backup for the worker to take.
func Request(ctx context.Context, actor uuid.UUID) (Record, error) {
	record, err := scanRecord(db.Pool().QueryRow(ctx, `
		INSERT INTO shiori_backups (trigger, requested_by) VALUES ('manual', $1) RETURNING `+recordColumns, actor))
	if isUniqueViolation(err) {
		return Record{}, ErrPending
	}
	return record, err
}

// RunNow takes a backup in this process and records it, for the command line.
func RunNow(ctx context.Context, cfg Config, schemaVersion int) (Record, error) {
	var id uuid.UUID
	err := db.Pool().QueryRow(ctx, `
		INSERT INTO shiori_backups (trigger, status, started_at) VALUES ('manual', 'running', statement_timestamp()) RETURNING id
	`).Scan(&id)
	if isUniqueViolation(err) {
		return Record{}, ErrPending
	}
	if err != nil {
		return Record{}, err
	}
	execute(ctx, cfg, schemaVersion, id)
	prune(ctx, cfg)
	syncOffsite(ctx, cfg)
	return Get(ctx, id)
}

// Run is the worker loop: it schedules backups, takes queued ones and keeps
// the newest cfg.Keep archives. Several workers may run it; the database
// lets only one take each backup.
func Run(ctx context.Context, cfg Config, schemaVersion int) {
	log.Printf("Built-in backups write to %s (every %s, keeping %d)", cfg.Dir, describeInterval(cfg.Interval), cfg.Keep)
	if o := cfg.Offsite; o != nil {
		log.Printf("Offsite copies go to bucket %s/%s on %s (keeping %d, at most %s)", o.Bucket, o.Prefix, o.Endpoint, o.Keep, formatBytes(o.Limit))
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		if err := step(ctx, cfg, schemaVersion); err != nil && ctx.Err() == nil {
			log.Printf("Backup scheduler: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func describeInterval(interval time.Duration) string {
	if interval == 0 {
		return "on request only"
	}
	return interval.String()
}

func step(ctx context.Context, cfg Config, schemaVersion int) error {
	pool := db.Pool()
	// A backup that has run this long belongs to a worker that is gone.
	if _, err := pool.Exec(ctx, `
		UPDATE shiori_backups SET status = 'failed', finished_at = statement_timestamp(),
			error = 'The backup stopped before it finished.'
		WHERE status = 'running' AND started_at < statement_timestamp() - INTERVAL '3 hours'
	`); err != nil {
		return err
	}
	if cfg.Interval > 0 {
		// Wait a full interval after a success, an hour after a failure.
		if _, err := pool.Exec(ctx, `
			INSERT INTO shiori_backups (trigger)
			SELECT 'schedule' WHERE NOT EXISTS (
				SELECT 1 FROM shiori_backups WHERE status IN ('queued', 'running')
					OR (status = 'succeeded' AND created_at > statement_timestamp() - $1::interval)
					OR (status = 'failed' AND created_at > statement_timestamp() - LEAST($1::interval, INTERVAL '1 hour'))
			)
			ON CONFLICT DO NOTHING
		`, cfg.Interval); err != nil {
			return err
		}
	}
	var id uuid.UUID
	err := pool.QueryRow(ctx, `
		UPDATE shiori_backups SET status = 'running', started_at = statement_timestamp()
		WHERE status = 'queued' RETURNING id
	`).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		syncOffsite(ctx, cfg)
		return nil
	}
	if err != nil {
		return err
	}
	execute(ctx, cfg, schemaVersion, id)
	prune(ctx, cfg)
	syncOffsite(ctx, cfg)
	return nil
}

func execute(ctx context.Context, cfg Config, schemaVersion int, id uuid.UUID) {
	name, size, err := Create(ctx, cfg, schemaVersion)
	// Record the outcome even if shutdown cancelled the work.
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err != nil {
		message := err.Error()
		if len(message) > 500 {
			message = message[:500] + "…"
		}
		log.Printf("Backup failed: %s", message)
		_, _ = db.Pool().Exec(recordCtx, `
			UPDATE shiori_backups SET status = 'failed', error = $2, finished_at = statement_timestamp() WHERE id = $1
		`, id, message)
		return
	}
	log.Printf("Backup written: %s (%d bytes)", name, size)
	if _, err := db.Pool().Exec(recordCtx, `
		UPDATE shiori_backups SET status = 'succeeded', file_name = $2, size_bytes = $3, finished_at = statement_timestamp()
		WHERE id = $1
	`, id, name, size); err != nil {
		log.Printf("Backup %s was written but not recorded: %v", name, err)
	}
}

// prune keeps the newest cfg.Keep successful archives and a month of
// failures.
func prune(ctx context.Context, cfg Config) {
	// Never delete the backup just taken, whatever the setting says.
	keep := max(cfg.Keep, 1)
	rows, err := db.Pool().Query(ctx, `
		SELECT id, file_name FROM shiori_backups WHERE status = 'succeeded'
		ORDER BY created_at DESC OFFSET $1
	`, keep)
	if err != nil {
		log.Printf("Backup retention: %v", err)
		return
	}
	type old struct {
		id   uuid.UUID
		name *string
	}
	stale, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (old, error) {
		var o old
		return o, row.Scan(&o.id, &o.name)
	})
	if err != nil {
		log.Printf("Backup retention: %v", err)
		return
	}
	for _, o := range stale {
		if o.name != nil {
			if err := remove(cfg, *o.name); err != nil {
				log.Printf("Backup retention: remove %s: %v", *o.name, err)
				continue
			}
		}
		_, _ = db.Pool().Exec(ctx, `DELETE FROM shiori_backups WHERE id = $1`, o.id)
	}
	_, _ = db.Pool().Exec(ctx, `
		DELETE FROM shiori_backups WHERE status = 'failed' AND created_at < statement_timestamp() - INTERVAL '30 days'
	`)
}
