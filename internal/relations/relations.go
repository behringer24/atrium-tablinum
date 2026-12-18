// Package relations keeps the typed, directed links between knowledge entries, records of collections and
// collections (docs/relations.md). A relation answers "what belongs to this?" exactly, where a search
// only finds what is similar.
//
// The rules, checked here and not in the MCP layer:
//
//   - A relation is visible only to those who can read both of its ends, in their current state: an entry
//     they may see (approved, or a draft of their own or in a space they curate; never archived or
//     expired, never in an archived space), a record or a collection they may read that is not archived.
//     A relation to something the caller cannot see does not exist for them: it is not listed, not
//     counted and not named in an error.
//   - Writing (adding or removing) needs the right to link at the source and the right to read the target.
//     The right to link is the right to change the end: for an entry that of changing it (curators, or
//     its author with the author role), in a team space with mandatory approval only its curators and
//     admins; for a record the right to write records of its collection; for a collection that of
//     managing it. Removing needs the right to link at either end.
//   - A relation may start in the caller's personal space and point to team content, never the other way:
//     when the target lies in a personal space, the source must lie in the same one.
//   - Relations carry no rights: reading one end never opens the other.
package relations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/collections"
	"github.com/behringer24/atrium-tablinum/internal/docs"
	"github.com/behringer24/atrium-tablinum/internal/spaces"
	"github.com/behringer24/atrium-tablinum/internal/visibility"
)

// The kinds of ends.
const (
	KindEntry      = "entry"
	KindRecord     = "record"
	KindCollection = "collection"
)

// Limits.
const (
	// MaxLinksPerCall is the most relations one call adds or removes.
	MaxLinksPerCall = 100
	// MaxPerSource is the most relations that start from one entry, record or collection.
	MaxPerSource = 500
	// MaxNote is the longest note of a relation, in characters.
	MaxNote = 500
	// DefaultPage and MaxPage are the relations one page of a list returns.
	DefaultPage = 50
	MaxPage     = 200
)

// Errors. ErrInvalid marks input the caller can correct, ErrForbidden a relation the caller may not write,
// ErrNotFound an end or a relation that does not exist for the caller (whether it exists or not); the
// message of the error says which and why.
var (
	ErrInvalid   = errors.New("invalid input")
	ErrForbidden = errors.New("not permitted")
	ErrNotFound  = errors.New("not found")
)

type userError struct {
	base error
	msg  string
}

func (e *userError) Error() string { return e.msg }
func (e *userError) Unwrap() error { return e.base }

func fail(base error, format string, a ...any) error {
	return &userError{base: base, msg: fmt.Sprintf(format, a...)}
}

// Endpoint names one end of a relation.
type Endpoint struct {
	Kind string
	ID   uuid.UUID
}

func (e Endpoint) valid() bool {
	return (e.Kind == KindEntry || e.Kind == KindRecord || e.Kind == KindCollection) && e.ID != uuid.Nil
}

func (e Endpoint) String() string { return e.Kind + " " + e.ID.String() }

// Ref describes an end the caller can see.
type Ref struct {
	Kind string
	ID   uuid.UUID
	// Title is the title of an entry, the name of a collection or, for a record, the values of its key.
	Title string
	// Space is the team or personal space the end lives in (for a record or a collection the space of
	// the collection).
	Space spaces.Space
	// Collection is set for a record and a collection.
	Collection *CollectionRef
	// Key holds the values of the key fields of a record whose collection has a key.
	Key map[string]any
}

// CollectionRef names a collection.
type CollectionRef struct {
	ID   uuid.UUID
	Slug string
	Name string
}

// Relation is one relation with both ends as the caller sees them.
type Relation struct {
	ID        uuid.UUID
	Type      string
	Source    Ref
	Target    Ref
	Note      string
	CreatedBy string // e-mail of the account that added it; empty when the account is gone
	CreatedAt time.Time
}

// Store keeps the relations.
type Store struct {
	pool   *pgxpool.Pool
	spaces *spaces.Store
	cols   *collections.Store
}

func New(pool *pgxpool.Pool, sp *spaces.Store, cols *collections.Store) *Store {
	return &Store{pool: pool, spaces: sp, cols: cols}
}

// end is a resolved end the caller can see.
type end struct {
	Ref
	col      *collections.Collection // record and collection
	authorID uuid.UUID               // entry
}

func (e *end) personal() bool { return e.Space.Type == spaces.TypePersonal }

// auditSpace is the space an audit event about the end is recorded for: the space of an entry, the
// collection itself, or the personal space for a collection in one (so that its name never shows).
func (e *end) auditSpace() uuid.UUID {
	if e.Kind == KindEntry {
		return e.Space.ID
	}
	if e.col.Personal {
		return e.col.Parent.ID
	}
	return e.col.ID
}

// resolver loads ends for one caller and keeps what it found, so that a call that names the same end, the
// same collection or the same space many times reads it once. A nil end means: not visible to the caller.
type resolver struct {
	s    *Store
	a    docs.Actor
	ends map[Endpoint]*end
	// archived holds archived entries that are the sources of a summary (type derived_from): whoever may
	// restore them sees them there and nowhere else.
	archived map[Endpoint]*end
	cols     map[uuid.UUID]*collections.Collection
	spaces   map[uuid.UUID]*spaces.Space
}

func (s *Store) newResolver(a docs.Actor) *resolver {
	return &resolver{s: s, a: a, ends: map[Endpoint]*end{}, archived: map[Endpoint]*end{}, cols: map[uuid.UUID]*collections.Collection{}, spaces: map[uuid.UUID]*spaces.Space{}}
}

// get returns the end, nil when the caller cannot see it. resolve must have loaded it.
func (r *resolver) get(ep Endpoint) *end { return r.ends[ep] }

// resolve loads the ends that are not loaded yet.
func (r *resolver) resolve(ctx context.Context, eps []Endpoint) error {
	var entries, records []uuid.UUID
	seen := map[Endpoint]bool{}
	for _, ep := range eps {
		if _, done := r.ends[ep]; done || seen[ep] {
			continue
		}
		seen[ep] = true
		r.ends[ep] = nil
		switch ep.Kind {
		case KindEntry:
			entries = append(entries, ep.ID)
		case KindRecord:
			records = append(records, ep.ID)
		case KindCollection:
			c, err := r.collection(ctx, ep.ID)
			if err != nil {
				return err
			}
			if c != nil {
				r.ends[ep] = &end{Ref: Ref{Kind: KindCollection, ID: c.ID, Title: c.Name, Space: c.Parent,
					Collection: &CollectionRef{ID: c.ID, Slug: c.Slug, Name: c.Name}}, col: c}
			}
		}
	}
	for start := 0; start < len(entries); start += MaxPage {
		if err := r.loadEntries(ctx, entries[start:min(start+MaxPage, len(entries))]); err != nil {
			return err
		}
	}
	for start := 0; start < len(records); start += MaxPage {
		if err := r.loadRecords(ctx, records[start:min(start+MaxPage, len(records))]); err != nil {
			return err
		}
	}
	return nil
}

// loadEntries loads the entries among ids the caller may see, with the one predicate every query on
// entries uses (internal/visibility). Handoffs and the description documents of collections are no ends.
func (r *resolver) loadEntries(ctx context.Context, ids []uuid.UUID) error {
	rows, err := r.s.pool.Query(ctx, `SELECT d.id, d.space_id, d.title, d.author_id FROM documents d
WHERE d.id = ANY($1::uuid[]) AND d.kind = 'knowledge' AND `+visibility.Clause("d", 2, 3, 4),
		ids, nonNil(r.a.Roles.Spaces(authz.Reader)), r.a.User.ID, nonNil(r.a.Roles.Spaces(authz.Curator)))
	if err != nil {
		return err
	}
	type row struct {
		id, space, author uuid.UUID
		title             string
	}
	var found []row
	for rows.Next() {
		var x row
		if err := rows.Scan(&x.id, &x.space, &x.title, &x.author); err != nil {
			rows.Close()
			return err
		}
		found = append(found, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, x := range found {
		sp, err := r.space(ctx, x.space)
		if err != nil {
			return err
		}
		// An instance admin keeps a role in an archived team space; its entries are still no ends.
		if sp == nil || sp.Archived || sp.Type == spaces.TypeCollection {
			continue
		}
		r.ends[Endpoint{KindEntry, x.id}] = &end{Ref: Ref{Kind: KindEntry, ID: x.id, Title: x.title, Space: *sp}, authorID: x.author}
	}
	return nil
}

// loadRecords loads the records among ids whose collection the caller may read.
func (r *resolver) loadRecords(ctx context.Context, ids []uuid.UUID) error {
	rows, err := r.s.pool.Query(ctx, `SELECT o.id, o.collection_id, o.data FROM collection_objects o WHERE o.id = ANY($1::uuid[])`, ids)
	if err != nil {
		return err
	}
	type row struct {
		id, col uuid.UUID
		data    []byte
	}
	var found []row
	for rows.Next() {
		var x row
		if err := rows.Scan(&x.id, &x.col, &x.data); err != nil {
			rows.Close()
			return err
		}
		found = append(found, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, x := range found {
		c, err := r.collection(ctx, x.col)
		if err != nil {
			return err
		}
		if c == nil {
			continue
		}
		ref := Ref{Kind: KindRecord, ID: x.id, Space: c.Parent, Collection: &CollectionRef{ID: c.ID, Slug: c.Slug, Name: c.Name}}
		if len(c.Schema.Key) > 0 {
			data, err := decode(x.data)
			if err != nil {
				return err
			}
			ref.Key = map[string]any{}
			parts := make([]string, 0, len(c.Schema.Key))
			for _, k := range c.Schema.Key {
				ref.Key[k] = data[k]
				parts = append(parts, fmt.Sprint(data[k]))
			}
			ref.Title = strings.Join(parts, ", ")
		}
		r.ends[Endpoint{KindRecord, x.id}] = &end{Ref: ref, col: c}
	}
	return nil
}

// collection returns a collection the caller may read and that is not archived, else nil. An archived
// collection is visible to its admins only for restoring or deleting it; it is no end of a relation.
func (r *resolver) collection(ctx context.Context, id uuid.UUID) (*collections.Collection, error) {
	if c, ok := r.cols[id]; ok {
		return c, nil
	}
	c, err := r.s.cols.Get(ctx, r.a, id)
	switch {
	case errors.Is(err, collections.ErrNotFound):
		r.cols[id] = nil
		return nil, nil
	case err != nil:
		return nil, err
	case c.Archived:
		r.cols[id] = nil
		return nil, nil
	}
	r.cols[id] = &c
	return &c, nil
}

func (r *resolver) space(ctx context.Context, id uuid.UUID) (*spaces.Space, error) {
	if sp, ok := r.spaces[id]; ok {
		return sp, nil
	}
	sp, err := r.s.spaces.GetByID(ctx, id)
	if errors.Is(err, spaces.ErrNotFound) {
		r.spaces[id] = nil
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.spaces[id] = &sp
	return &sp, nil
}

// canLink says whether the caller may add relations from the end, and may remove relations at it.
func (r *resolver) canLink(e *end) bool {
	a := r.a
	switch e.Kind {
	case KindEntry:
		role := a.Roles.Role(e.Space.ID)
		if e.Space.Type == spaces.TypeTeam && e.Space.RequireApproval {
			return role >= authz.Curator
		}
		return role >= authz.Curator || (role >= authz.Author && e.authorID == a.User.ID)
	case KindRecord:
		return a.Roles.Can(e.col.ID, e.col.WriteRole())
	case KindCollection:
		return collections.CanManage(a, *e.col)
	}
	return false
}

// whyNot says why the caller may not link at the end.
func whyNot(e *end) string {
	switch e.Kind {
	case KindEntry:
		if e.Space.Type == spaces.TypeTeam && e.Space.RequireApproval {
			return "in a space with mandatory approval only its curators and admins link entries"
		}
		return "entries are linked by the curators of their space and by their authors"
	case KindRecord:
		if e.col.AdminsOnly {
			return "only the admins of the collection " + e.col.Slug + " link its records"
		}
		return "records are linked by those who may write records of their collection (" + e.col.Slug + ")"
	}
	return "only the admins of a collection link it"
}

// privacyKept says whether a relation from src to tgt keeps personal content private: it may start in a
// personal space and point to team content, which only the owner then sees with it, but a relation into a
// personal space must start in the same one, because team content would point to what the team cannot see.
func privacyKept(src, tgt *end) bool {
	return !tgt.personal() || src.Space.ID == tgt.Space.ID
}

func client(a docs.Actor) string {
	c := strings.ToLower(strings.TrimSpace(a.Client))
	if c == "" {
		return "api"
	}
	if len(c) > 40 {
		c = c[:40]
	}
	return c
}

func nonNil(ids []uuid.UUID) []uuid.UUID {
	if ids == nil {
		return []uuid.UUID{}
	}
	return ids
}

// decode reads the data of a record with exact numbers.
func decode(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	return m, nil
}

// endOf returns the end of a listed relation as the caller sees it: the visible end, or for the target
// of a derived_from relation an archived source the caller may restore. Nil: not visible.
func (r *resolver) endOf(x row, ep Endpoint) *end {
	if e := r.get(ep); e != nil {
		return e
	}
	if x.link.Type == TypeDerivedFrom && ep == x.link.Target {
		return r.archived[ep]
	}
	return nil
}

// resolveArchivedSources loads the archived entries that are the sources of a summary the caller sees.
// The people who may restore a source (its author and the curators of its space) see which summary
// replaced it; the others see nothing.
func (r *resolver) resolveArchivedSources(ctx context.Context, found []row) error {
	var ids []uuid.UUID
	for _, x := range found {
		ep := x.link.Target
		if x.link.Type != TypeDerivedFrom || ep.Kind != KindEntry || r.get(x.link.Source) == nil || r.get(ep) != nil {
			continue
		}
		if _, done := r.archived[ep]; !done {
			r.archived[ep] = nil
			ids = append(ids, ep.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := r.s.pool.Query(ctx, `SELECT d.id, d.space_id, d.title, d.author_id FROM documents d
WHERE d.id = ANY($1::uuid[]) AND d.kind = 'knowledge' AND `+visibility.ArchiveClause("d", 2, 3, 4),
		ids, nonNil(r.a.Roles.Spaces(authz.Reader)), r.a.User.ID, nonNil(r.a.Roles.Spaces(authz.Curator)))
	if err != nil {
		return err
	}
	type src struct {
		id, space, author uuid.UUID
		title             string
	}
	var got []src
	for rows.Next() {
		var x src
		if err := rows.Scan(&x.id, &x.space, &x.title, &x.author); err != nil {
			rows.Close()
			return err
		}
		got = append(got, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, x := range got {
		sp, err := r.space(ctx, x.space)
		if err != nil {
			return err
		}
		if sp == nil || sp.Archived || sp.Type == spaces.TypeCollection {
			continue
		}
		r.archived[Endpoint{KindEntry, x.id}] = &end{Ref: Ref{Kind: KindEntry, ID: x.id, Title: x.title, Space: *sp}, authorID: x.author}
	}
	return nil
}
