package relations

import (
	"context"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/behringer24/atrium-tablinum/internal/audit"
	"github.com/behringer24/atrium-tablinum/internal/docs"
	"github.com/behringer24/atrium-tablinum/internal/guard"
)

// Link is a relation to add, or one to remove named by its ends and type.
type Link struct {
	Source Endpoint
	Type   string
	Target Endpoint
	Note   string
}

// AddResult tells which relations were added and which were there already (they stay as they are).
type AddResult struct {
	Added    []Relation
	Existing []Relation
}

// check validates a link of a call (n is its number, counted from 1) and returns its type.
func (l *Link) check(n int, withNote bool) (Type, error) {
	l.Type = strings.ToLower(strings.TrimSpace(l.Type))
	t, ok := lookupType(l.Type)
	if !ok {
		return Type{}, fail(ErrInvalid, "link %d: %q is no relation type; the types are %s", n, l.Type, TypeNames())
	}
	if t.ServerOnly {
		return Type{}, fail(ErrInvalid, "link %d: %q is written by Atrium itself when an entry is stored with replaces; the types to add are %s", n, l.Type, WritableTypeNames())
	}
	if !l.Source.valid() || !l.Target.valid() {
		return Type{}, fail(ErrInvalid, "link %d: name both ends, each as an entry, a record or a collection", n)
	}
	if l.Source == l.Target {
		return Type{}, fail(ErrInvalid, "link %d: a relation needs two different ends", n)
	}
	if !withNote {
		return t, nil
	}
	l.Note = strings.TrimSpace(l.Note)
	if utf8.RuneCountInString(l.Note) > MaxNote {
		return Type{}, fail(ErrInvalid, "link %d: the note is longer than %d characters", n, MaxNote)
	}
	if l.Note != "" {
		if err := guard.Check(l.Note); err != nil {
			return Type{}, err
		}
	}
	return t, nil
}

func (l Link) key() [5]string {
	return [5]string{l.Source.Kind, l.Source.ID.String(), l.Type, l.Target.Kind, l.Target.ID.String()}
}

func (l Link) reversed() Link {
	return Link{Source: l.Target, Type: l.Type, Target: l.Source, Note: l.Note}
}

const relationSelect = `SELECT r.id, r.source_kind, r.source_id, r.type, r.target_kind, r.target_id, r.note,
       COALESCE(u.email::text, ''), r.created_at
FROM relations r LEFT JOIN users u ON u.id = r.created_by `

// row is a relation as stored.
type row struct {
	id        uuid.UUID
	link      Link
	createdBy string
	createdAt time.Time
}

func scanRows(rows pgx.Rows) ([]row, error) {
	defer rows.Close()
	var out []row
	for rows.Next() {
		var x row
		if err := rows.Scan(&x.id, &x.link.Source.Kind, &x.link.Source.ID, &x.link.Type, &x.link.Target.Kind, &x.link.Target.ID,
			&x.link.Note, &x.createdBy, &x.createdAt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (r *resolver) relation(x row) Relation {
	return Relation{ID: x.id, Type: x.link.Type, Source: r.endOf(x, x.link.Source).Ref, Target: r.endOf(x, x.link.Target).Ref,
		Note: x.link.Note, CreatedBy: x.createdBy, CreatedAt: x.createdAt}
}

// find returns the stored relation the link names; for a symmetric type also the one in the other
// direction.
func find(ctx context.Context, tx pgx.Tx, l Link, symmetric bool) (*row, error) {
	rows, err := tx.Query(ctx, relationSelect+`
WHERE (r.source_kind = $1 AND r.source_id = $2 AND r.type = $3 AND r.target_kind = $4 AND r.target_id = $5)
   OR ($6 AND r.source_kind = $4 AND r.source_id = $5 AND r.type = $3 AND r.target_kind = $1 AND r.target_id = $2)
ORDER BY r.created_at, r.id LIMIT 1`, l.Source.Kind, l.Source.ID, l.Type, l.Target.Kind, l.Target.ID, symmetric)
	if err != nil {
		return nil, err
	}
	found, err := scanRows(rows)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return &found[0], nil
}

// lockEnds orders concurrent writers on the same ends, so that the limit per source and the check for
// a symmetric relation in the other direction hold.
func lockEnds(ctx context.Context, tx pgx.Tx, eps map[Endpoint]bool) error {
	keys := make([]string, 0, len(eps))
	for ep := range eps {
		keys = append(keys, "atrium:relations:"+ep.ID.String())
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, k); err != nil {
			return err
		}
	}
	return nil
}

// holdEnds locks the rows of the ends until the transaction ends, so that none of them is deleted between
// the check of the rights and the insert: a relation never points to nothing. An end deleted in the
// meantime is not found.
func holdEnds(ctx context.Context, tx pgx.Tx, eps []Endpoint) error {
	byKind := map[string][]uuid.UUID{}
	want := map[string]map[uuid.UUID]bool{}
	for _, ep := range eps {
		if want[ep.Kind] == nil {
			want[ep.Kind] = map[uuid.UUID]bool{}
		}
		if !want[ep.Kind][ep.ID] {
			want[ep.Kind][ep.ID] = true
			byKind[ep.Kind] = append(byKind[ep.Kind], ep.ID)
		}
	}
	queries := map[string]string{
		KindEntry:      `SELECT count(*) FROM (SELECT 1 FROM documents WHERE id = ANY($1::uuid[]) FOR KEY SHARE) x`,
		KindRecord:     `SELECT count(*) FROM (SELECT 1 FROM collection_objects WHERE id = ANY($1::uuid[]) FOR KEY SHARE) x`,
		KindCollection: `SELECT count(*) FROM (SELECT 1 FROM collections WHERE space_id = ANY($1::uuid[]) FOR KEY SHARE) x`,
	}
	for kind, ids := range byKind {
		var n int
		if err := tx.QueryRow(ctx, queries[kind], ids).Scan(&n); err != nil {
			return err
		}
		if n != len(ids) {
			return fail(ErrNotFound, "an end of a link was deleted in the meantime; list it again")
		}
	}
	return nil
}

// Add adds relations, all or none. A relation that exists already (for a symmetric type also in the other
// direction) is left as it is and reported as existing, so that adding is safe to repeat.
func (s *Store) Add(ctx context.Context, a docs.Actor, links []Link) (AddResult, error) {
	if len(links) == 0 {
		return AddResult{}, fail(ErrInvalid, "name at least one link")
	}
	if len(links) > MaxLinksPerCall {
		return AddResult{}, fail(ErrInvalid, "at most %d links at once", MaxLinksPerCall)
	}
	type item struct {
		n    int // the number of the link in the call, from 1
		link Link
		typ  Type
	}
	var items []item
	inCall := map[[5]string]bool{}
	var eps []Endpoint
	for i := range links {
		l := links[i]
		t, err := l.check(i+1, true)
		if err != nil {
			return AddResult{}, err
		}
		if inCall[l.key()] || (t.Symmetric && inCall[l.reversed().key()]) {
			continue // named twice in the same call
		}
		inCall[l.key()] = true
		items = append(items, item{n: i + 1, link: l, typ: t})
		eps = append(eps, l.Source, l.Target)
	}
	r := s.newResolver(a)
	if err := r.resolve(ctx, eps); err != nil {
		return AddResult{}, err
	}
	locks := map[Endpoint]bool{}
	for _, it := range items {
		src, tgt := r.get(it.link.Source), r.get(it.link.Target)
		switch {
		case src == nil:
			return AddResult{}, fail(ErrNotFound, "link %d: the source (%s) was not found", it.n, it.link.Source)
		case tgt == nil:
			return AddResult{}, fail(ErrNotFound, "link %d: the target (%s) was not found", it.n, it.link.Target)
		case !r.canLink(src):
			return AddResult{}, fail(ErrForbidden, "link %d: you may not add relations from this %s: %s", it.n, src.Kind, whyNot(src))
		case !privacyKept(src, tgt):
			return AddResult{}, fail(ErrForbidden, "link %d: a relation may point into a personal space only from the same personal space; "+
				"to link your own notes to team content, name the personal end as the source", it.n)
		}
		locks[it.link.Source] = true
		if it.typ.Symmetric {
			locks[it.link.Target] = true
		}
	}

	var res AddResult
	err := withTx(ctx, s, func(tx pgx.Tx) error {
		if err := lockEnds(ctx, tx, locks); err != nil {
			return err
		}
		var all []Endpoint
		for _, it := range items {
			all = append(all, it.link.Source, it.link.Target)
		}
		if err := holdEnds(ctx, tx, all); err != nil {
			return err
		}
		var fresh []item
		perSource := map[Endpoint]int{}
		for _, it := range items {
			found, err := find(ctx, tx, it.link, it.typ.Symmetric)
			if err != nil {
				return err
			}
			if found != nil {
				// The other end of a relation found in the other direction is visible too: it is one of the
				// two ends of this link.
				res.Existing = append(res.Existing, r.relation(*found))
				continue
			}
			fresh = append(fresh, it)
			perSource[it.link.Source]++
		}
		for ep, n := range perSource {
			var have int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM relations WHERE source_kind = $1 AND source_id = $2`, ep.Kind, ep.ID).Scan(&have); err != nil {
				return err
			}
			if have+n > MaxPerSource {
				return fail(ErrInvalid, "at most %d relations start from one %s; remove some first (list_relations shows them)", MaxPerSource, ep.Kind)
			}
		}
		uid := a.User.ID
		for _, it := range fresh {
			l := it.link
			var (
				id uuid.UUID
				at time.Time
			)
			if err := tx.QueryRow(ctx, `INSERT INTO relations (source_kind, source_id, type, target_kind, target_id, note, created_by)
VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id, created_at`, l.Source.Kind, l.Source.ID, l.Type, l.Target.Kind, l.Target.ID, l.Note, uid).Scan(&id, &at); err != nil {
				return err
			}
			src, tgt := r.get(l.Source), r.get(l.Target)
			if err := record(ctx, tx, a, "relation_add", id, l, src, tgt, src); err != nil {
				return err
			}
			res.Added = append(res.Added, r.relation(row{id: id, link: l, createdBy: a.User.Email, createdAt: at}))
		}
		return nil
	})
	if err != nil {
		return AddResult{}, err
	}
	return res, nil
}

// record writes the audit event of a change. The event is recorded for the space of the end that gave the
// right (by); the other end is named by its kind only, because a reader of that log may not see it.
func record(ctx context.Context, tx pgx.Tx, a docs.Actor, action string, id uuid.UUID, l Link, src, tgt, by *end) error {
	uid := a.User.ID
	sp := by.auditSpace()
	ev := audit.Event{UserID: &uid, Client: client(a), Action: action, SpaceID: &sp,
		Personal: src.personal() || tgt.personal(),
		Details:  map[string]any{"relation": id.String(), "type": l.Type, "source_kind": l.Source.Kind, "target_kind": l.Target.Kind}}
	if by.Kind == KindEntry {
		doc := by.ID
		ev.DocumentID = &doc
	}
	if by == src {
		ev.Details["source"] = l.Source.ID.String()
	} else {
		ev.Details["target"] = l.Target.ID.String()
	}
	return audit.Insert(ctx, tx, ev)
}

// RemoveResult tells which relations were removed.
type RemoveResult struct {
	Removed []Relation
}

// Remove removes relations, named by id or by their ends and type, all or none. It needs the right to link
// at one of the two ends; a relation the caller cannot see (one of its ends hidden from them) is not found.
func (s *Store) Remove(ctx context.Context, a docs.Actor, ids []uuid.UUID, links []Link) (RemoveResult, error) {
	if len(ids)+len(links) == 0 {
		return RemoveResult{}, fail(ErrInvalid, "name at least one relation to remove, by its id or by its ends and type")
	}
	if len(ids)+len(links) > MaxLinksPerCall {
		return RemoveResult{}, fail(ErrInvalid, "at most %d relations at once", MaxLinksPerCall)
	}
	types := make([]Type, len(links))
	for i := range links {
		t, err := links[i].check(i+1, false)
		if err != nil {
			return RemoveResult{}, err
		}
		types[i] = t
	}
	r := s.newResolver(a)
	var res RemoveResult
	err := withTx(ctx, s, func(tx pgx.Tx) error {
		var found []row
		seen := map[uuid.UUID]bool{}
		if len(ids) > 0 {
			rows, err := tx.Query(ctx, relationSelect+`WHERE r.id = ANY($1::uuid[]) ORDER BY r.created_at, r.id FOR UPDATE OF r`, ids)
			if err != nil {
				return err
			}
			byID, err := scanRows(rows)
			if err != nil {
				return err
			}
			have := map[uuid.UUID]bool{}
			for _, x := range byID {
				have[x.id] = true
			}
			for _, id := range ids {
				if !have[id] {
					return fail(ErrNotFound, "the relation %s was not found", id)
				}
			}
			for _, x := range byID {
				if !seen[x.id] {
					seen[x.id] = true
					found = append(found, x)
				}
			}
		}
		for i, l := range links {
			x, err := find(ctx, tx, l, types[i].Symmetric)
			if err != nil {
				return err
			}
			if x == nil {
				return fail(ErrNotFound, "link %d was not found", i+1)
			}
			if !seen[x.id] {
				seen[x.id] = true
				found = append(found, *x)
			}
		}
		for _, x := range found {
			if t, ok := lookupType(x.link.Type); ok && t.ServerOnly {
				return fail(ErrInvalid, "the relation %s is a %s relation, which Atrium writes itself; it goes away with the entries it connects", x.id, x.link.Type)
			}
		}
		var eps []Endpoint
		for _, x := range found {
			eps = append(eps, x.link.Source, x.link.Target)
		}
		if err := r.resolve(ctx, eps); err != nil {
			return err
		}
		var del []uuid.UUID
		by := make([]*end, len(found))
		for i, x := range found {
			src, tgt := r.get(x.link.Source), r.get(x.link.Target)
			if src == nil || tgt == nil {
				return fail(ErrNotFound, "the relation %s was not found", x.id)
			}
			switch {
			case r.canLink(src):
				by[i] = src
			case r.canLink(tgt):
				by[i] = tgt
			default:
				return fail(ErrForbidden, "you may not remove the relation %s: that needs the right to link at one of its ends (%s; %s)", x.id, whyNot(src), whyNot(tgt))
			}
			del = append(del, x.id)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM relations WHERE id = ANY($1::uuid[])`, del); err != nil {
			return err
		}
		for i, x := range found {
			src, tgt := r.get(x.link.Source), r.get(x.link.Target)
			if err := record(ctx, tx, a, "relation_remove", x.id, x.link, src, tgt, by[i]); err != nil {
				return err
			}
			res.Removed = append(res.Removed, r.relation(x))
		}
		return nil
	})
	if err != nil {
		return RemoveResult{}, err
	}
	return res, nil
}

func withTx(ctx context.Context, s *Store, fn func(pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
