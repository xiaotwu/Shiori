-- Encrypted copies of built-in backups in S3-compatible storage. Only the
-- newest backup is copied; the bucket keeps its own retention.
ALTER TABLE shiori_backups
    ADD COLUMN offsite_status TEXT CHECK (offsite_status IS NULL OR offsite_status IN ('uploading', 'uploaded', 'failed')),
    ADD COLUMN offsite_key TEXT,
    ADD COLUMN offsite_bytes BIGINT CHECK (offsite_bytes IS NULL OR offsite_bytes >= 0),
    ADD COLUMN offsite_sha256 TEXT CHECK (offsite_sha256 IS NULL OR offsite_sha256 ~ '^[0-9a-f]{64}$'),
    ADD COLUMN offsite_error TEXT NOT NULL DEFAULT '',
    ADD COLUMN offsite_attempted_at TIMESTAMPTZ,
    ADD COLUMN offsite_at TIMESTAMPTZ;
