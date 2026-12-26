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

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/docs"
)

// Write modes.
const (
	ModeInsert = "insert" // new records only; a record whose key exists is refused
	ModeUpsert = "upsert" // a record whose key exists is changed, others are added
)

// MaxWriteItems is the most records one write_objects call takes; larger sets go through an import.
const MaxWriteItems = 1000

// Item is one record to write.
type Item struct {
	// ID changes or deletes this record; without it the record is new or found by its key.
	ID *uuid.UUID
	// Data are the values to set; a nil value removes a field. When a record is changed, fields that
	// are not given keep their value; a list is replaced as a whole.
	Data map[string]any
	// Revision is the revision the caller read. It is required to change a record by its ID and checked
	// whenever it is given, so that nobody overwrites a change they have not seen.
	Revision int
	Delete   bool
	// Line is the line of an import, for the report.
	Line int
}

// WriteParams describe a write.
type WriteParams struct {
	Items []Item
	// Mode is insert or upsert; empty means upsert when the collection has a key, else insert.
	Mode string
	// Lenient keeps unknown fields and values that do not fit in extra instead of refusing the record.
	Lenient bool
	// DryRun checks everything and writes nothing.
	DryRun bool
	// Force writes records although likely duplicates exist (collections without a key).
	Force bool
	// SkipInvalid writes the records that are fine and reports the others; otherwise one refused record
	// stops the whole write.
	SkipInvalid bool
}

// ItemResult reports one record.
type ItemResult struct {
	Index      int       `json:"index"`
	Line       int       `json:"line,omitempty"`
	ID         string    `json:"id,omitempty"`
	Action     string    `json:"action"` // created, updated, unchanged, deleted, refused, duplicate
	Revision   int       `json:"revision,omitempty"`
	Problems   []Problem `json:"problems,omitempty"`
	Parked     []Problem `json:"parked,omitempty"`
	Duplicates []string  `json:"duplicates,omitempty"`
}

// Item actions.
const (
	ActCreated   = "created"
	ActUpdated   = "updated"
	ActUnchanged = "unchanged"
	ActDeleted   = "deleted"
	ActRefused   = "refused"
	ActDuplicate = "duplicate"
)

// WriteResult sums up a write.
type WriteResult struct {
	Written    bool `json:"written"`
	Created    int  `json:"created"`
	Updated    int  `json:"updated"`
	Unchanged  int  `json:"unchanged"`
	Deleted    int  `json:"deleted"`
	Refused    int  `json:"refused"`
	Duplicates int  `json:"duplicates"`
	// Parked counts the values kept in extra because they did not fit.
	Parked int `json:"parked"`
	// Items lists the records with something to report (all of them for small writes).
	Items []ItemResult `json:"items,omitempty"`
	// ItemsCut is set when more records had something to report than are listed.
	ItemsCut bool `json:"items_cut,omitempty"`
}

// maxItemResults is the most item results a report lists.
const maxItemResults = 200

type stored struct {
	ID       uuid.UUID
	Data     map[string]any
	Extra    map[string]ExtraValue
	Key      *string
	Match    *string
	Revision int
}

type cand struct {
	idx      int
	item     Item
	existing *stored
	data     map[string]any
	extra    map[string]ExtraValue
	key      *string
	match    *string
	action   string
	problems []Problem
	parked   []Problem
	dups     []string
	newID    uuid.UUID
}

// writer applies items in chunks inside one transaction.
type writer struct {
	s    *Store
	c    Collection
	a    docs.Actor
	p    WriteParams
	tx   pgx.Tx
	mode string
	// dupKeys are keys that appear more than once in an import; such records are refused.
	dupKeys   map[string]bool
	seenKeys  map[string]bool
	seenMatch map[string]string // match -> id of the record of this write that has it
	res       WriteResult
	reported  int
	objects   int
	bytes     int64
	verbose   bool
}

func (s *Store) newWriter(c Collection, a docs.Actor, p WriteParams, tx pgx.Tx) (*writer, error) {
	mode := p.Mode
	if mode == "" {
		mode = ModeInsert
		if len(c.Schema.Key) > 0 {
			mode = ModeUpsert
		}
	}
	if mode != ModeInsert && mode != ModeUpsert {
		return nil, invalid("mode must be insert or upsert")
	}
	if mode == ModeUpsert && len(c.Schema.Key) == 0 {
		return nil, invalid("upsert needs a key: this collection has none, so records are only added (mode insert) or changed by their id")
	}
	return &writer{s: s, c: c, a: a, p: p, tx: tx, mode: mode, seenKeys: map[string]bool{}, seenMatch: map[string]string{}}, nil
}

// writable loads the collection for a write and checks the caller's role.
func (s *Store) writable(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, a docs.Actor, id uuid.UUID, lock string) (Collection, error) {
	c, err := s.load(ctx, q, id, lock)
	if err != nil {
		return Collection{}, err
	}
	if c.Archived || !a.Roles.Can(c.ID, authz.Reader) {
		return Collection{}, ErrNotFound
	}
	if c.Supplied() {
		// The records come from a source: its supplier alone writes them, admins included. The supplier
		// needs the role of an author; being named by those who manage the collection stands in for
		// admins_only, which a service account could never meet.
		if *c.Supplier != a.User.ID {
			return Collection{}, errors.Join(ErrForbidden, errSupplied(c))
		}
		if !a.Roles.Can(c.ID, authz.Author) {
			return Collection{}, ErrForbidden
		}
		return c, nil
	}
	if !a.Roles.Can(c.ID, c.WriteRole()) {
		if c.AdminsOnly {
			return Collection{}, errors.Join(ErrForbidden, errors.New("only admins write the records of this collection"))
		}
		return Collection{}, ErrForbidden
	}
	return c, nil
}

// Write adds, changes and deletes records of a collection in one transaction.
func (s *Store) Write(ctx context.Context, a docs.Actor, id uuid.UUID, p WriteParams) (WriteResult, error) {
	if len(p.Items) == 0 {
		return WriteResult{}, invalid("no records given")
	}
	if len(p.Items) > MaxWriteItems {
		return WriteResult{}, invalid("at most %d records per call; use import_objects for more", MaxWriteItems)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return WriteResult{}, err
	}
	defer tx.Rollback(ctx)
	// FOR SHARE: writes run side by side, a schema change (FOR UPDATE) waits for them and they for it.
	c, err := s.writable(ctx, tx, a, id, " FOR SHARE OF c")
	if err != nil {
		return WriteResult{}, err
	}
	w, err := s.newWriter(c, a, p, tx)
	if err != nil {
		return WriteResult{}, err
	}
	w.verbose = len(p.Items) <= 50
	if err := w.chunk(ctx, p.Items, 0); err != nil {
		return WriteResult{}, err
	}
	return w.finish(ctx, "write_objects", nil)
}

// finish commits the write when it may, and records it.
func (w *writer) finish(ctx context.Context, action string, details map[string]any) (WriteResult, error) {
	blocked := w.res.Refused+w.res.Duplicates > 0 && !w.p.SkipInvalid
	if w.p.DryRun || blocked {
		w.res.Written = false
		return w.res, nil // the deferred rollback undoes what the chunks wrote
	}
	if details == nil {
		details = map[string]any{}
	}
	details["collection"] = w.c.Slug
	for k, v := range map[string]int{"created": w.res.Created, "updated": w.res.Updated, "deleted": w.res.Deleted,
		"unchanged": w.res.Unchanged, "refused": w.res.Refused + w.res.Duplicates, "parked": w.res.Parked} {
		if v > 0 {
			details[k] = v
		}
	}
	if err := w.s.record(ctx, w.tx, w.a, w.c, action, details); err != nil {
		return WriteResult{}, err
	}
	if err := foldCounts(ctx, w.tx, w.c.ID); err != nil {
		return WriteResult{}, err
	}
	if err := w.tx.Commit(ctx); err != nil {
		if isUnique(err) {
			return WriteResult{}, errors.Join(ErrConflict, errors.New("another write added a record with the same key at the same time; nothing was saved, please try again"))
		}
		return WriteResult{}, err
	}
	w.res.Written = true
	return w.res, nil
}

const objectColumns = `id, data, extra, key, match, revision`

// stored reads and locks the records with these ids and keys. The keys are looked up one by one (LATERAL with LIMIT),
// in a fixed order: while a large run fills a collection in one transaction, PostgreSQL has no statistics about its
// records, and would rather read all of them for every batch.
func (w *writer) stored(ctx context.Context, ids []uuid.UUID, keys []string) (map[uuid.UUID]*stored, map[string]*stored, error) {
	byID, byKey := map[uuid.UUID]*stored{}, map[string]*stored{}
	if len(ids) > 0 {
		rows, err := w.tx.Query(ctx, `SELECT `+objectColumns+` FROM collection_objects WHERE collection_id = $1 AND id = ANY($2::uuid[]) ORDER BY id FOR UPDATE`, w.c.ID, ids)
		if err != nil {
			return nil, nil, err
		}
		if byID, byKey, err = scanStored(rows); err != nil {
			return nil, nil, err
		}
	}
	if len(keys) == 0 {
		return byID, byKey, nil
	}
	keys = slices.Clone(keys)
	slices.Sort(keys)
	rows, err := w.tx.Query(ctx, `SELECT o.* FROM unnest($2::text[]) k CROSS JOIN LATERAL
  (SELECT `+objectColumns+` FROM collection_objects WHERE collection_id = $1 AND key = k LIMIT 1 FOR UPDATE) o`, w.c.ID, slices.Compact(keys))
	if err != nil {
		return nil, nil, err
	}
	_, more, err := scanStored(rows)
	if err != nil {
		return nil, nil, err
	}
	for key, st := range more {
		if known, ok := byID[st.ID]; ok {
			st = known // one record found both ways stays one
		}
		byID[st.ID], byKey[key] = st, st
	}
	return byID, byKey, nil
}

func scanStored(rows pgx.Rows) (map[uuid.UUID]*stored, map[string]*stored, error) {
	byID, byKey := map[uuid.UUID]*stored{}, map[string]*stored{}
	defer rows.Close()
	for rows.Next() {
		var (
			o           stored
			data, extra []byte
		)
		if err := rows.Scan(&o.ID, &data, &extra, &o.Key, &o.Match, &o.Revision); err != nil {
			return nil, nil, err
		}
		var err error
		if o.Data, err = decodeData(data); err != nil {
			return nil, nil, err
		}
		if o.Extra, err = decodeExtra(extra); err != nil {
			return nil, nil, err
		}
		byID[o.ID] = &o
		if o.Key != nil {
			byKey[*o.Key] = &o
		}
	}
	return byID, byKey, rows.Err()
}

// chunk decides and writes a slice of items; base is the index of its first item.
func (w *writer) chunk(ctx context.Context, items []Item, base int) error {
	sc := w.c.Schema
	cands := make([]*cand, len(items))
	var ids []uuid.UUID
	var keys []string
	for i, it := range items {
		cd := &cand{idx: base + i, item: it}
		cands[i] = cd
		if it.ID != nil {
			ids = append(ids, *it.ID)
			continue
		}
		// A new record or one found by its key: read the given values first, to know the key.
		cd.data, cd.extra = map[string]any{}, map[string]ExtraValue{}
		cd.problems, cd.parked = sc.applyPatch(cd.data, cd.extra, it.Data, patchOpts{lenient: w.p.Lenient})
		if len(sc.Key) > 0 {
			if k, _, err := sc.KeyOf(cd.data); err != nil {
				cd.problems = append(cd.problems, Problem{"", err.Error()})
			} else {
				cd.key = &k
				keys = append(keys, k)
			}
		} else if it.Delete {
			cd.problems = append(cd.problems, Problem{"", "a record of a collection without a key is deleted by its id"})
		}
	}
	byID, byKey, err := w.stored(ctx, ids, keys)
	if err != nil {
		return err
	}
	var matches []string
	for _, cd := range cands {
		w.decide(cd, byID, byKey)
		if cd.action == ActCreated && cd.match != nil && !w.p.Force {
			matches = append(matches, *cd.match)
		}
	}
	// A changed key must not be taken by another record; likely duplicates are pointed out.
	var changedKeys []string
	for _, cd := range cands {
		if cd.action == ActUpdated && cd.key != nil && (cd.existing.Key == nil || *cd.existing.Key != *cd.key) {
			changedKeys = append(changedKeys, *cd.key)
		}
	}
	if len(changedKeys) > 0 || len(matches) > 0 {
		taken := map[string]string{}
		dupOf := map[string][]string{}
		// value by value, for the same reason as in stored
		rows, err := w.tx.Query(ctx, `SELECT o.id, o.key, o.match FROM unnest($2::text[]) k CROSS JOIN LATERAL
  (SELECT id, key, match FROM collection_objects WHERE collection_id = $1 AND key = k OFFSET 0) o
UNION SELECT o.id, o.key, o.match FROM unnest($3::text[]) m CROSS JOIN LATERAL
  (SELECT id, key, match FROM collection_objects WHERE collection_id = $1 AND match = m OFFSET 0) o`, w.c.ID, nonNilStr(changedKeys), nonNilStr(matches))
		if err != nil {
			return err
		}
		for rows.Next() {
			var (
				oid        uuid.UUID
				key, match *string
			)
			if err := rows.Scan(&oid, &key, &match); err != nil {
				rows.Close()
				return err
			}
			if key != nil {
				taken[*key] = oid.String()
			}
			if match != nil {
				dupOf[*match] = append(dupOf[*match], oid.String())
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, cd := range cands {
			if cd.action == ActUpdated && cd.key != nil {
				if other, ok := taken[*cd.key]; ok && other != cd.existing.ID.String() {
					cd.refuse(Problem{"", "another record (" + other + ") already has this key"})
				}
			}
			if cd.action == ActCreated && cd.match != nil {
				if d := dupOf[*cd.match]; len(d) > 0 {
					cd.action, cd.dups = ActDuplicate, d
				}
			}
		}
	}
	// Keys and likely duplicates inside this write.
	for _, cd := range cands {
		if cd.key != nil && (cd.action == ActCreated || cd.action == ActUpdated) {
			if w.dupKeys[*cd.key] || w.seenKeys[*cd.key] {
				cd.refuse(Problem{"", "the key appears more than once in this write"})
			} else {
				w.seenKeys[*cd.key] = true
			}
		}
		if cd.action == ActCreated && cd.match != nil && !w.p.Force {
			if other, ok := w.seenMatch[*cd.match]; ok {
				cd.action, cd.dups = ActDuplicate, append(cd.dups, other)
			} else {
				w.seenMatch[*cd.match] = cd.newID.String()
			}
		}
	}
	return w.apply(ctx, cands)
}

func (cd *cand) refuse(p ...Problem) {
	cd.action = ActRefused
	cd.problems = append(cd.problems, p...)
}

// decide works out what happens to one item.
func (w *writer) decide(cd *cand, byID map[uuid.UUID]*stored, byKey map[string]*stored) {
	sc := w.c.Schema
	it := cd.item
	if it.ID != nil {
		cd.existing = byID[*it.ID]
		if cd.existing == nil {
			cd.refuse(Problem{"", "no record with this id in the collection"})
			return
		}
	} else if len(cd.problems) > 0 {
		cd.action = ActRefused
		return
	} else if cd.key != nil {
		cd.existing = byKey[*cd.key]
	}
	if it.Delete {
		switch {
		case cd.existing == nil:
			cd.refuse(Problem{"", "no record with this key in the collection"})
		case it.Revision > 0 && it.Revision != cd.existing.Revision:
			cd.refuse(Problem{"", fmt.Sprintf("the record is at revision %d, not %d: somebody changed it, load it again", cd.existing.Revision, it.Revision)})
		default:
			cd.action = ActDeleted
		}
		return
	}
	if cd.existing != nil {
		if it.ID != nil && it.Revision == 0 {
			cd.refuse(Problem{"", "give the revision you read (query_objects shows it) to change a record by its id"})
			return
		}
		if it.Revision > 0 && it.Revision != cd.existing.Revision {
			cd.refuse(Problem{"", fmt.Sprintf("the record is at revision %d, not %d: somebody changed it, load it again", cd.existing.Revision, it.Revision)})
			return
		}
		if it.ID == nil && w.mode == ModeInsert {
			cd.refuse(Problem{"", "a record with this key exists (" + cd.existing.ID.String() + "); use mode upsert to change it"})
			return
		}
		cd.data, cd.extra = cloneData(cd.existing.Data), cloneExtra(cd.existing.Extra)
		cd.problems, cd.parked = sc.applyPatch(cd.data, cd.extra, it.Data, patchOpts{lenient: w.p.Lenient})
		if len(cd.problems) > 0 {
			cd.action = ActRefused
			return
		}
		cd.action = ActUpdated
	} else {
		cd.action = ActCreated
		cd.newID = uuid.New()
	}
	if ps := sc.complete(cd.data, cd.extra, w.s.opt.AllowIBANFields); len(ps) > 0 {
		cd.refuse(ps...)
		return
	}
	if len(sc.Key) > 0 {
		k, _, err := sc.KeyOf(cd.data)
		if err != nil {
			cd.refuse(Problem{"", err.Error()})
			return
		}
		cd.key = &k
	} else {
		cd.key = nil
	}
	if m := sc.MatchOf(cd.data); m != "" {
		cd.match = &m
	}
	if cd.action == ActUpdated && sameJSON(cd.data, cd.existing.Data) && sameJSON(cd.extra, cd.existing.Extra) {
		cd.action = ActUnchanged
	}
}

// apply counts the decisions and writes what is to be written.
func (w *writer) apply(ctx context.Context, cands []*cand) error {
	var (
		insID, updID                       []uuid.UUID
		insData, insExtra, updData, updExt []string
		insKey, insMatch, updKey, updMatch []*string
		delID                              []uuid.UUID
		addObjects                         int
		addBytes                           int64
	)
	for _, cd := range cands {
		r := ItemResult{Index: cd.idx, Line: cd.item.Line, Action: cd.action, Problems: cd.problems, Parked: cd.parked, Duplicates: cd.dups}
		switch cd.action {
		case ActCreated:
			w.res.Created++
			r.ID, r.Revision = cd.newID.String(), 1
			d, e := mustJSON(cd.data), mustJSON(cd.extra)
			insID, insData, insExtra, insKey, insMatch = append(insID, cd.newID), append(insData, d), append(insExtra, e), append(insKey, cd.key), append(insMatch, cd.match)
			addObjects++
			addBytes += int64(len(d) + len(e))
		case ActUpdated:
			w.res.Updated++
			r.ID, r.Revision = cd.existing.ID.String(), cd.existing.Revision+1
			d, e := mustJSON(cd.data), mustJSON(cd.extra)
			updID, updData, updExt, updKey, updMatch = append(updID, cd.existing.ID), append(updData, d), append(updExt, e), append(updKey, cd.key), append(updMatch, cd.match)
			addBytes += int64(len(d)+len(e)) - int64(encodedSize(cd.existing.Data)+encodedSize(cd.existing.Extra))
		case ActUnchanged:
			w.res.Unchanged++
			r.ID, r.Revision = cd.existing.ID.String(), cd.existing.Revision
		case ActDeleted:
			w.res.Deleted++
			r.ID = cd.existing.ID.String()
			delID = append(delID, cd.existing.ID)
			addObjects--
		case ActRefused:
			w.res.Refused++
		case ActDuplicate:
			w.res.Duplicates++
		}
		if cd.action != ActRefused {
			w.res.Parked += len(cd.parked)
		}
		if w.verbose || cd.action == ActRefused || cd.action == ActDuplicate || len(cd.parked) > 0 {
			if w.reported < maxItemResults {
				w.res.Items = append(w.res.Items, r)
				w.reported++
			} else {
				w.res.ItemsCut = true
			}
		}
	}
	if w.p.DryRun {
		return nil
	}
	w.objects += addObjects
	w.bytes += addBytes
	if err := w.s.checkObjectQuota(ctx, w.tx, w.c, addObjects, addBytes); err != nil {
		return err
	}
	uid := w.a.User.ID
	if len(insID) > 0 {
		if _, err := w.tx.Exec(ctx, `
INSERT INTO collection_objects (id, collection_id, data, extra, key, match, created_by, updated_by)
SELECT u.id, $1, u.data::jsonb, u.extra::jsonb, u.key, u.match, $2, $2
FROM unnest($3::uuid[], $4::text[], $5::text[], $6::text[], $7::text[]) AS u(id, data, extra, key, match)`,
			w.c.ID, uid, insID, insData, insExtra, insKey, insMatch); err != nil {
			return uniqueConflict(err)
		}
	}
	if len(updID) > 0 {
		if _, err := w.tx.Exec(ctx, `
UPDATE collection_objects o SET data = u.data::jsonb, extra = u.extra::jsonb, key = u.key, match = u.match,
  revision = o.revision + 1, updated_by = $2, updated_at = now()
FROM unnest($3::uuid[], $4::text[], $5::text[], $6::text[], $7::text[]) AS u(id, data, extra, key, match)
WHERE o.id = u.id AND o.collection_id = $1`,
			w.c.ID, uid, updID, updData, updExt, updKey, updMatch); err != nil {
			return uniqueConflict(err)
		}
	}
	if len(delID) > 0 {
		if _, err := w.tx.Exec(ctx, `DELETE FROM collection_objects WHERE collection_id = $1 AND id = ANY($2::uuid[])`, w.c.ID, delID); err != nil {
			return err
		}
	}
	return nil
}

func uniqueConflict(err error) error {
	if isUnique(err) {
		return errors.Join(ErrConflict, errors.New("another write added a record with the same key at the same time; nothing was saved, please try again"))
	}
	return err
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// Object is one stored record as the tools show it.
type Object struct {
	ID        string                `json:"id"`
	Revision  int                   `json:"revision"`
	Data      map[string]any        `json:"data"`
	Extra     map[string]ExtraValue `json:"extra,omitempty"`
	UpdatedAt time.Time             `json:"updated_at"`
}
