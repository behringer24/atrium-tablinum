-- +goose Up
-- Relations (docs/relations.md): directed, typed links between knowledge entries, records of collections
-- and collections, so that an assistant can answer "what belongs to this?" exactly instead of by
-- similarity. A relation names its two ends by kind and id; it has no foreign keys because an end can
-- live in one of three tables. The triggers below remove the relations of an end that is deleted, so no
-- relation ever points to nothing, whatever code deletes it.
--
-- type is one of a fixed catalogue kept in the code (internal/relations); the check only keeps the form.
-- The reverse direction is read from the same row (relations_target), never stored twice.
CREATE TABLE relations (
    id          uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    source_kind text        NOT NULL CHECK (source_kind IN ('entry', 'record', 'collection')),
    source_id   uuid        NOT NULL,
    type        text        NOT NULL CHECK (type ~ '^[a-z][a-z_]{1,39}$'),
    target_kind text        NOT NULL CHECK (target_kind IN ('entry', 'record', 'collection')),
    target_id   uuid        NOT NULL,
    note        text        NOT NULL DEFAULT '' CHECK (char_length(note) <= 500),
    created_by  uuid        REFERENCES users(id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    CHECK (source_id <> target_id)
);

CREATE UNIQUE INDEX relations_link ON relations (source_kind, source_id, type, target_kind, target_id);
CREATE INDEX relations_target ON relations (target_kind, target_id);

-- One function for the three triggers: the first argument is the kind of end, the second the column of
-- its id in the table. A trigger with a transition table runs once per statement, so deleting a
-- collection with all its records costs two joins, not a lookup per record.
-- +goose StatementBegin
CREATE FUNCTION relations_forget() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    EXECUTE format('DELETE FROM relations r USING old_rows o WHERE r.source_kind = %L AND r.source_id = o.%I', TG_ARGV[0], TG_ARGV[1]);
    EXECUTE format('DELETE FROM relations r USING old_rows o WHERE r.target_kind = %L AND r.target_id = o.%I', TG_ARGV[0], TG_ARGV[1]);
    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER documents_forget_relations AFTER DELETE ON documents
    REFERENCING OLD TABLE AS old_rows FOR EACH STATEMENT EXECUTE FUNCTION relations_forget('entry', 'id');
CREATE TRIGGER collection_objects_forget_relations AFTER DELETE ON collection_objects
    REFERENCING OLD TABLE AS old_rows FOR EACH STATEMENT EXECUTE FUNCTION relations_forget('record', 'id');
CREATE TRIGGER collections_forget_relations AFTER DELETE ON collections
    REFERENCING OLD TABLE AS old_rows FOR EACH STATEMENT EXECUTE FUNCTION relations_forget('collection', 'space_id');

-- +goose Down
DROP TRIGGER IF EXISTS collections_forget_relations ON collections;
DROP TRIGGER IF EXISTS collection_objects_forget_relations ON collection_objects;
DROP TRIGGER IF EXISTS documents_forget_relations ON documents;
DROP FUNCTION IF EXISTS relations_forget();
DROP TABLE IF EXISTS relations;
