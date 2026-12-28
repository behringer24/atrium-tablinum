package collections

import (
	"context"
	"encoding/json"
	"errors"
	"sort"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The database keeps counts per collection (migration 00024): triggers on collection_objects add a
// row of differences to collection_count_changes for every statement, and a write folds these rows
// into collection_counts before it commits. The counts of a collection are its row in collection_counts
// plus its rows in collection_count_changes, so they are exact in every transaction, and reading them
// costs a few rows instead of a pass over the records.

// counts are the counts of one collection.
type counts struct {
	Objects   int
	WithExtra int
	Bytes     int64
	// InData and InExtra count, per name, the records that have it in data and in extra.
	InData  map[string]int
	InExtra map[string]int
	// Changes counts the statements that changed the records (migration 00032): equal counts mean equal records.
	Changes int64
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// loadCounts reads the counts of one collection.
func loadCounts(ctx context.Context, q querier, id uuid.UUID) (counts, error) {
	var (
		c      counts
		fields []byte
	)
	err := q.QueryRow(ctx, `
WITH u AS (
    SELECT objects, with_extra, bytes, fields, changes FROM collection_counts WHERE collection_id = $1
    UNION ALL
    SELECT objects, with_extra, bytes, fields, changes FROM collection_count_changes WHERE collection_id = $1
)
SELECT (SELECT COALESCE(sum(objects), 0)::bigint FROM u), (SELECT COALESCE(sum(with_extra), 0)::bigint FROM u),
       (SELECT COALESCE(sum(bytes), 0)::bigint FROM u), (SELECT COALESCE(sum(changes), 0)::bigint FROM u),
       COALESCE((SELECT jsonb_object_agg(k, jsonb_build_array(in_data, in_extra)) FROM (
           SELECT k, sum((v->>0)::bigint) AS in_data, sum((v->>1)::bigint) AS in_extra
           FROM u, jsonb_each(u.fields) e(k, v) GROUP BY k) s
       WHERE in_data <> 0 OR in_extra <> 0), '{}')`, id).Scan(&c.Objects, &c.WithExtra, &c.Bytes, &c.Changes, &fields)
	if err != nil {
		return counts{}, err
	}
	var m map[string][2]int
	if err := json.Unmarshal(fields, &m); err != nil {
		return counts{}, err
	}
	c.InData, c.InExtra = map[string]int{}, map[string]int{}
	for k, v := range m {
		if v[0] != 0 {
			c.InData[k] = v[0]
		}
		if v[1] != 0 {
			c.InExtra[k] = v[1]
		}
	}
	return c, nil
}

// State identifies the records of a collection at one moment: the change count and the version of its schema. Two
// equal states of a collection mean equal records and fields.
type State struct {
	Changes int64
	Schema  int
}

// StateOf reads the state of a collection. Read in a transaction that sees one snapshot, it is the state of the
// records the same transaction reads.
func StateOf(ctx context.Context, q querier, id uuid.UUID) (State, error) {
	var st State
	err := q.QueryRow(ctx, `SELECT c.schema_version,
  (SELECT COALESCE(sum(changes), 0)::bigint FROM collection_counts WHERE collection_id = $1)
  + (SELECT COALESCE(sum(changes), 0)::bigint FROM collection_count_changes WHERE collection_id = $1)
FROM collections c WHERE c.space_id = $1`, id).Scan(&st.Schema, &st.Changes)
	if errors.Is(err, pgx.ErrNoRows) {
		return State{}, ErrNotFound
	}
	return st, err
}

// SchemaOf reads the schema of a collection, whoever asks: with StateOf in the same transaction it is the schema of
// the records that transaction reads. The caller checks the rights.
func SchemaOf(ctx context.Context, q querier, id uuid.UUID) (Schema, error) {
	var sc Schema
	var fields []byte
	err := q.QueryRow(ctx, `SELECT fields, key_fields, compare_fields FROM collections WHERE space_id = $1`, id).Scan(&fields, &sc.Key, &sc.Compare)
	if errors.Is(err, pgx.ErrNoRows) {
		return Schema{}, ErrNotFound
	}
	if err != nil {
		return Schema{}, err
	}
	return sc, json.Unmarshal(fields, &sc.Fields)
}

// Parked reads how many records a collection has and, per name, how many of them keep a value beside the fields
// because it did not fit. The caller checks the rights.
func Parked(ctx context.Context, q querier, id uuid.UUID) (records int, parked map[string]int, err error) {
	c, err := loadCounts(ctx, q, id)
	return c.Objects, c.InExtra, err
}

// missing reports, per field, how many records have no value in it and how many keep one in extra;
// nil maps when there is nothing to report.
func (c counts) missing(fields []string) (map[string]int, map[string]int) {
	missing, parked := map[string]int{}, map[string]int{}
	for _, f := range fields {
		if n := c.Objects - c.InData[f]; n > 0 {
			missing[f] = n
		}
		if n := c.InExtra[f]; n > 0 {
			parked[f] = n
		}
	}
	if len(missing) == 0 {
		missing = nil
	}
	if len(parked) == 0 {
		parked = nil
	}
	return missing, parked
}

// topExtra returns the names most often kept in extra, at most n.
func (c counts) topExtra(n int) map[string]int {
	if len(c.InExtra) == 0 {
		return nil
	}
	names := make([]string, 0, len(c.InExtra))
	for k := range c.InExtra {
		names = append(names, k)
	}
	sort.Slice(names, func(i, j int) bool {
		if c.InExtra[names[i]] != c.InExtra[names[j]] {
			return c.InExtra[names[i]] > c.InExtra[names[j]]
		}
		return names[i] < names[j]
	})
	out := map[string]int{}
	for _, k := range names[:min(n, len(names))] {
		out[k] = c.InExtra[k]
	}
	return out
}

// foldCounts moves the differences recorded so far into collection_counts. It runs inside a write
// just before the commit and never waits: when another write holds the row of the collection, that
// write folds, and the differences stay until then. It holds the row until its own commit.
func foldCounts(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	var locked bool
	err := tx.QueryRow(ctx, `SELECT true FROM collection_counts WHERE collection_id = $1 FOR UPDATE SKIP LOCKED`, id).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
WITH gone AS (
    DELETE FROM collection_count_changes WHERE collection_id = $1
    RETURNING objects, with_extra, bytes, fields, changes
), merged AS (
    SELECT k, sum((v->>0)::bigint) AS in_data, sum((v->>1)::bigint) AS in_extra
    FROM (SELECT fields FROM collection_counts WHERE collection_id = $1 UNION ALL SELECT fields FROM gone) u,
         jsonb_each(u.fields) e(k, v)
    GROUP BY k
)
UPDATE collection_counts SET
    objects    = objects + (SELECT COALESCE(sum(objects), 0) FROM gone),
    with_extra = with_extra + (SELECT COALESCE(sum(with_extra), 0) FROM gone),
    bytes      = bytes + (SELECT COALESCE(sum(bytes), 0) FROM gone),
    changes    = changes + (SELECT COALESCE(sum(changes), 0) FROM gone),
    fields     = COALESCE((SELECT jsonb_object_agg(k, jsonb_build_array(in_data, in_extra)) FROM merged
                           WHERE in_data <> 0 OR in_extra <> 0), '{}')
WHERE collection_id = $1 AND EXISTS (SELECT 1 FROM gone)`, id)
	return err
}
