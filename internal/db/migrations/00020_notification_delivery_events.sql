-- +goose Up
-- A delivery that merges several events remembers which ones (up to a cap), so that a mail can name what
-- waits: the facts (title, type, author) are looked up when the message is made, never stored here.
ALTER TABLE notification_deliveries ADD COLUMN event_ids uuid[] NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE notification_deliveries DROP COLUMN event_ids;
