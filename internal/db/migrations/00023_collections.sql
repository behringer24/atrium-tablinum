-- +goose Up
-- Collections (docs/collections.md): named sets of typed records, for facts that need exact filters,
-- counts and sums rather than a semantic search. A collection is a node of its own in the space tree
-- (spaces.type = 'collection'): its parent is the team or personal space it belongs to. It inherits the
-- members and, unless it has one of its own, the default role of that space, so internal/authz computes
-- its roles with the same code as for every other space. It holds no entries, skills or sub-spaces: only
-- its records and one description document (documents.kind = 'collection') that makes it findable by
-- search_knowledge.

ALTER TABLE spaces
    DROP CONSTRAINT spaces_type_check,
    ADD CONSTRAINT spaces_type_check CHECK (type IN ('personal', 'team', 'collection')),
    DROP CONSTRAINT spaces_check1,
    ADD CONSTRAINT spaces_settings_not_personal CHECK (type <> 'personal' OR (require_approval = false AND default_role IS NULL)),
    DROP CONSTRAINT spaces_parent_only_team,
    ADD CONSTRAINT spaces_parent_only_team CHECK (parent_id IS NULL OR type IN ('team', 'collection')),
    ADD CONSTRAINT spaces_collection_has_parent CHECK (type <> 'collection' OR parent_id IS NOT NULL);

ALTER TABLE documents
    DROP CONSTRAINT documents_kind_check,
    ADD CONSTRAINT documents_kind_check CHECK (kind IN ('knowledge', 'handoff', 'collection')),
    DROP CONSTRAINT documents_check,
    ADD CONSTRAINT documents_check CHECK (kind <> 'handoff' OR expires_at IS NOT NULL);

-- The current schema of a collection: its field catalogue, the fields that form its key and the fields
-- that are compared to point out likely duplicates when it has no key.
CREATE TABLE collections (
    space_id       uuid        PRIMARY KEY REFERENCES spaces(id) ON DELETE CASCADE,
    document_id    uuid        REFERENCES documents(id) ON DELETE SET NULL,
    schema_version int         NOT NULL DEFAULT 1 CHECK (schema_version > 0),
    fields         jsonb       NOT NULL CHECK (jsonb_typeof(fields) = 'array'),
    key_fields     text[]      NOT NULL DEFAULT '{}',
    compare_fields text[]      NOT NULL DEFAULT '{}',
    -- migrated_at is the time of the last schema change that touched the records; the backups below
    -- belong to it.
    migrated_at    timestamptz,
    created_by     uuid        REFERENCES users(id) ON DELETE SET NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_by     uuid        REFERENCES users(id) ON DELETE SET NULL,
    updated_at     timestamptz NOT NULL DEFAULT now()
);

-- Every published schema version, immutable.
CREATE TABLE collection_schemas (
    collection_id  uuid        NOT NULL REFERENCES collections(space_id) ON DELETE CASCADE,
    version        int         NOT NULL CHECK (version > 0),
    fields         jsonb       NOT NULL,
    key_fields     text[]      NOT NULL,
    compare_fields text[]      NOT NULL,
    created_by     uuid        REFERENCES users(id) ON DELETE SET NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (collection_id, version)
);

-- The records. data always matches the current schema; extra keeps what did not fit (unknown columns,
-- values that could not be converted), each with the original value and the reason. key is the
-- normalized key, unique per collection; NULL when the collection has no key. match is the normalized
-- value of the compare fields, used to point out likely duplicates in a collection without a key.
CREATE TABLE collection_objects (
    id            uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    collection_id uuid        NOT NULL REFERENCES collections(space_id) ON DELETE CASCADE,
    data          jsonb       NOT NULL CHECK (jsonb_typeof(data) = 'object'),
    extra         jsonb       NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(extra) = 'object'),
    key           text,
    match         text,
    revision      int         NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_by    uuid        REFERENCES users(id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_by    uuid        REFERENCES users(id) ON DELETE SET NULL,
    updated_at    timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX collection_objects_key ON collection_objects (collection_id, key) WHERE key IS NOT NULL;
CREATE INDEX collection_objects_collection ON collection_objects (collection_id, id);
CREATE INDEX collection_objects_updated ON collection_objects (collection_id, updated_at DESC);
CREATE INDEX collection_objects_match ON collection_objects (collection_id, match) WHERE match IS NOT NULL;
CREATE INDEX collection_objects_data ON collection_objects USING GIN (data jsonb_path_ops);

-- The state of the records before the last schema change that touched them, so that it can be undone.
-- Purged after the configured number of days.
CREATE TABLE collection_backups (
    collection_id  uuid        NOT NULL REFERENCES collections(space_id) ON DELETE CASCADE,
    schema_version int         NOT NULL,
    object_id      uuid        NOT NULL,
    data           jsonb       NOT NULL,
    extra          jsonb       NOT NULL,
    key            text,
    match          text,
    revision       int         NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (collection_id, schema_version, object_id)
);

-- An import: rows staged from the chat or from a one-time upload link, checked and then committed in
-- one transaction. Nothing reaches collection_objects before the commit. Expired imports are purged.
CREATE TABLE collection_imports (
    id                uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    collection_id     uuid        NOT NULL REFERENCES collections(space_id) ON DELETE CASCADE,
    created_by        uuid        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    mode              text        NOT NULL CHECK (mode IN ('insert', 'upsert')),
    header            text[],
    rows              int         NOT NULL DEFAULT 0,
    bytes             bigint      NOT NULL DEFAULT 0,
    -- upload_token is the SHA-256 of the one-time upload link while it is open; it is cleared when
    -- the link is used or the import is committed.
    upload_token      text,
    upload_expires_at timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now(),
    expires_at        timestamptz NOT NULL
);

CREATE UNIQUE INDEX collection_imports_token ON collection_imports (upload_token) WHERE upload_token IS NOT NULL;
CREATE INDEX collection_imports_expires ON collection_imports (expires_at);

CREATE TABLE collection_import_rows (
    import_id uuid   NOT NULL REFERENCES collection_imports(id) ON DELETE CASCADE,
    line      int    NOT NULL,
    cells     text[] NOT NULL,
    PRIMARY KEY (import_id, line)
);

-- Limits for collections, resolved like the other limits (a space or user override, the runtime
-- default, config.yaml). They count all collections below a space together.
ALTER TABLE quotas
    ADD COLUMN collections  int    CHECK (collections >= 0),
    ADD COLUMN objects      int    CHECK (objects >= 0),
    ADD COLUMN object_bytes bigint CHECK (object_bytes >= 0);

-- +goose Down
ALTER TABLE quotas DROP COLUMN object_bytes, DROP COLUMN objects, DROP COLUMN collections;
DROP TABLE collection_import_rows;
DROP TABLE collection_imports;
DROP TABLE collection_backups;
DROP TABLE collection_objects;
DROP TABLE collection_schemas;
DROP TABLE collections;
DELETE FROM documents WHERE kind = 'collection';
DELETE FROM spaces WHERE type = 'collection';
ALTER TABLE documents
    DROP CONSTRAINT documents_check,
    ADD CONSTRAINT documents_check CHECK (kind = 'knowledge' OR expires_at IS NOT NULL),
    DROP CONSTRAINT documents_kind_check,
    ADD CONSTRAINT documents_kind_check CHECK (kind IN ('knowledge', 'handoff'));
ALTER TABLE spaces
    DROP CONSTRAINT spaces_collection_has_parent,
    DROP CONSTRAINT spaces_parent_only_team,
    ADD CONSTRAINT spaces_parent_only_team CHECK (parent_id IS NULL OR type = 'team'),
    DROP CONSTRAINT spaces_settings_not_personal,
    ADD CONSTRAINT spaces_check1 CHECK (type = 'team' OR (require_approval = false AND default_role IS NULL)),
    DROP CONSTRAINT spaces_type_check,
    ADD CONSTRAINT spaces_type_check CHECK (type IN ('personal', 'team'));
