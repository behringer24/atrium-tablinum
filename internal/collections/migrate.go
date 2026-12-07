package collections

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/behringer24/atrium-tablinum/internal/docs"
)

// Change is a new schema with the instructions for the records. A change that only widens the schema
// (an optional field more, another choice, a field no longer required, integer to number, texts of
// the descriptions) applies at once. Everything else migrates the records: in one transaction, after a
// dry run, and only when every record still fits afterwards.
type Change struct {
	// Schema is the complete new field catalogue with key and compare fields.
	Schema Schema
	// Renames maps an old field name to its new name; the values move along.
	Renames map[string]string
	// ValueMaps replace values of a field before they are converted, e.g. {"status": {"Aktiv": "active"}};
	// a mapping to null removes the value.
	ValueMaps map[string]map[string]any
	// Defaults are the values of a field for records that have none.
	Defaults map[string]any
	// FromExtra takes the values of a field over from a name in extra, e.g. an unknown import column.
	FromExtra map[string]string
}

// MigrationReport says what a schema change does or did.
type MigrationReport struct {
	// Applied is false for a dry run and for a change that the records stop.
	Applied bool `json:"applied"`
	// Widening is set when the change needs no pass over the records.
	Widening bool     `json:"widening"`
	Version  int      `json:"version"`
	Changes  []string `json:"changes"`
	Objects  int      `json:"objects"`
	// Changed counts the records whose values change.
	Changed   int            `json:"changed"`
	ToExtra   map[string]int `json:"to_extra,omitempty"`
	FromExtra map[string]int `json:"from_extra,omitempty"`
	Defaults  map[string]int `json:"defaults,omitempty"`
	// Blocking lists records that would not fit the new schema (the first ones); the change is applied
	// only when there are none.
	Blocking      []Blocked `json:"blocking,omitempty"`
	BlockingCount int       `json:"blocking_count"`
	UndoUntil     string    `json:"undo_until,omitempty"`
}

// Blocked is a record that stops a schema change.
type Blocked struct {
	ID       string    `json:"id"`
	Problems []Problem `json:"problems"`
}

const maxBlockedListed = 50

// plan checks a change against the old schema and says whether the records need a pass.
func plan(old Schema, ch *Change, allowIBAN bool) (notes []string, pass bool, err error) {
	if err := ch.Schema.Validate(allowIBAN); err != nil {
		return nil, false, err
	}
	nw := ch.Schema
	targets := map[string]bool{}
	for from, to := range ch.Renames {
		if _, ok := old.Field(from); !ok {
			return nil, false, invalid("rename: %q is not a field of the current schema", from)
		}
		if _, ok := nw.Field(to); !ok {
			return nil, false, invalid("rename: %q is not a field of the new schema", to)
		}
		if _, ok := nw.Field(from); ok {
			return nil, false, invalid("rename: %q is still in the new schema", from)
		}
		if targets[to] {
			return nil, false, invalid("rename: two fields are renamed to %q", to)
		}
		targets[to] = true
		notes = append(notes, fmt.Sprintf("rename %s to %s", from, to))
		pass = true
	}
	for name, m := range ch.ValueMaps {
		f, ok := nw.Field(name)
		if !ok {
			return nil, false, invalid("value_maps: %q is not a field of the new schema", name)
		}
		for from, to := range m {
			if to == nil {
				continue
			}
			if _, err := f.Check(to); err != nil {
				if _, err2 := f.Convert(to); err2 != nil {
					return nil, false, invalid("value_maps %s: %q maps to a value that %v", name, from, err)
				}
			}
		}
		notes = append(notes, fmt.Sprintf("map %d values of %s", len(m), name))
		pass = true
	}
	for name, v := range ch.Defaults {
		f, ok := nw.Field(name)
		if !ok {
			return nil, false, invalid("defaults: %q is not a field of the new schema", name)
		}
		val, err := f.Convert(v)
		if err != nil || val == nil {
			return nil, false, invalid("defaults: the value for %s %v", name, errOr(err, "is empty"))
		}
		ch.Defaults[name] = val
		notes = append(notes, fmt.Sprintf("set %s where it has no value", name))
		pass = true
	}
	for name, x := range ch.FromExtra {
		if _, ok := nw.Field(name); !ok || x == "" {
			return nil, false, invalid("from_extra: %q is not a field of the new schema, or the name in extra is empty", name)
		}
		notes = append(notes, fmt.Sprintf("take %s over from %q in extra", name, x))
		pass = true
	}
	if !slices.Equal(old.Key, nw.Key) {
		notes = append(notes, fmt.Sprintf("key %v becomes %v", old.Key, nw.Key))
		pass = true
	}
	if !slices.Equal(old.Compare, nw.Compare) {
		notes = append(notes, fmt.Sprintf("compare fields %v become %v", old.Compare, nw.Compare))
		pass = true
	}
	renamedFrom := map[string]string{}
	for from, to := range ch.Renames {
		renamedFrom[to] = from
	}
	for _, nf := range nw.Fields {
		src := nf.Name
		if r, ok := renamedFrom[nf.Name]; ok {
			src = r
		}
		of, ok := old.Field(src)
		if !ok {
			if nf.Required {
				notes = append(notes, fmt.Sprintf("new required field %s", nf.Name))
				pass = true
			} else {
				notes = append(notes, fmt.Sprintf("new field %s", nf.Name))
			}
			continue
		}
		switch {
		case of.Type != nf.Type && !(of.Type == TypeInteger && nf.Type == TypeNumber):
			notes = append(notes, fmt.Sprintf("%s changes from %s to %s", nf.Name, of.Type, nf.Type))
			pass = true
		case of.Type != nf.Type:
			notes = append(notes, fmt.Sprintf("%s widens from integer to number", nf.Name))
		}
		if nf.Type == TypeChoice && of.Type == TypeChoice {
			for _, c := range of.Choices {
				if !slices.Contains(nf.Choices, c) {
					notes = append(notes, fmt.Sprintf("%s loses the choice %q", nf.Name, c))
					pass = true
				}
			}
		}
		if nf.Required && !of.Required {
			notes = append(notes, fmt.Sprintf("%s becomes required", nf.Name))
			pass = true
		}
		if nf.Type == TypeText && of.Type == TypeText && nf.maxLength() < of.maxLength() {
			notes = append(notes, fmt.Sprintf("%s gets a shorter maximum length", nf.Name))
			pass = true
		}
		if nw.isKey(nf.Name) && !slices.Equal(of.Normalize, nf.Normalize) {
			notes = append(notes, fmt.Sprintf("the key field %s is normalized differently", nf.Name))
			pass = true
		}
		if of.AllowIBAN && !nf.AllowIBAN {
			notes = append(notes, fmt.Sprintf("%s no longer allows IBANs", nf.Name))
			pass = true
		}
	}
	for _, of := range old.Fields {
		if _, ok := nw.Field(of.Name); ok {
			continue
		}
		if _, ok := ch.Renames[of.Name]; ok {
			continue
		}
		notes = append(notes, fmt.Sprintf("remove %s (its values move to extra)", of.Name))
		pass = true
	}
	if len(notes) == 0 {
		notes = append(notes, "descriptions and import hints only")
	}
	return notes, pass, nil
}

func errOr(err error, s string) string {
	if err != nil {
		return err.Error()
	}
	return s
}

type migStats struct {
	toExtra, fromExtra, defaults map[string]int
}

// migrateRecord computes a record under the new schema.
func migrateRecord(old Schema, ch Change, renamedFrom map[string]string, data map[string]any, extra map[string]ExtraValue, st *migStats) (map[string]any, map[string]ExtraValue) {
	nw := ch.Schema
	d2, e2 := map[string]any{}, cloneExtra(extra)
	for _, nf := range nw.Fields {
		src := nf.Name
		if r, ok := renamedFrom[nf.Name]; ok {
			src = r
		}
		var (
			v       any
			has     bool
			fromKey string
		)
		if _, ok := old.Field(src); ok {
			v, has = data[src]
		}
		if !has {
			if x := ch.FromExtra[nf.Name]; x != "" {
				if ev, ok := e2[x]; ok {
					v, has, fromKey = ev.Value, true, x
				}
			}
		}
		if has {
			if m := ch.ValueMaps[nf.Name]; m != nil {
				if mapped, ok := m[keyText(v)]; ok {
					v = mapped
				}
			}
		}
		if has && v != nil {
			val, err := nf.Check(v)
			if err != nil {
				val, err = nf.Convert(v)
			}
			switch {
			case err != nil:
				if fromKey == "" { // a value from extra simply stays there
					e2[nf.Name] = ExtraValue{Value: v, Reason: "could not be converted to " + nf.Type + ": " + err.Error()}
					st.toExtra[nf.Name]++
				}
			case val != nil:
				d2[nf.Name] = val
				if fromKey != "" {
					delete(e2, fromKey)
					st.fromExtra[nf.Name]++
				}
				if fromKey != nf.Name {
					delete(e2, nf.Name)
				}
			}
		}
		if _, ok := d2[nf.Name]; !ok {
			if dv, ok := ch.Defaults[nf.Name]; ok {
				d2[nf.Name] = dv
				st.defaults[nf.Name]++
			}
		}
	}
	for _, of := range old.Fields {
		if _, ok := nw.Field(of.Name); ok {
			continue
		}
		if _, ok := ch.Renames[of.Name]; ok {
			continue
		}
		if v, ok := data[of.Name]; ok {
			e2[of.Name] = ExtraValue{Value: v, Reason: reasonRemoved}
			st.toExtra[of.Name]++
		}
	}
	return d2, e2
}

// ChangeSchema applies a schema change, or with dryRun only reports what it would do. expected is the
// schema version the caller read (0 = not checked).
func (s *Store) ChangeSchema(ctx context.Context, a docs.Actor, id uuid.UUID, ch Change, expected int, dryRun bool) (MigrationReport, error) {
	c, err := s.Get(ctx, a, id)
	if err != nil {
		return MigrationReport{}, err
	}
	if !CanManage(a, c) {
		return MigrationReport{}, ErrForbidden
	}
	if c.Archived {
		return MigrationReport{}, invalid("the collection is archived; restore it first")
	}
	notes, pass, err := plan(c.Schema, &ch, s.opt.AllowIBANFields)
	if err != nil {
		return MigrationReport{}, err
	}
	next := c
	next.Schema = ch.Schema
	text, err := s.docs.PrepareCollectionText(ctx, next.Name, describeText(next))
	if err != nil {
		return MigrationReport{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return MigrationReport{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout = '30min'`); err != nil {
		return MigrationReport{}, err
	}
	// FOR UPDATE: writes (FOR SHARE) wait until the change is committed.
	c, err = s.load(ctx, tx, id, " FOR UPDATE OF c")
	if err != nil {
		return MigrationReport{}, err
	}
	if expected > 0 && expected != c.Version {
		return MigrationReport{}, errors.Join(ErrConflict, fmt.Errorf("the schema is at version %d, not %d: load it again (describe_collection)", c.Version, expected))
	}
	indexes, err := loadIndexes(ctx, tx, c.ID, true, false)
	if err != nil {
		return MigrationReport{}, err
	}
	indexChanges, indexNotes, err := planIndexes(indexes, ch.Schema, ch.Renames)
	if err != nil {
		return MigrationReport{}, err
	}
	rep := MigrationReport{Widening: !pass, Version: c.Version, Changes: append(notes, indexNotes...)}
	if pass {
		if err := s.migrate(ctx, tx, c, ch, &rep, dryRun); err != nil {
			return MigrationReport{}, err
		}
	} else if err := tx.QueryRow(ctx, `SELECT count(*) FROM collection_objects WHERE collection_id = $1`, c.ID).Scan(&rep.Objects); err != nil {
		return MigrationReport{}, err
	}
	if dryRun || rep.BlockingCount > 0 {
		return rep, nil
	}
	rep.Version = c.Version + 1
	if err := writeSchemaVersion(ctx, tx, c.ID, rep.Version, ch.Schema, a.User.ID); err != nil {
		return MigrationReport{}, err
	}
	fields, err := json.Marshal(ch.Schema.Fields)
	if err != nil {
		return MigrationReport{}, err
	}
	migrated := "NULL" // a change that touches no record ends the undo of an earlier migration
	if pass {
		migrated = "now()"
	}
	if _, err := tx.Exec(ctx, `UPDATE collections SET fields = $2, key_fields = $3, compare_fields = $4, schema_version = $5,
  migrated_at = `+migrated+`, updated_by = $6, updated_at = now() WHERE space_id = $1`,
		c.ID, fields, nonNilStr(ch.Schema.Key), nonNilStr(ch.Schema.Compare), rep.Version, a.User.ID); err != nil {
		return MigrationReport{}, err
	}
	if !pass {
		// Only the last schema change can be undone; a widening one has nothing to undo and ends the
		// undo of an earlier migration.
		if _, err := tx.Exec(ctx, `DELETE FROM collection_backups WHERE collection_id = $1`, c.ID); err != nil {
			return MigrationReport{}, err
		}
	}
	if err := applyIndexChanges(ctx, tx, c.ID, indexChanges, a.User.ID); err != nil {
		return MigrationReport{}, err
	}
	next = c
	next.Schema = ch.Schema
	if err := s.putDoc(ctx, tx, a, &next, text); err != nil {
		return MigrationReport{}, err
	}
	if err := s.record(ctx, tx, a, c, "collection_schema", map[string]any{"collection": c.Slug, "version": rep.Version,
		"widening": rep.Widening, "changed": rep.Changed}); err != nil {
		return MigrationReport{}, err
	}
	if err := foldCounts(ctx, tx, c.ID); err != nil {
		return MigrationReport{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return MigrationReport{}, uniqueConflict(err)
	}
	rep.Applied = true
	if pass && s.opt.UndoDays > 0 {
		rep.UndoUntil = time.Now().AddDate(0, 0, s.opt.UndoDays).UTC().Format(time.RFC3339)
	}
	return rep, nil
}

// migrate passes over all records, checks them and, unless dryRun or a record does not fit, writes them
// with a backup of their state before.
func (s *Store) migrate(ctx context.Context, tx pgx.Tx, c Collection, ch Change, rep *MigrationReport, dryRun bool) error {
	st := migStats{toExtra: map[string]int{}, fromExtra: map[string]int{}, defaults: map[string]int{}}
	renamedFrom := map[string]string{}
	for from, to := range ch.Renames {
		renamedFrom[to] = from
	}
	keyChanged := !slices.Equal(c.Schema.Key, ch.Schema.Key)
	for _, k := range ch.Schema.Key {
		nf, _ := ch.Schema.Field(k)
		src := k
		if r, ok := renamedFrom[k]; ok {
			src = r
		}
		if of, ok := c.Schema.Field(src); !ok || !slices.Equal(of.Normalize, nf.Normalize) {
			keyChanged = true
		}
	}
	keys := map[string]string{}
	type upd struct {
		id                 uuid.UUID
		data, extra        string
		key, match         *string
		changedDataOrExtra bool
	}
	var batch []upd
	flush := func() error {
		if dryRun || rep.BlockingCount > 0 || len(batch) == 0 {
			batch = batch[:0]
			return nil
		}
		ids := make([]uuid.UUID, len(batch))
		ds, es := make([]string, len(batch)), make([]string, len(batch))
		ks, ms := make([]*string, len(batch)), make([]*string, len(batch))
		bump := make([]bool, len(batch))
		for i, u := range batch {
			ids[i], ds[i], es[i], ks[i], ms[i], bump[i] = u.id, u.data, u.extra, u.key, u.match, u.changedDataOrExtra
		}
		_, err := tx.Exec(ctx, `
UPDATE collection_objects o SET data = u.data::jsonb, extra = u.extra::jsonb, key = u.key, match = u.match,
  revision = o.revision + CASE WHEN u.bump THEN 1 ELSE 0 END, updated_at = CASE WHEN u.bump THEN now() ELSE o.updated_at END
FROM unnest($2::uuid[], $3::text[], $4::text[], $5::text[], $6::text[], $7::bool[]) AS u(id, data, extra, key, match, bump)
WHERE o.id = u.id AND o.collection_id = $1`, c.ID, ids, ds, es, ks, ms, bump)
		batch = batch[:0]
		return err
	}
	if !dryRun {
		if _, err := tx.Exec(ctx, `DELETE FROM collection_backups WHERE collection_id = $1`, c.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO collection_backups (collection_id, schema_version, object_id, data, extra, key, match, revision)
SELECT collection_id, $2, id, data, extra, key, match, revision FROM collection_objects WHERE collection_id = $1`, c.ID, c.Version); err != nil {
			return err
		}
		if keyChanged {
			// The keys are set anew below; clearing them first keeps the unique index from tripping over
			// a key that moves from one record to another.
			if _, err := tx.Exec(ctx, `UPDATE collection_objects SET key = NULL WHERE collection_id = $1`, c.ID); err != nil {
				return err
			}
		}
	}
	last := uuid.Nil
	for {
		rows, err := tx.Query(ctx, `SELECT id, data, extra, key, match FROM collection_objects WHERE collection_id = $1 AND id > $2 ORDER BY id LIMIT 1000`, c.ID, last)
		if err != nil {
			return err
		}
		type rec struct {
			id          uuid.UUID
			data, extra []byte
			key, match  *string
		}
		var recs []rec
		for rows.Next() {
			var r rec
			if err := rows.Scan(&r.id, &r.data, &r.extra, &r.key, &r.match); err != nil {
				rows.Close()
				return err
			}
			recs = append(recs, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(recs) == 0 {
			break
		}
		for _, r := range recs {
			last = r.id
			rep.Objects++
			data, err := decodeData(r.data)
			if err != nil {
				return err
			}
			extra, err := decodeExtra(r.extra)
			if err != nil {
				return err
			}
			d2, e2 := migrateRecord(c.Schema, ch, renamedFrom, data, extra, &st)
			problems := ch.Schema.complete(d2, e2, s.opt.AllowIBANFields)
			var key *string
			if len(ch.Schema.Key) > 0 {
				k, _, err := ch.Schema.KeyOf(d2)
				if err != nil {
					problems = append(problems, Problem{"", err.Error()})
				} else if other, dup := keys[k]; dup {
					problems = append(problems, Problem{"", "has the same key as record " + other})
				} else {
					keys[k] = r.id.String()
					key = &k
				}
			}
			if len(problems) > 0 {
				rep.BlockingCount++
				if len(rep.Blocking) < maxBlockedListed {
					rep.Blocking = append(rep.Blocking, Blocked{ID: r.id.String(), Problems: problems})
				}
				continue
			}
			var match *string
			if m := ch.Schema.MatchOf(d2); m != "" {
				match = &m
			}
			changed := !sameJSON(d2, data) || !sameJSON(e2, extra)
			if changed {
				rep.Changed++
			}
			if changed || keyChanged || !equalPtr(match, r.match) || !equalPtr(key, r.key) {
				batch = append(batch, upd{r.id, mustJSON(d2), mustJSON(e2), key, match, changed})
			}
		}
		if len(batch) >= 1000 {
			if err := flush(); err != nil {
				return uniqueConflict(err)
			}
		}
	}
	if err := flush(); err != nil {
		return uniqueConflict(err)
	}
	rep.ToExtra, rep.FromExtra, rep.Defaults = nilIfEmpty(st.toExtra), nilIfEmpty(st.fromExtra), nilIfEmpty(st.defaults)
	if !dryRun && rep.BlockingCount == 0 && s.opt.UndoDays == 0 {
		_, err := tx.Exec(ctx, `DELETE FROM collection_backups WHERE collection_id = $1`, c.ID)
		return err
	}
	return nil
}

func equalPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func nilIfEmpty(m map[string]int) map[string]int {
	if len(m) == 0 {
		return nil
	}
	return m
}

// Undo restores the records and the schema from before the last migration, if nothing changed since.
func (s *Store) Undo(ctx context.Context, a docs.Actor, id uuid.UUID) (MigrationReport, error) {
	c, err := s.Get(ctx, a, id)
	if err != nil {
		return MigrationReport{}, err
	}
	if !CanManage(a, c) {
		return MigrationReport{}, ErrForbidden
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return MigrationReport{}, err
	}
	defer tx.Rollback(ctx)
	c, err = s.load(ctx, tx, id, " FOR UPDATE OF c")
	if err != nil {
		return MigrationReport{}, err
	}
	var backups, changed, objects int
	if err := tx.QueryRow(ctx, `
SELECT (SELECT count(*) FROM collection_backups WHERE collection_id = $1 AND schema_version = $2),
       (SELECT count(*) FROM collection_objects o JOIN collections c ON c.space_id = o.collection_id
         WHERE o.collection_id = $1 AND (o.updated_at > c.migrated_at OR o.created_at > c.migrated_at)),
       (SELECT count(*) FROM collection_objects WHERE collection_id = $1)`, c.ID, c.Version-1).Scan(&backups, &changed, &objects); err != nil {
		return MigrationReport{}, err
	}
	if c.MigratedAt == nil || backups == 0 && objects > 0 {
		return MigrationReport{}, invalid("there is no migration to undo: only the last schema change that touched the records can be undone, while it is kept (collections.undo_days) and no other schema change followed")
	}
	if changed > 0 || backups != objects {
		return MigrationReport{}, invalid("records were added, changed or deleted since the migration, so it cannot be undone; change the schema again instead")
	}
	var (
		fields []byte
		prev   Schema
	)
	if err := tx.QueryRow(ctx, `SELECT fields, key_fields, compare_fields FROM collection_schemas WHERE collection_id = $1 AND version = $2`,
		c.ID, c.Version-1).Scan(&fields, &prev.Key, &prev.Compare); err != nil {
		return MigrationReport{}, err
	}
	if err := json.Unmarshal(fields, &prev.Fields); err != nil {
		return MigrationReport{}, err
	}
	_ = prev.Validate(true) // normalizes; a stored schema was valid when it was written
	indexes, err := loadIndexes(ctx, tx, c.ID, true, false)
	if err != nil {
		return MigrationReport{}, err
	}
	indexChanges, indexNotes, err := planIndexes(indexes, prev, nil)
	if err != nil {
		return MigrationReport{}, err
	}
	next := c
	next.Schema = prev
	text, err := s.docs.PrepareCollectionText(ctx, next.Name, describeText(next))
	if err != nil {
		return MigrationReport{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE collection_objects SET key = NULL WHERE collection_id = $1`, c.ID); err != nil {
		return MigrationReport{}, err
	}
	if _, err := tx.Exec(ctx, `
UPDATE collection_objects o SET data = b.data, extra = b.extra, key = b.key, match = b.match, revision = o.revision + 1, updated_at = now(), updated_by = $3
FROM collection_backups b WHERE b.collection_id = $1 AND b.schema_version = $2 AND b.object_id = o.id`, c.ID, c.Version-1, a.User.ID); err != nil {
		return MigrationReport{}, err
	}
	rep := MigrationReport{Applied: true, Version: c.Version + 1, Objects: objects, Changed: objects,
		Changes: append([]string{fmt.Sprintf("back to the schema of version %d", c.Version-1)}, indexNotes...)}
	if err := writeSchemaVersion(ctx, tx, c.ID, rep.Version, prev, a.User.ID); err != nil {
		return MigrationReport{}, err
	}
	if err := applyIndexChanges(ctx, tx, c.ID, indexChanges, a.User.ID); err != nil {
		return MigrationReport{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE collections SET fields = $2, key_fields = $3, compare_fields = $4, schema_version = $5,
  migrated_at = NULL, updated_by = $6, updated_at = now() WHERE space_id = $1`,
		c.ID, fields, nonNilStr(prev.Key), nonNilStr(prev.Compare), rep.Version, a.User.ID); err != nil {
		return MigrationReport{}, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM collection_backups WHERE collection_id = $1`, c.ID); err != nil {
		return MigrationReport{}, err
	}
	if err := s.putDoc(ctx, tx, a, &next, text); err != nil {
		return MigrationReport{}, err
	}
	if err := s.record(ctx, tx, a, c, "collection_undo", map[string]any{"collection": c.Slug, "version": rep.Version}); err != nil {
		return MigrationReport{}, err
	}
	if err := foldCounts(ctx, tx, c.ID); err != nil {
		return MigrationReport{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return MigrationReport{}, uniqueConflict(err)
	}
	return rep, nil
}

// PurgeBackups deletes the states kept for undoing migrations once they are older than the configured days.
func (s *Store) PurgeBackups(ctx context.Context) (int64, error) {
	if s.opt.UndoDays <= 0 {
		return 0, nil
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM collection_backups WHERE created_at < now() - make_interval(days => $1)`, s.opt.UndoDays)
	return tag.RowsAffected(), err
}
