-- +goose Up
-- The size of the database once a day (the last value measured that day), so that the daily report of an instance
-- admin can say how fast it grows (internal/storage). A few hundred small rows at most: older days are deleted.
CREATE TABLE storage_samples (
    day            date   PRIMARY KEY,
    database_bytes bigint NOT NULL CHECK (database_bytes >= 0)
);

-- +goose Down
DROP TABLE IF EXISTS storage_samples;
