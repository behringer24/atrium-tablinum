package storage

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Table is one table of the database with everything that belongs to it: its indexes and the data stored outside
// the row (TOAST).
type Table struct {
	Name  string
	Bytes int64
}

// Database is how much room the database takes.
type Database struct {
	// Bytes is the size of the whole database, as Postgres counts it (tables, indexes, TOAST and the system tables).
	Bytes int64
	// Largest are the biggest tables of the schema in use, the biggest first.
	Largest []Table
}

// Measure reads the size of the current database and its largest tables. It reads names and sizes from the catalogue
// and no row of any table, and it works with the restricted account of the standard setup.
func Measure(ctx context.Context, pool *pgxpool.Pool, top int) (Database, error) {
	var d Database
	if err := pool.QueryRow(ctx, `SELECT pg_database_size(current_database())`).Scan(&d.Bytes); err != nil {
		return Database{}, err
	}
	if top <= 0 {
		return d, nil
	}
	rows, err := pool.Query(ctx, `SELECT c.relname, pg_total_relation_size(c.oid)
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p', 'm') AND n.nspname = current_schema()
ORDER BY pg_total_relation_size(c.oid) DESC, c.relname
LIMIT $1`, top)
	if err != nil {
		return Database{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var t Table
		if err := rows.Scan(&t.Name, &t.Bytes); err != nil {
			return Database{}, err
		}
		d.Largest = append(d.Largest, t)
	}
	return d, rows.Err()
}
