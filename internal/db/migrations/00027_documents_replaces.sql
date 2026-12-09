-- +goose Up
-- Summarising with replaces (docs/relations.md, store_knowledge): a summary that waits as a draft remembers
-- which entries it is to replace, with the version of each as it was read. The curator who approves the
-- draft archives those sources that have not changed since; the column is cleared afterwards. NULL for
-- every other entry.
ALTER TABLE documents ADD COLUMN replaces jsonb;

-- +goose Down
ALTER TABLE documents DROP COLUMN IF EXISTS replaces;
