-- +goose Up
-- Review reminders (docs/design/notifications.md, event review_due): review_notified_for is the review date
-- (documents.review_due_at) for which the notice was made. An entry is announced once for each date, so a new
-- date makes it due again and a restart or a second run tells nobody twice. NULL for every existing entry.
ALTER TABLE documents ADD COLUMN review_notified_for timestamptz;

-- +goose Down
ALTER TABLE documents DROP COLUMN IF EXISTS review_notified_for;
