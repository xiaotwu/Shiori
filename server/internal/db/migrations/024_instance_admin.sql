-- One row of instance-wide settings that administrators change in the app.
CREATE TABLE shiori_instance (
    singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    registration TEXT NOT NULL DEFAULT 'open' CHECK (registration IN ('open', 'invite')),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp()
);
INSERT INTO shiori_instance (singleton) VALUES (TRUE);

-- Instance administrators manage registration, backups and other admins.
-- The first account on an empty instance becomes one; existing instances
-- grant the role with `shiori admin grant <email>`.
ALTER TABLE users ADD COLUMN instance_admin BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE shiori_backups (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    trigger TEXT NOT NULL CHECK (trigger IN ('schedule', 'manual')),
    requested_by UUID REFERENCES users(id) ON DELETE SET NULL,
    status TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'succeeded', 'failed')),
    file_name TEXT CHECK (file_name IS NULL OR file_name ~ '^shiori-[0-9A-Za-z-]+\.tar\.gz$'),
    size_bytes BIGINT CHECK (size_bytes IS NULL OR size_bytes >= 0),
    error TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ
);
-- At most one backup waits or runs at a time, across all workers.
CREATE UNIQUE INDEX shiori_backups_one_pending ON shiori_backups ((TRUE)) WHERE status IN ('queued', 'running');
CREATE INDEX shiori_backups_recent ON shiori_backups (created_at DESC);
