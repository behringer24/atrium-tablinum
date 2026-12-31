-- +goose Up
-- The open download links of export_knowledge and export_objects. They were kept in the memory of the server, so they
-- were lost with every restart. Only the hash of the token is stored; a row is deleted when its link is used or has
-- expired. "scope" is what the link exports: a space, '*' for all team spaces the person administers, or
-- 'collection:<id>', and then "spec" says which records in which form (json, not jsonb: it is only stored and read).
CREATE TABLE export_links (
    token_hash bytea       PRIMARY KEY CHECK (octet_length(token_hash) = 32),
    user_id    uuid        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    scope      text        NOT NULL,
    spec       json,
    expires_at timestamptz NOT NULL
);
CREATE INDEX export_links_user_idx ON export_links (user_id);
CREATE INDEX export_links_expires_idx ON export_links (expires_at);

-- +goose Down
DROP TABLE export_links;
