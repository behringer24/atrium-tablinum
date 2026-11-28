-- +goose Up
-- The daily report: a mail with the figures of the last 24 hours and what waits, per person by role, sent once
-- a day through a mail connection. It is chosen per connection next to the events, independent of them
-- (docs/design/notifications.md). report_last is the slot (a time of a day) that was handed to the delivery task last;
-- it makes sure that a report is made once per day, also with several instances.
ALTER TABLE notification_settings
    ADD COLUMN report_enabled boolean     NOT NULL DEFAULT false,
    ADD COLUMN report_at      text        NOT NULL DEFAULT '07:00',
    ADD COLUMN report_empty   boolean     NOT NULL DEFAULT false,
    ADD COLUMN report_last    timestamptz;

-- +goose Down
ALTER TABLE notification_settings
    DROP COLUMN report_enabled,
    DROP COLUMN report_at,
    DROP COLUMN report_empty,
    DROP COLUMN report_last;
