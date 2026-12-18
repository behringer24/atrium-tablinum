package relations

import (
	"context"
	"encoding/base64"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/behringer24/atrium-tablinum/internal/docs"
	"github.com/behringer24/atrium-tablinum/internal/spaces"
)

// The directions of a list: out lists the relations that start at the end, in those that end there.
const (
	DirOut  = "out"
	DirIn   = "in"
	DirBoth = "both"
)

// maxScan bounds the relations one page reads while it skips those the caller cannot see.
const maxScan = 5000

// ListParams chooses what List returns.
type ListParams struct {
	Direction string // out, in or both (default)
	Type      string // only this type; empty = all
	Limit     int
	Cursor    string
}

// Listed is a relation seen from the end that was listed.
type Listed struct {
	Relation
	// Outgoing is set when the listed end is the source.
	Outgoing bool
}

// Other is the end that is not the listed one.
func (l Listed) Other() Ref {
	if l.Outgoing {
		return l.Relation.Target
	}
	return l.Relation.Source
}

// ListResult is one page of relations of an end.
type ListResult struct {
	End        Ref
	Relations  []Listed
	NextCursor string
}

// List returns the relations of an end that the caller can see, oldest first. The end must be visible to
// the caller, else it is not found; relations whose other end is hidden from the caller are left out
// without a trace.
func (s *Store) List(ctx context.Context, a docs.Actor, ep Endpoint, p ListParams) (ListResult, error) {
	if !ep.valid() {
		return ListResult{}, fail(ErrInvalid, "name the end as an entry, a record or a collection")
	}
	p.Direction = strings.ToLower(strings.TrimSpace(p.Direction))
	if p.Direction == "" {
		p.Direction = DirBoth
	}
	var cond string
	switch p.Direction {
	case DirOut:
		cond = `r.source_kind = $1 AND r.source_id = $2`
	case DirIn:
		cond = `r.target_kind = $1 AND r.target_id = $2`
	case DirBoth:
		cond = `((r.source_kind = $1 AND r.source_id = $2) OR (r.target_kind = $1 AND r.target_id = $2))`
	default:
		return ListResult{}, fail(ErrInvalid, "direction is out, in or both")
	}
	p.Type = strings.ToLower(strings.TrimSpace(p.Type))
	if _, ok := lookupType(p.Type); p.Type != "" && !ok {
		return ListResult{}, fail(ErrInvalid, "%q is no relation type; the types are %s", p.Type, TypeNames())
	}
	switch {
	case p.Limit < 0:
		return ListResult{}, fail(ErrInvalid, "limit must not be negative")
	case p.Limit == 0:
		p.Limit = DefaultPage
	case p.Limit > MaxPage:
		p.Limit = MaxPage
	}
	var (
		after   *time.Time
		afterID uuid.UUID
	)
	if p.Cursor != "" {
		t, id, ok := readCursor(p.Cursor)
		if !ok {
			return ListResult{}, fail(ErrInvalid, "the cursor is not valid; start again without it")
		}
		after, afterID = &t, id
	}
	r := s.newResolver(a)
	if err := r.resolve(ctx, []Endpoint{ep}); err != nil {
		return ListResult{}, err
	}
	self := r.get(ep)
	if self == nil {
		return ListResult{}, fail(ErrNotFound, "not found")
	}
	res := ListResult{End: self.Ref}
	scanned := 0
	var last *row
	for scanned < maxScan {
		batch := min(MaxPage, maxScan-scanned)
		rows, err := s.pool.Query(ctx, relationSelect+`WHERE `+cond+` AND ($3 = '' OR r.type = $3)
  AND ($4::timestamptz IS NULL OR (r.created_at, r.id) > ($4::timestamptz, $5::uuid))
ORDER BY r.created_at, r.id LIMIT $6`, ep.Kind, ep.ID, p.Type, after, afterID, batch)
		if err != nil {
			return ListResult{}, err
		}
		found, err := scanRows(rows)
		if err != nil {
			return ListResult{}, err
		}
		scanned += len(found)
		var eps []Endpoint
		for _, x := range found {
			eps = append(eps, x.link.Source, x.link.Target)
		}
		if err := r.resolve(ctx, eps); err != nil {
			return ListResult{}, err
		}
		if err := r.resolveArchivedSources(ctx, found); err != nil {
			return ListResult{}, err
		}
		for i := range found {
			x := found[i]
			if r.endOf(x, x.link.Source) == nil || r.endOf(x, x.link.Target) == nil {
				last = &found[i]
				continue
			}
			if len(res.Relations) == p.Limit {
				// One more visible relation follows: the page ends at the last one returned.
				res.NextCursor = cursorOf(res.Relations[len(res.Relations)-1].CreatedAt, res.Relations[len(res.Relations)-1].ID)
				return res, nil
			}
			res.Relations = append(res.Relations, Listed{Relation: r.relation(x), Outgoing: x.link.Source == ep})
			last = &found[i]
		}
		if len(found) < batch {
			return res, nil // nothing more
		}
		after, afterID = &last.createdAt, last.id
	}
	// The page read as much as it may; the next one goes on from the last relation it read.
	if last != nil {
		res.NextCursor = cursorOf(last.createdAt, last.id)
	}
	return res, nil
}

func cursorOf(t time.Time, id uuid.UUID) string {
	return base64.RawURLEncoding.EncodeToString([]byte(t.UTC().Format(time.RFC3339Nano) + "|" + id.String()))
}

func readCursor(c string) (time.Time, uuid.UUID, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return time.Time{}, uuid.Nil, false
	}
	ts, ids, ok := strings.Cut(string(raw), "|")
	if !ok {
		return time.Time{}, uuid.Nil, false
	}
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return time.Time{}, uuid.Nil, false
	}
	id, err := uuid.Parse(ids)
	if err != nil {
		return time.Time{}, uuid.Nil, false
	}
	return t, id, true
}

// Exported is a relation as the export of a space writes it: ends by kind and id, no titles.
type Exported struct {
	ID        string      `json:"id"`
	Type      string      `json:"type"`
	Source    ExportedEnd `json:"source"`
	Target    ExportedEnd `json:"target"`
	Note      string      `json:"note,omitempty"`
	CreatedAt string      `json:"created_at"`
}

// ExportedEnd is one end in the export; Collection is the slug of the collection of a record or a
// collection.
type ExportedEnd struct {
	Kind       string `json:"kind"`
	ID         string `json:"id"`
	Collection string `json:"collection,omitempty"`
}

// ForExport returns the relations that start in the space, from its entries or from the given collections
// of it (those the export takes along) and their records, as far as the caller sees both ends. A relation
// with an end in a personal space goes along only in the export of that personal space, where it starts.
func (s *Store) ForExport(ctx context.Context, a docs.Actor, sp spaces.Space, cols []uuid.UUID) ([]Exported, error) {
	rows, err := s.pool.Query(ctx, relationSelect+`
WHERE (r.source_kind = 'entry' AND r.source_id IN (SELECT d.id FROM documents d WHERE d.space_id = $1 AND d.kind = 'knowledge'))
   OR (r.source_kind = 'collection' AND r.source_id = ANY($2::uuid[]))
   OR (r.source_kind = 'record' AND r.source_id IN (SELECT o.id FROM collection_objects o WHERE o.collection_id = ANY($2::uuid[])))
ORDER BY r.created_at, r.id`, sp.ID, nonNil(cols))
	if err != nil {
		return nil, err
	}
	found, err := scanRows(rows)
	if err != nil {
		return nil, err
	}
	r := s.newResolver(a)
	var eps []Endpoint
	for _, x := range found {
		eps = append(eps, x.link.Source, x.link.Target)
	}
	if err := r.resolve(ctx, eps); err != nil {
		return nil, err
	}
	var out []Exported
	for _, x := range found {
		src, tgt := r.get(x.link.Source), r.get(x.link.Target)
		if src == nil || tgt == nil || !privacyKept(src, tgt) {
			continue
		}
		if (src.personal() || tgt.personal()) && src.Space.ID != sp.ID {
			continue
		}
		out = append(out, Exported{ID: x.id.String(), Type: x.link.Type, Source: exportedEnd(src), Target: exportedEnd(tgt),
			Note: x.link.Note, CreatedAt: x.createdAt.UTC().Format(time.RFC3339)})
	}
	return out, nil
}

func exportedEnd(e *end) ExportedEnd {
	out := ExportedEnd{Kind: e.Kind, ID: e.ID.String()}
	if e.Collection != nil {
		out.Collection = e.Collection.Slug
	}
	return out
}
