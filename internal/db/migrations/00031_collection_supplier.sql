-- +goose Up
-- A collection can be supplied by a service account: the records then come from a source outside Atrium,
-- and nobody else writes them (docs/collections.md, "Supplied collections"). source says where the data comes
-- from and as_of how current it is; both are shown with the collection and with every query, and a person who
-- manages the collection may set them for data brought in by hand as well. When the account is deleted the
-- collection is no longer supplied.
ALTER TABLE collections
    ADD COLUMN supplier_id uuid REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN source      text NOT NULL DEFAULT '' CHECK (length(source) <= 500),
    ADD COLUMN as_of       timestamptz;

-- +goose Down
ALTER TABLE collections
    DROP COLUMN as_of,
    DROP COLUMN source,
    DROP COLUMN supplier_id;
