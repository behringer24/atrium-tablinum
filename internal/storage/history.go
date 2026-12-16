package storage

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// keepSamples is how many days of daily sizes are kept.
const keepSamples = 400

const dayLayout = "2006-01-02"

// RecordSize writes the size of the database as today's value (UTC; a later call on the same day replaces it, so the
// day holds the last measurement) and deletes the days that are older than keepSamples. It returns the size.
func RecordSize(ctx context.Context, pool *pgxpool.Pool, now time.Time) (int64, error) {
	var size int64
	if err := pool.QueryRow(ctx, `SELECT pg_database_size(current_database())`).Scan(&size); err != nil {
		return 0, err
	}
	day := now.UTC().Format(dayLayout)
	if _, err := pool.Exec(ctx, `INSERT INTO storage_samples (day, database_bytes) VALUES ($1::date, $2)
ON CONFLICT (day) DO UPDATE SET database_bytes = EXCLUDED.database_bytes`, day, size); err != nil {
		return 0, err
	}
	if _, err := pool.Exec(ctx, `DELETE FROM storage_samples WHERE day < $1::date - $2::int`, day, keepSamples); err != nil {
		return 0, err
	}
	return size, nil
}

// Growth is how much the database has changed over a number of whole days.
type Growth struct {
	// Bytes is negative when the database became smaller (entries deleted and the space given back).
	Bytes int64
	Days  int
}

// GrowthOver compares the current size with the value of the day that is window ago or the closest older one; with
// less history than that, with the oldest day that is at least one day old. nil says that there is no such day yet.
func GrowthOver(ctx context.Context, pool *pgxpool.Pool, current int64, now time.Time, window time.Duration) (*Growth, error) {
	today := now.UTC().Truncate(24 * time.Hour)
	var day time.Time
	var bytes int64
	err := pool.QueryRow(ctx, `SELECT day, database_bytes FROM storage_samples WHERE day <= $1::date ORDER BY day DESC LIMIT 1`,
		today.Add(-window).Format(dayLayout)).Scan(&day, &bytes)
	if errors.Is(err, pgx.ErrNoRows) {
		err = pool.QueryRow(ctx, `SELECT day, database_bytes FROM storage_samples WHERE day < $1::date ORDER BY day ASC LIMIT 1`,
			today.Format(dayLayout)).Scan(&day, &bytes)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	days := int(today.Sub(day.UTC().Truncate(24*time.Hour)).Hours() / 24)
	if days < 1 {
		return nil, nil
	}
	return &Growth{Bytes: current - bytes, Days: days}, nil
}
