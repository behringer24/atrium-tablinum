package collections

import (
	"context"
	"iter"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/behringer24/atrium-tablinum/internal/docs"
)

// What Publish does with the records whose key did not come.
const (
	MissingKeep   = "keep"
	MissingMark   = "mark"
	MissingDelete = "delete"
)

// MaxPublishRecords is the most records one Publish takes: like an import, it is one transaction.
const MaxPublishRecords = 1000000

// maxRepeatedKeys is how many repeated keys a result names.
const maxRepeatedKeys = 20

// PublishParams describe a new state of a collection.
type PublishParams struct {
	// Batches are the records in the order they are written, at most MaxWriteItems at a time; they are read once.
	// They are found by their key, so a record keeps its id and its relations.
	Batches iter.Seq2[[]Item, error]
	// UniqueKeys writes nothing when a key comes a second time (Repeated says how often, RepeatedKeys which). Without
	// it that only holds for changed records within a batch, and in a later batch the later record counts.
	UniqueKeys bool
	// Lenient and SkipInvalid as in WriteParams.
	Lenient     bool
	SkipInvalid bool
	// Missing says what happens to the records whose key did not come: keep (the default), mark (MarkField, a
	// yes/no field, becomes false) or delete.
	Missing   string
	MarkField string
	// MaxMissing is the share of the records, in percent, that may be marked or deleted. Beyond it, and when no
	// record came at all, nothing is written and the result says so (Held), unless AllowMissing is set.
	MaxMissing   int
	AllowMissing bool
	// Source and AsOf are set with the records, as SetSource does; nil leaves them as they are.
	Source *string
	AsOf   *time.Time
	// DryRun works everything out and writes nothing.
	DryRun bool
	// Progress is told after every batch how many records have been handled.
	Progress func(records int)
	// Commit is the last step before the commit, in the same transaction: what it writes and the new state of the
	// collection become visible together, or neither does. Its error undoes everything.
	Commit func(ctx context.Context, tx pgx.Tx, res PublishResult) error
}

// PublishResult sums up a Publish.
type PublishResult struct {
	WriteResult
	// Records is how many came, Missing how many records of the collection did not, of Total it would hold.
	Records int `json:"records"`
	Missing int `json:"missing,omitempty"`
	Total   int `json:"total"`
	// Keyless counts the records whose key could not be read. With one of them nothing is marked or deleted, since
	// which records are missing cannot be told (not counted when Missing is keep and keys may repeat).
	Keyless int `json:"keyless,omitempty"`
	// Repeated counts the records whose key had come before (UniqueKeys), RepeatedKeys names the first of them.
	Repeated     int      `json:"repeated,omitempty"`
	RepeatedKeys []string `json:"repeated_keys,omitempty"`
	// Marked counts the records marked as missing (Updated does not count them).
	Marked int `json:"marked,omitempty"`
	// Held is set when nothing was written because too many records are missing.
	Held bool `json:"held,omitempty"`
	// State identifies the records after the commit (zero for a dry run and when nothing was written).
	State State `json:"-"`
}

// Publish brings a collection to a new state in one transaction: a reader sees the records as they were or as they
// are afterwards, never something in between, and when anything fails they stay as they were. It needs a key. The
// roles, limits and checks are those of Write.
func (s *Store) Publish(ctx context.Context, a docs.Actor, id uuid.UUID, p PublishParams) (PublishResult, error) {
	if p.Missing == "" {
		p.Missing = MissingKeep
	}
	source, err := cleanSource(p.Source)
	if err != nil {
		return PublishResult{}, err
	}
	if p.AsOf != nil && p.AsOf.After(time.Now().Add(time.Hour)) {
		return PublishResult{}, invalid("as_of lies in the future")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return PublishResult{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout = '30min'`); err != nil {
		return PublishResult{}, err
	}
	// The row of the collection is changed at the end (source, as_of): taking the stronger lock at once keeps two
	// writers that both hold the shared one from waiting for each other for ever.
	c, err := s.writable(ctx, tx, a, id, " FOR NO KEY UPDATE OF c")
	if err != nil {
		return PublishResult{}, err
	}
	if len(c.Schema.Key) == 0 {
		return PublishResult{}, invalid("the collection has no key: its records cannot be found again")
	}
	switch p.Missing {
	case MissingKeep, MissingDelete:
	case MissingMark:
		if f, ok := c.Schema.Field(p.MarkField); !ok || f.Type != TypeBoolean {
			return PublishResult{}, invalid("%s must be a yes/no field of the collection", p.MarkField)
		}
	default:
		return PublishResult{}, invalid("missing must be keep, mark or delete")
	}
	before, err := loadCounts(ctx, tx, c.ID)
	if err != nil {
		return PublishResult{}, err
	}
	w, err := s.newWriter(c, a, WriteParams{Mode: ModeUpsert, Lenient: p.Lenient, SkipInvalid: p.SkipInvalid, DryRun: p.DryRun}, tx)
	if err != nil {
		return PublishResult{}, err
	}
	res := PublishResult{}
	var came map[string]bool
	if p.Missing != MissingKeep || p.UniqueKeys {
		came = map[string]bool{}
	}
	for items, err := range p.Batches {
		if err != nil {
			return PublishResult{}, err
		}
		if len(items) == 0 {
			continue
		}
		if len(items) > MaxWriteItems {
			return PublishResult{}, invalid("at most %d records per batch", MaxWriteItems)
		}
		if res.Records+len(items) > MaxPublishRecords {
			return PublishResult{}, invalid("at most %d records at once", MaxPublishRecords)
		}
		first := items[:0:0]
		for _, it := range items {
			if it.ID != nil || it.Delete {
				return PublishResult{}, invalid("the records of a new state are found by their key and never deleted one by one")
			}
			if came == nil {
				continue
			}
			// also of a record that is refused below: its source has it, so the stored one is not missing
			key, err := c.Schema.KeyFor(it.Data)
			switch {
			case err != nil:
				res.Keyless++
			case p.UniqueKeys && came[key]:
				if res.Repeated++; len(res.RepeatedKeys) < maxRepeatedKeys {
					res.RepeatedKeys = append(res.RepeatedKeys, strings.ReplaceAll(key, keySep, " / "))
				}
				continue
			default:
				came[key] = true
			}
			first = append(first, it)
		}
		if res.Repeated > 0 && !p.DryRun {
			res.WriteResult = w.res
			return res, nil
		}
		records := res.Records
		res.Records += len(items)
		if p.UniqueKeys {
			if items = first; len(items) == 0 {
				continue
			}
		} else {
			w.seenKeys = map[string]bool{}
		}
		if err := w.chunk(ctx, items, records); err != nil {
			return PublishResult{}, err
		}
		if p.Progress != nil {
			p.Progress(res.Records)
		}
		if w.res.Refused+w.res.Duplicates > 0 && !p.SkipInvalid && !p.DryRun {
			res.WriteResult = w.res // nothing is written: the rollback undoes the batches before
			return res, nil
		}
	}
	res.Total = before.Objects + w.res.Created
	if p.Missing != MissingKeep && res.Keyless == 0 {
		if err := w.missing(ctx, p, came, &res); err != nil {
			return PublishResult{}, err
		}
		if w.res.Refused+w.res.Duplicates > 0 && !p.SkipInvalid && !p.DryRun {
			res.WriteResult = w.res // a record that cannot be marked: nothing is written, as above
			return res, nil
		}
	}
	res.WriteResult = w.res
	res.Updated -= res.Marked
	if res.Held || p.DryRun {
		return res, nil
	}
	details := map[string]any{"collection": c.Slug, "records": res.Records}
	for k, v := range map[string]int{"created": res.Created, "updated": res.Updated, "deleted": res.Deleted, "marked": res.Marked,
		"unchanged": res.Unchanged, "refused": res.Refused + res.Duplicates, "parked": res.Parked} {
		if v > 0 {
			details[k] = v
		}
	}
	if source != nil || p.AsOf != nil {
		var asOf *time.Time
		if p.AsOf != nil {
			t := p.AsOf.UTC()
			asOf = &t
			details["as_of"] = t.Format(time.RFC3339)
		}
		if source != nil && *source != c.Source {
			details["source"] = *source
		}
		if _, err := tx.Exec(ctx, `UPDATE collections SET source = coalesce($2, source), as_of = coalesce($3, as_of) WHERE space_id = $1`,
			c.ID, source, asOf); err != nil {
			return PublishResult{}, err
		}
	}
	if err := s.record(ctx, tx, a, c, "publish_objects", details); err != nil {
		return PublishResult{}, err
	}
	if err := foldCounts(ctx, tx, c.ID); err != nil {
		return PublishResult{}, err
	}
	if res.State, err = StateOf(ctx, tx, c.ID); err != nil {
		return PublishResult{}, err
	}
	res.Written = true
	if p.Commit != nil {
		if err := p.Commit(ctx, tx, res); err != nil {
			return PublishResult{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return PublishResult{}, uniqueConflict(err)
	}
	return res, nil
}

// missing marks or deletes the records whose key is not among those that came, or holds the whole write when these
// are too many.
func (w *writer) missing(ctx context.Context, p PublishParams, came map[string]bool, res *PublishResult) error {
	q := `SELECT id, key, revision FROM collection_objects WHERE collection_id = $1 AND key IS NOT NULL`
	args := []any{w.c.ID}
	if p.Missing == MissingMark {
		q += ` AND coalesce(data->>$2, '') <> 'false'`
		args = append(args, p.MarkField)
	}
	rows, err := w.tx.Query(ctx, q, args...)
	if err != nil {
		return err
	}
	var gone []Item
	for rows.Next() {
		var (
			id       uuid.UUID
			key      string
			revision int
		)
		if err := rows.Scan(&id, &key, &revision); err != nil {
			rows.Close()
			return err
		}
		if came[key] {
			continue
		}
		it := Item{ID: &id, Revision: revision, Delete: p.Missing == MissingDelete}
		if p.Missing == MissingMark {
			it.Data = map[string]any{p.MarkField: false}
		}
		gone = append(gone, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	res.Missing = len(gone)
	if len(gone) == 0 {
		return nil
	}
	if !p.AllowMissing && (res.Records == 0 || len(gone)*100 > p.MaxMissing*res.Total) {
		res.Held = true
		if !p.DryRun {
			return nil
		}
	}
	updated, index := w.res.Updated, res.Records
	for len(gone) > 0 {
		batch := gone[:min(len(gone), MaxWriteItems)]
		gone = gone[len(batch):]
		if err := w.chunk(ctx, batch, index); err != nil {
			return err
		}
		index += len(batch)
		if p.Progress != nil {
			p.Progress(index)
		}
	}
	if p.Missing == MissingMark {
		res.Marked = w.res.Updated - updated
	}
	return nil
}

// cleanSource checks a source as SetSource and Publish take it.
func cleanSource(v *string) (*string, error) {
	if v == nil {
		return nil, nil
	}
	s := strings.TrimSpace(*v)
	if utf8.RuneCountInString(s) > MaxSourceLength {
		return nil, invalid("the source has at most %d characters", MaxSourceLength)
	}
	if strings.ContainsAny(s, "\r\n") {
		return nil, invalid("the source is one line")
	}
	return &s, nil
}
