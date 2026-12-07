-- +goose Up
-- Indexes on single fields of a collection (docs/collections.md, "Indexes"). An admin of a collection
-- asks for one; the server builds it in the background and removes it again. The index itself is a
-- partial index on collection_objects named collection_field_<id>, built from a fixed template
-- (internal/collections/indexes.go) by the account that owns the schema (database.migration_url),
-- because the server's own account may not change the schema.
--
-- state: pending (asked for), building, ready, failed (error says why), removing (asked to go; the row
-- stays until the index is dropped). A field has at most one index that is not being removed.
CREATE TABLE collection_indexes (
    id            bigserial   PRIMARY KEY,
    collection_id uuid        NOT NULL REFERENCES collections(space_id) ON DELETE CASCADE,
    field         text        NOT NULL CHECK (field ~ '^[a-z][a-z0-9_]{0,62}$'),
    kind          text        NOT NULL CHECK (kind IN ('number', 'text')),
    state         text        NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'building', 'ready', 'failed', 'removing')),
    error         text,
    requested_by  uuid        REFERENCES users(id) ON DELETE SET NULL,
    requested_at  timestamptz NOT NULL DEFAULT now(),
    ready_at      timestamptz
);

CREATE UNIQUE INDEX collection_indexes_field ON collection_indexes (collection_id, field) WHERE state <> 'removing';

-- Queries that took long and could have used an index on a field: per collection, field and day, how
-- many and the slowest. No values of the query are kept. They make the hints that an index would pay
-- off; rows older than 30 days are deleted.
CREATE TABLE collection_slow_queries (
    collection_id uuid NOT NULL REFERENCES collections(space_id) ON DELETE CASCADE,
    field         text NOT NULL,
    day           date NOT NULL DEFAULT current_date,
    queries       int  NOT NULL DEFAULT 0,
    slowest_ms    int  NOT NULL DEFAULT 0,
    PRIMARY KEY (collection_id, field, day)
);

-- +goose Down
-- The indexes built for collections and their statistics go first; they are found by their names.
-- +goose StatementBegin
DO $$
DECLARE
    r record;
BEGIN
    FOR r IN SELECT c.relname FROM pg_class c JOIN pg_index i ON i.indexrelid = c.oid
             WHERE i.indrelid = 'collection_objects'::regclass AND c.relname ~ '^collection_field_[0-9]+$' LOOP
        EXECUTE format('DROP INDEX IF EXISTS %I', r.relname);
    END LOOP;
    FOR r IN SELECT stxname FROM pg_statistic_ext
             WHERE stxrelid = 'collection_objects'::regclass AND stxname ~ '^collection_field_[0-9]+$' LOOP
        EXECUTE format('DROP STATISTICS IF EXISTS %I', r.stxname);
    END LOOP;
END $$;
-- +goose StatementEnd
DROP TABLE collection_slow_queries;
DROP TABLE collection_indexes;
