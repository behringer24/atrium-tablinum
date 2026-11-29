-- +goose Up
-- What a person has switched off for themselves (docs/design/notifications.md, "Personal choices"). A row means
-- "off", no row means "on", so nothing changes for anybody without rows and a new kind of notice is on for everybody.
-- kind is an event, daily_report, or '*' for everything; space_id is set only for a waiting draft in one space
-- (NULL = every space). The rows go with the person and with the space.
CREATE TABLE notification_choices (
    id         bigserial   PRIMARY KEY,
    user_id    uuid        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind       text        NOT NULL,
    space_id   uuid        REFERENCES spaces(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX notification_choices_unique ON notification_choices (user_id, kind, COALESCE(space_id, '00000000-0000-0000-0000-000000000000'::uuid));

-- +goose Down
DROP TABLE notification_choices;
