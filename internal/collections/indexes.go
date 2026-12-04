package collections

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/behringer24/atrium-tablinum/internal/docs"
)

// Indexes on single fields (docs/collections.md, "Indexes").
//
// Without one, a query that compares a field by range (gt, gte, lt, lte) or sorts by it reads every
// record of the collection. An index is a sorted list of one field's values in one collection: a
// partial index on collection_objects on exactly the expression the query compiler writes for the
// field (valueSQL), so that the planner can match the two. Queries are planned with their values
// (readTx), which is what lets the planner see that an index covers the collection and the field.
//
// An admin of the collection asks for an index or removes it; MaintainIndexes builds and drops them in
// the background with CREATE and DROP INDEX CONCURRENTLY, which block neither reading nor writing. The
// server's account may not change the schema, so these statements run with the account that owns it
// (Options.OwnerURL, database.migration_url), from the fixed template in createIndexSQL, with a field
// name checked against nameRe and the collection's id: nothing a caller writes reaches the SQL. That
// connection is open only while there is something to build or drop.

const (
	kindNumber = "number"
	kindText   = "text"
	// maxIndexedText is the longest text value an index takes, in characters: an entry of the index
	// must stay below about 2.7 KB.
	maxIndexedText = 500
	// hintDays is how far back slow queries count for a hint; unusedDays how long a built index must
	// have gone unused before the hint says it can go.
	hintDays   = 14
	unusedDays = 30
	// keepSlowDays is how long the counts of slow queries are kept.
	keepSlowDays = 30
	// A slow query counts for a field it compares by range only when the comparison matches at most
	// maxIndexShare of the records, judged from a sample of sampleSize records (selective).
	maxIndexShare = 0.1
	sampleSize    = 1000
)

// Index states.
const (
	IndexPending  = "pending"
	IndexBuilding = "building"
	IndexReady    = "ready"
	IndexFailed   = "failed"
	IndexRemoving = "removing"
)

// Index is the index on one field of a collection.
type Index struct {
	Field       string     `json:"field"`
	State       string     `json:"state"`
	Error       string     `json:"error,omitempty"`
	RequestedAt time.Time  `json:"requested_at"`
	ReadyAt     *time.Time `json:"ready_at,omitempty"`
	// Uses counts how often the database used the index since it was built (or its statistics were
	// reset); Bytes is its size on disk.
	Uses  int64 `json:"uses"`
	Bytes int64 `json:"bytes"`

	id   int64
	kind string
}

// IndexSuggestion says that an index on a field would pay off (action add) or has not been used for
// a long time (action remove).
type IndexSuggestion struct {
	Field  string `json:"field"`
	Action string `json:"action"`
	// SlowQueries counts the queries of the last 14 days that sorted by the field or picked out few
	// records by it (selective), had no index for it and took longer than the threshold or hit the time
	// limit; SlowestMS is the slowest of them.
	SlowQueries int `json:"slow_queries,omitempty"`
	SlowestMS   int `json:"slowest_ms,omitempty"`
	// Records is the number of records of the collection.
	Records int `json:"records,omitempty"`
	// TookMS is the time of the query that brought the hint (query hints only).
	TookMS int `json:"took_ms,omitempty"`
	// UnusedSince is when the index was built, for an index that has not been used since.
	UnusedSince *time.Time `json:"unused_since,omitempty"`
}

func indexName(id int64) string { return "collection_field_" + strconv.FormatInt(id, 10) }

// indexKind says whether a field can have an index and of which kind: number for integer and number
// fields, text for dates, choices and texts of at most maxIndexedText characters. why says what
// stands in the way otherwise.
func indexKind(f Field) (kind, why string) {
	switch f.Type {
	case TypeInteger, TypeNumber:
		return kindNumber, ""
	case TypeDate, TypeChoice:
		return kindText, ""
	case TypeText:
		if f.maxLength() <= maxIndexedText {
			return kindText, ""
		}
		return "", fmt.Sprintf("a text field can have an index only when its values have at most %d characters; set max_length to %d or less first (manage_collection action=schema)", maxIndexedText, maxIndexedText)
	case TypeBoolean:
		return "", "a yes/no field has only two values, so an index would not make its queries faster"
	}
	return "", "a list field needs no index: contains finds its records through the index on all values already"
}

// fitsTextIndex says whether every value of the field fits an index of kind text on its name.
func fitsTextIndex(f Field) bool {
	switch f.Type {
	case TypeText:
		return f.maxLength() <= maxIndexedText
	case TypeList:
		return false
	}
	return true
}

// valueSQL is the SQL of a field's value in comparisons and sorting; data is the column, name the SQL
// of the field's name (a parameter in a query, a literal in an index). An index is built on exactly
// this expression. A number is read only where the value is a JSON number, so that the expression
// never fails, also not while a migration gives a field another type and its old index still exists.
func valueSQL(kind, data, name string) string {
	if kind == kindNumber {
		return "(CASE WHEN jsonb_typeof(" + data + "->" + name + ") = 'number' THEN (" + data + "->>" + name + ")::numeric END)"
	}
	return "(" + data + "->>" + name + ")"
}

// createIndexSQL returns the statements that build an index: the index, and statistics of the same
// expression. Postgres keeps no statistics for the expression of a partial index; without them it
// guesses that a range matches a third of the records and prefers reading the collection in the order
// of the record ids. The statistics cover the expression over all collections, which is close enough
// for the planner to tell a narrow range from a wide one.
func createIndexSQL(id int64, collection uuid.UUID, field, kind string) (index, stats string, err error) {
	if !nameRe.MatchString(field) || (kind != kindNumber && kind != kindText) {
		return "", "", fmt.Errorf("index %d: field %q or kind %q is not valid", id, field, kind)
	}
	expr := valueSQL(kind, "data", "'"+field+"'")
	index = fmt.Sprintf("CREATE INDEX CONCURRENTLY IF NOT EXISTS %s ON collection_objects (%s) WHERE collection_id = '%s'",
		indexName(id), expr, collection.String())
	stats = fmt.Sprintf("CREATE STATISTICS IF NOT EXISTS %s ON (%s) FROM collection_objects", indexName(id), expr)
	return index, stats, nil
}

// dropIndex drops an index and its statistics.
func dropIndex(ctx context.Context, conn *pgx.Conn, name string) error {
	ident := pgx.Identifier{name}.Sanitize()
	if _, err := conn.Exec(ctx, `DROP STATISTICS IF EXISTS `+ident); err != nil {
		return err
	}
	_, err := conn.Exec(ctx, `DROP INDEX CONCURRENTLY IF EXISTS `+ident)
	return err
}

type queryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// loadIndexes reads the indexes of a collection, with those being removed when removing is set and
// with their use and size when stats is set.
func loadIndexes(ctx context.Context, q queryer, id uuid.UUID, removing, stats bool) ([]Index, error) {
	use := "0::bigint, 0::bigint"
	join := ""
	if stats {
		use = "COALESCE(st.idx_scan, 0), COALESCE(pg_relation_size(st.indexrelid), 0)"
		join = "LEFT JOIN pg_stat_user_indexes st ON st.relname = 'collection_objects' AND st.indexrelname = 'collection_field_' || i.id"
	}
	where := " AND i.state <> 'removing'"
	if removing {
		where = ""
	}
	rows, err := q.Query(ctx, `SELECT i.id, i.field, i.kind, i.state, COALESCE(i.error, ''), i.requested_at, i.ready_at, `+use+`
FROM collection_indexes i `+join+` WHERE i.collection_id = $1`+where+` ORDER BY i.field, i.id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Index
	for rows.Next() {
		var x Index
		if err := rows.Scan(&x.id, &x.Field, &x.kind, &x.State, &x.Error, &x.RequestedAt, &x.ReadyAt, &x.Uses, &x.Bytes); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// Indexes lists the indexes of a collection the caller may read, with how often they were used.
func (s *Store) Indexes(ctx context.Context, a docs.Actor, id uuid.UUID) ([]Index, error) {
	c, err := s.Get(ctx, a, id)
	if err != nil {
		return nil, err
	}
	return loadIndexes(ctx, s.pool, c.ID, true, true)
}

// SetIndex asks for an index on a field (admins of the collection). It returns at once; the index is
// built in the background (MaintainIndexes). Asking again for an index that failed tries again.
func (s *Store) SetIndex(ctx context.Context, a docs.Actor, id uuid.UUID, field string) (Index, bool, error) {
	c, err := s.Get(ctx, a, id)
	if err != nil {
		return Index{}, false, err
	}
	if !CanManage(a, c) {
		return Index{}, false, ErrForbidden
	}
	if c.Archived {
		return Index{}, false, invalid("the collection is archived; restore it first")
	}
	if s.opt.MaxFieldIndexes <= 0 {
		return Index{}, false, invalid("indexes on fields are switched off on this instance (collections.max_field_indexes); an instance admin can switch them on")
	}
	field = strings.ToLower(strings.TrimSpace(field))
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Index{}, false, err
	}
	defer tx.Rollback(ctx)
	// The row of the collection orders this with schema changes, which move or remove indexes; the
	// advisory lock orders it with the other collections for the limit of the instance.
	if c, err = s.load(ctx, tx, id, " FOR UPDATE OF c"); err != nil {
		return Index{}, false, err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('atrium:collection_indexes'))`); err != nil {
		return Index{}, false, err
	}
	f, ok := c.Schema.Field(field)
	if !ok {
		return Index{}, false, invalid("field %q is not in the schema (describe_collection lists the fields)", field)
	}
	kind, why := indexKind(f)
	if kind == "" {
		return Index{}, false, invalid("field %s: %s", f.Name, why)
	}
	list, err := loadIndexes(ctx, tx, c.ID, false, false)
	if err != nil {
		return Index{}, false, err
	}
	for _, x := range list {
		if x.Field != f.Name {
			continue
		}
		if x.State != IndexFailed {
			return x, false, nil
		}
		if _, err := tx.Exec(ctx, `UPDATE collection_indexes SET state = 'pending', kind = $2, error = NULL, requested_by = $3, requested_at = now()
WHERE id = $1`, x.id, kind, a.User.ID); err != nil {
			return Index{}, false, err
		}
		return s.finishSetIndex(ctx, tx, a, c, f.Name)
	}
	if len(list) >= s.opt.MaxFieldIndexes {
		return Index{}, false, invalid("this collection has %d indexes, the most it may have (collections.max_field_indexes); remove one it needs less first", len(list))
	}
	if s.opt.MaxFieldIndexesTotal > 0 {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM collection_indexes WHERE state <> 'removing'`).Scan(&n); err != nil {
			return Index{}, false, err
		}
		if n >= s.opt.MaxFieldIndexesTotal {
			return Index{}, false, errors.Join(ErrQuota, fmt.Errorf("the instance has %d indexes on fields of collections, its limit (collections.max_field_indexes_total, set by an instance admin)", n))
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO collection_indexes (collection_id, field, kind, requested_by) VALUES ($1, $2, $3, $4)`,
		c.ID, f.Name, kind, a.User.ID); err != nil {
		return Index{}, false, err
	}
	return s.finishSetIndex(ctx, tx, a, c, f.Name)
}

func (s *Store) finishSetIndex(ctx context.Context, tx pgx.Tx, a docs.Actor, c Collection, field string) (Index, bool, error) {
	if err := s.record(ctx, tx, a, c, "collection_index", map[string]any{"collection": c.Slug, "field": field, "index": "set"}); err != nil {
		return Index{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Index{}, false, err
	}
	list, err := loadIndexes(ctx, s.pool, c.ID, false, false)
	if err != nil {
		return Index{}, false, err
	}
	for _, x := range list {
		if x.Field == field {
			return x, true, nil
		}
	}
	return Index{}, false, ErrNotFound
}

// RemoveIndex takes the index off a field (admins of the collection); it is dropped in the background.
func (s *Store) RemoveIndex(ctx context.Context, a docs.Actor, id uuid.UUID, field string) error {
	c, err := s.Get(ctx, a, id)
	if err != nil {
		return err
	}
	if !CanManage(a, c) {
		return ErrForbidden
	}
	field = strings.ToLower(strings.TrimSpace(field))
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if c, err = s.load(ctx, tx, id, " FOR UPDATE OF c"); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE collection_indexes SET state = 'removing' WHERE collection_id = $1 AND field = $2 AND state <> 'removing'`, c.ID, field)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return invalid("the field %q has no index", field)
	}
	if err := s.record(ctx, tx, a, c, "collection_index", map[string]any{"collection": c.Slug, "field": field, "index": "remove"}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// indexChange is what a schema change does to one index: remove it, and build one on field instead
// when field is set.
type indexChange struct {
	id          int64
	field, kind string
	note        string
}

// planIndexes says what a schema change does to the indexes of a collection. An index follows its
// field when the field is renamed and is built again when the field's type needs another kind; it goes
// with the field or when the field can no longer have one. A change that would let longer texts under
// the name of an index (one being removed included, until it is gone) is refused: they would not fit
// the index, and every write of such a text would fail.
func planIndexes(list []Index, nw Schema, renames map[string]string) ([]indexChange, []string, error) {
	for _, x := range list {
		if x.kind != kindText {
			continue
		}
		if f, ok := nw.Field(x.Field); ok && !fitsTextIndex(f) {
			if x.State == IndexRemoving {
				return nil, nil, invalid("the index on %s is still being removed, and the new schema lets longer values into %s than it takes; try again in a minute", x.Field, x.Field)
			}
			return nil, nil, invalid("the field %s has an index, which takes values of at most %d characters: keep max_length at %d or less, or remove the index first (manage_collection action=index, remove=true) and change the schema once it is gone", x.Field, maxIndexedText, maxIndexedText)
		}
	}
	var (
		changes []indexChange
		notes   []string
		kept    = map[string]bool{}
	)
	type move struct {
		x           Index
		field, kind string
	}
	var moves []move
	for _, x := range list {
		if x.State == IndexRemoving {
			continue
		}
		target := x.Field
		if r, ok := renames[x.Field]; ok {
			target = r
		}
		f, ok := nw.Field(target)
		if !ok {
			changes = append(changes, indexChange{id: x.id})
			notes = append(notes, fmt.Sprintf("the index on %s goes with the field", x.Field))
			continue
		}
		kind, why := indexKind(f)
		switch {
		case kind == "":
			changes = append(changes, indexChange{id: x.id})
			notes = append(notes, fmt.Sprintf("the index on %s is removed: %s", x.Field, why))
		case target == x.Field && kind == x.kind:
			kept[target] = true
		default:
			moves = append(moves, move{x, target, kind})
		}
	}
	for _, m := range moves {
		if kept[m.field] {
			changes = append(changes, indexChange{id: m.x.id})
			notes = append(notes, fmt.Sprintf("the index on %s goes; %s keeps its own", m.x.Field, m.field))
			continue
		}
		kept[m.field] = true
		changes = append(changes, indexChange{id: m.x.id, field: m.field, kind: m.kind})
		if m.field != m.x.Field {
			notes = append(notes, fmt.Sprintf("the index on %s moves to %s and is built again", m.x.Field, m.field))
		} else {
			notes = append(notes, fmt.Sprintf("the index on %s is built again for the new type", m.x.Field))
		}
	}
	return changes, notes, nil
}

// applyIndexChanges marks indexes for removal and asks for those built instead, in the transaction of
// a schema change.
func applyIndexChanges(ctx context.Context, tx pgx.Tx, collection uuid.UUID, changes []indexChange, by uuid.UUID) error {
	for _, ch := range changes {
		if _, err := tx.Exec(ctx, `UPDATE collection_indexes SET state = 'removing' WHERE id = $1`, ch.id); err != nil {
			return err
		}
	}
	for _, ch := range changes {
		if ch.field == "" {
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO collection_indexes (collection_id, field, kind, requested_by) VALUES ($1, $2, $3, $4)`,
			collection, ch.field, ch.kind, by); err != nil {
			return err
		}
	}
	return nil
}

// ownerConn opens a connection with the account that owns the schema, or takes one of the pool when
// the server runs with one account. release undoes what the work set on it.
func (s *Store) ownerConn(ctx context.Context) (*pgx.Conn, func(), error) {
	if s.opt.OwnerURL == "" {
		pc, err := s.pool.Acquire(ctx)
		if err != nil {
			return nil, nil, err
		}
		return pc.Conn(), func() {
			c := context.Background()
			_, _ = pc.Exec(c, `SELECT pg_advisory_unlock_all()`)
			_, _ = pc.Exec(c, `RESET statement_timeout`)
			pc.Release()
		}, nil
	}
	conn, err := pgx.Connect(ctx, s.opt.OwnerURL)
	if err != nil {
		return nil, nil, fmt.Errorf("the account that owns the schema (database.migration_url): %w", err)
	}
	return conn, func() { _ = conn.Close(context.Background()) }, nil
}

type indexJob struct {
	id          int64
	collection  uuid.UUID
	field, kind string
	state       string
}

// MaintainIndexes builds the indexes asked for and drops those asked to go or left by a deleted
// collection. It runs in the background (cmd/server), one statement after the other, and opens the
// connection of the account that owns the schema only when there is something to do.
func (s *Store) MaintainIndexes(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `SELECT id, collection_id, field, kind, state FROM collection_indexes
WHERE state IN ('pending', 'building', 'removing') ORDER BY id`)
	if err != nil {
		return err
	}
	var jobs []indexJob
	for rows.Next() {
		var j indexJob
		if err := rows.Scan(&j.id, &j.collection, &j.field, &j.kind, &j.state); err != nil {
			rows.Close()
			return err
		}
		jobs = append(jobs, j)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	orphans, err := s.orphanIndexes(ctx)
	if err != nil {
		return err
	}
	if len(jobs) == 0 && len(orphans) == 0 {
		return nil
	}
	conn, release, err := s.ownerConn(ctx)
	if err != nil {
		return err
	}
	defer release()
	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtext('atrium:collection_indexes_build'))`).Scan(&got); err != nil || !got {
		return err // another server process is at it
	}
	// Building an index of a large table takes longer than any limit for a statement.
	if _, err := conn.Exec(ctx, `SET statement_timeout = 0`); err != nil {
		return err
	}
	var errs []error
	for _, name := range orphans {
		if err := dropIndex(ctx, conn, name); err != nil {
			errs = append(errs, err)
		}
	}
	for _, j := range jobs {
		if ctx.Err() != nil {
			break
		}
		if j.state == IndexRemoving {
			if err := dropIndex(ctx, conn, indexName(j.id)); err != nil {
				errs = append(errs, err)
				continue
			}
			if _, err := s.pool.Exec(ctx, `DELETE FROM collection_indexes WHERE id = $1 AND state = 'removing'`, j.id); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if err := s.buildIndex(ctx, conn, j); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// orphanIndexes are the indexes (and their statistics) of collections whose row is gone (the
// collection was deleted).
func (s *Store) orphanIndexes(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT name FROM (
  SELECT c.relname::text AS name FROM pg_class c JOIN pg_index x ON x.indexrelid = c.oid
  WHERE x.indrelid = 'collection_objects'::regclass
  UNION
  SELECT stxname::text FROM pg_statistic_ext WHERE stxrelid = 'collection_objects'::regclass
) o
WHERE name ~ '^collection_field_[0-9]+$'
  AND NOT EXISTS (SELECT 1 FROM collection_indexes i WHERE 'collection_field_' || i.id = name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// indexValid says whether the index exists (and whether it is complete: a build that was cut off
// leaves an index that is not).
func indexValid(ctx context.Context, conn *pgx.Conn, name string) (exists, valid bool, err error) {
	err = conn.QueryRow(ctx, `SELECT true, x.indisvalid FROM pg_index x WHERE x.indexrelid = to_regclass($1)`, name).Scan(&exists, &valid)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	return exists, valid, err
}

func (s *Store) buildIndex(ctx context.Context, conn *pgx.Conn, j indexJob) error {
	tag, err := s.pool.Exec(ctx, `UPDATE collection_indexes SET state = 'building' WHERE id = $1 AND state IN ('pending', 'building')`, j.id)
	if err != nil || tag.RowsAffected() == 0 {
		return err // removed in the meantime
	}
	name := indexName(j.id)
	index, stats, err := createIndexSQL(j.id, j.collection, j.field, j.kind)
	fail := func(msg string) error {
		_ = dropIndex(context.WithoutCancel(ctx), conn, name)
		_, err := s.pool.Exec(context.WithoutCancel(ctx), `UPDATE collection_indexes SET state = 'failed', error = $2 WHERE id = $1 AND state = 'building'`, j.id, msg)
		return err
	}
	if err != nil {
		return fail(err.Error())
	}
	exists, valid, err := indexValid(ctx, conn, name)
	if err != nil {
		return err
	}
	if exists && !valid {
		// Left by a build that was cut off (a restart): start over.
		if _, err := conn.Exec(ctx, `DROP INDEX CONCURRENTLY IF EXISTS `+name); err != nil {
			return err
		}
	}
	if !valid {
		if _, err := conn.Exec(ctx, index); err != nil {
			if ctx.Err() != nil {
				return nil // the server stops; the next start builds it again
			}
			msg := err.Error()
			var pg *pgconn.PgError
			if errors.As(err, &pg) {
				msg = pg.Message
			}
			return fail("the database could not build the index: " + msg)
		}
		if _, valid, err = indexValid(ctx, conn, name); err != nil {
			return err
		}
		if !valid {
			return fail("the database did not finish the index")
		}
	}
	if _, err := conn.Exec(ctx, stats); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fail("the database could not keep statistics for the index: " + err.Error())
	}
	// Fill the statistics, so that the planner can tell when the index pays off.
	_, _ = conn.Exec(ctx, `ANALYZE collection_objects`)
	_, err = s.pool.Exec(ctx, `UPDATE collection_indexes SET state = 'ready', ready_at = now(), error = NULL WHERE id = $1 AND state = 'building'`, j.id)
	return err
}

// slowQuery counts a query that took long for the fields an index could have served and that have
// none, and returns the hint for one of them when it is due. cp is the compiled filter, sorted the
// first sort field of a page of records. An index serves a sort by its field in any case; a range
// comparison only when it picks out few records (selective): a query that has to read most records
// anyway, such as a sum over all of them, stays as slow with an index and is not counted.
func (s *Store) slowQuery(ctx context.Context, c Collection, cp *compiler, sorted string, took time.Duration) *IndexSuggestion {
	fields := cp.candidates(sorted)
	if len(fields) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	list, err := loadIndexes(ctx, s.pool, c.ID, false, false)
	if err != nil {
		return nil
	}
	var without, ranged []string
	for _, f := range fields {
		if slices.ContainsFunc(list, func(x Index) bool { return x.Field == f && x.State != IndexFailed }) {
			continue
		}
		if f == sorted {
			without = append(without, f)
		} else {
			ranged = append(ranged, f)
		}
	}
	if len(ranged) > 0 {
		without = append(without, s.selective(ctx, c, cp.uses, ranged)...)
	}
	if len(without) == 0 {
		return nil
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO collection_slow_queries (collection_id, field, queries, slowest_ms)
SELECT $1, f, 1, $3 FROM unnest($2::text[]) f
ON CONFLICT (collection_id, field, day) DO UPDATE SET queries = collection_slow_queries.queries + 1,
    slowest_ms = greatest(collection_slow_queries.slowest_ms, excluded.slowest_ms)`, c.ID, without, int(took.Milliseconds())); err != nil {
		return nil
	}
	sugg, err := s.suggestions(ctx, c, list)
	if err != nil {
		return nil
	}
	for _, sg := range sugg {
		if sg.Action == "add" && slices.Contains(without, sg.Field) {
			sg.TookMS = int(took.Milliseconds())
			return &sg
		}
	}
	return nil
}

// selective returns the fields among fields that a range comparison of the query (uses) picks out
// selectively: matching at most maxIndexShare of the collection's records, so that an index on the field
// would spare the query most of its reading. Of several comparisons on one field the most selective
// counts. The share is judged from a sample of sampleSize records: ids are random, so the records that
// follow a random id in the order of ids are a random sample, read through the index on (collection_id,
// id) without touching the others. Without a sample (an error, or no time left) no field is returned,
// so that a query is never counted without evidence.
func (s *Store) selective(ctx context.Context, c Collection, uses []rangeUse, fields []string) []string {
	sc := &compiler{sc: c.Schema}
	sc.arg(c.ID)
	from := sc.arg(uuid.New())
	var cols, owners []string
	for _, u := range uses {
		f, ok := c.Schema.Field(u.field)
		if !ok || !slices.Contains(fields, u.field) {
			continue
		}
		var preds []string
		for _, op := range sortedKeys(u.ops) {
			p, err := sc.condition(f, op, u.ops[op])
			if err != nil {
				return nil
			}
			preds = append(preds, p)
		}
		cols = append(cols, "count(*) FILTER (WHERE "+strings.Join(preds, " AND ")+")")
		owners = append(owners, u.field)
	}
	if len(cols) == 0 {
		return nil
	}
	sql := fmt.Sprintf(`SELECT count(*), %s FROM (
  (SELECT o.data FROM collection_objects o WHERE o.collection_id = $1 AND o.id >= %[2]s ORDER BY o.id LIMIT %[3]d)
  UNION ALL
  (SELECT o.data FROM collection_objects o WHERE o.collection_id = $1 AND o.id < %[2]s ORDER BY o.id LIMIT %[3]d)
  LIMIT %[3]d) o`, strings.Join(cols, ", "), from, sampleSize)
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil
	}
	defer tx.Rollback(ctx)
	// Planned with its values like every query of a collection (readTx).
	if _, err := tx.Exec(ctx, "SET LOCAL plan_cache_mode = force_custom_plan"); err != nil {
		return nil
	}
	counts := make([]int, len(cols)+1)
	dest := make([]any, len(counts))
	for i := range counts {
		dest[i] = &counts[i]
	}
	if err := tx.QueryRow(ctx, sql, sc.args...).Scan(dest...); err != nil || counts[0] == 0 {
		return nil
	}
	var out []string
	for i, field := range owners {
		if float64(counts[i+1]) <= maxIndexShare*float64(counts[0]) && !slices.Contains(out, field) {
			out = append(out, field)
		}
	}
	return out
}

// IndexSuggestions lists the fields of a collection whose queries an index would make faster, and the
// indexes that have not been used for a long time.
func (s *Store) IndexSuggestions(ctx context.Context, a docs.Actor, id uuid.UUID) ([]IndexSuggestion, error) {
	c, err := s.Get(ctx, a, id)
	if err != nil {
		return nil, err
	}
	list, err := loadIndexes(ctx, s.pool, c.ID, false, true)
	if err != nil {
		return nil, err
	}
	return s.suggestions(ctx, c, list)
}

func (s *Store) suggestions(ctx context.Context, c Collection, list []Index) ([]IndexSuggestion, error) {
	var out []IndexSuggestion
	if s.opt.MaxFieldIndexes > 0 {
		n, err := s.Counts(ctx, []uuid.UUID{c.ID})
		if err != nil {
			return nil, err
		}
		if records := n[c.ID]; records >= s.opt.HintRecords {
			rows, err := s.pool.Query(ctx, `SELECT field, sum(queries)::int, max(slowest_ms) FROM collection_slow_queries
WHERE collection_id = $1 AND day > current_date - $2::int GROUP BY field`, c.ID, hintDays)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				sg := IndexSuggestion{Action: "add", Records: records}
				if err := rows.Scan(&sg.Field, &sg.SlowQueries, &sg.SlowestMS); err != nil {
					rows.Close()
					return nil, err
				}
				f, ok := c.Schema.Field(sg.Field)
				if !ok || sg.SlowQueries < s.opt.HintQueries {
					continue
				}
				if kind, _ := indexKind(f); kind == "" {
					continue
				}
				if slices.ContainsFunc(list, func(x Index) bool { return x.Field == sg.Field && x.State != IndexFailed }) {
					continue
				}
				out = append(out, sg)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return nil, err
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SlowQueries != out[j].SlowQueries {
			return out[i].SlowQueries > out[j].SlowQueries
		}
		return out[i].Field < out[j].Field
	})
	for _, x := range list {
		if x.State == IndexReady && x.Uses == 0 && x.ReadyAt != nil && time.Since(*x.ReadyAt) > unusedDays*24*time.Hour {
			out = append(out, IndexSuggestion{Field: x.Field, Action: "remove", UnusedSince: x.ReadyAt})
		}
	}
	return out, nil
}

// PurgeSlowQueries deletes the counts of slow queries that no hint looks at any more.
func (s *Store) PurgeSlowQueries(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM collection_slow_queries WHERE day < current_date - $1::int`, keepSlowDays)
	return tag.RowsAffected(), err
}

// SuggestedFields returns, for each of the collections, the fields where an index would pay off (the
// "add" suggestions of IndexSuggestions), in one statement for a whole list. counts are the numbers of
// records of the collections (Counts). The caller decides whose collections to ask about.
func (s *Store) SuggestedFields(ctx context.Context, cols []Collection, counts map[uuid.UUID]int) (map[uuid.UUID][]string, error) {
	if s.opt.MaxFieldIndexes <= 0 {
		return nil, nil
	}
	byID := map[uuid.UUID]Collection{}
	var ids []uuid.UUID
	for _, c := range cols {
		if counts[c.ID] >= s.opt.HintRecords && !c.Archived {
			byID[c.ID] = c
			ids = append(ids, c.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT q.collection_id, q.field FROM collection_slow_queries q
WHERE q.collection_id = ANY($1) AND q.day > current_date - $2::int
  AND NOT EXISTS (SELECT 1 FROM collection_indexes i WHERE i.collection_id = q.collection_id AND i.field = q.field
                  AND i.state NOT IN ('failed', 'removing'))
GROUP BY q.collection_id, q.field HAVING sum(q.queries) >= $3
ORDER BY q.collection_id, sum(q.queries) DESC, q.field`, ids, hintDays, s.opt.HintQueries)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID][]string{}
	for rows.Next() {
		var (
			id    uuid.UUID
			field string
		)
		if err := rows.Scan(&id, &field); err != nil {
			return nil, err
		}
		f, ok := byID[id].Schema.Field(field)
		if !ok {
			continue
		}
		if kind, _ := indexKind(f); kind != "" {
			out[id] = append(out[id], field)
		}
	}
	return out, rows.Err()
}

// IndexesOn says whether admins may set indexes on fields on this instance.
func (s *Store) IndexesOn() bool { return s.opt.MaxFieldIndexes > 0 }
