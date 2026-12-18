-- +goose Up
-- Runs of admin_maintenance: tables and indexes that an instance admin asked to rebuild (internal/maintenance).
-- A run is queued by the tool, taken by a background task and finished with the sizes before and after. At most one run
-- is queued or under way at a time.
CREATE TABLE maintenance_runs (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    started_by   uuid        REFERENCES users(id) ON DELETE SET NULL,
    mode         text        NOT NULL CHECK (mode IN ('reindex', 'rewrite')),
    state        text        NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'running', 'done', 'partly', 'failed')),
    objects      jsonb       NOT NULL,
    bytes_before bigint      NOT NULL DEFAULT 0,
    bytes_after  bigint      NOT NULL DEFAULT 0,
    error        text        NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    started_at   timestamptz,
    finished_at  timestamptz
);
CREATE UNIQUE INDEX maintenance_one_active ON maintenance_runs ((true)) WHERE state IN ('queued', 'running');

-- +goose Down
DROP TABLE IF EXISTS maintenance_runs;
