package collections

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/behringer24/atrium-tablinum/internal/docs"
	"github.com/behringer24/atrium-tablinum/internal/users"
)

// Supplied collections (docs/collections.md): the records of a collection come from a source outside Atrium
// and are kept up to date from there by a service account, its supplier. Nobody else writes, imports or
// deletes them, admins included, so that what the source says is not mixed with changes made by hand that the
// next update would overwrite anyway. The schema stays with those who manage the collection; a supplier checks
// that its mapping still fits before every update. Where the records come from (source) and how current they
// are (as_of) is shown with the collection and with every query, for supplied collections and for those filled
// by hand alike.

// MaxSourceLength is the most characters of a source.
const MaxSourceLength = 500

// errSupplied explains why a person may not change the records of a supplied collection.
func errSupplied(c Collection) error {
	from := "an outside source"
	if c.Source != "" {
		from = c.Source
	}
	return fmt.Errorf("the records of this collection come from %s and are kept up to date from there by %s; change them at the source. "+
		"Those who manage the collection can detach the supplier, after which the records are written here again", from, c.SupplierEmail)
}

// SetSupplier names the service account that supplies the records of a collection; nil detaches it, after which
// the records are written as WriteRole says. Those who manage the collection do it. The account still needs the
// role of an author in the collection to write (given like any other role).
func (s *Store) SetSupplier(ctx context.Context, a docs.Actor, id uuid.UUID, supplier *uuid.UUID) (Collection, error) {
	c, err := s.Get(ctx, a, id)
	if err != nil {
		return Collection{}, err
	}
	if !CanManage(a, c) {
		return Collection{}, ErrForbidden
	}
	if c.Archived {
		return Collection{}, invalid("the collection is archived; restore it first")
	}
	details := map[string]any{"collection": c.Slug}
	if c.Supplied() {
		details["previous"] = c.SupplierEmail
	}
	if supplier != nil {
		var kind, status, email string
		err := s.pool.QueryRow(ctx, `SELECT kind, status, email FROM users WHERE id = $1`, *supplier).Scan(&kind, &status, &email)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && kind != users.KindService) {
			return Collection{}, invalid("only a service account supplies a collection")
		}
		if err != nil {
			return Collection{}, err
		}
		if status != "active" {
			return Collection{}, invalid("the service account %s is locked", email)
		}
		details["supplier"] = email
	}
	if c.Supplied() == (supplier != nil) && (supplier == nil || *supplier == *c.Supplier) {
		return c, nil // nothing changes
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Collection{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE collections SET supplier_id = $2, updated_by = $3, updated_at = now() WHERE space_id = $1`,
		c.ID, supplier, a.User.ID); err != nil {
		return Collection{}, err
	}
	action := "collection_supplier"
	if supplier == nil {
		action = "collection_supplier_detach"
	}
	if err := s.record(ctx, tx, a, c, action, details); err != nil {
		return Collection{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Collection{}, err
	}
	return s.load(ctx, s.pool, c.ID, "")
}

// SourceParams say where the records of a collection come from and how current they are. A nil field stays.
type SourceParams struct {
	Source *string
	AsOf   *time.Time
	// ClearAsOf removes the time.
	ClearAsOf bool
}

// SetSource changes where the records come from and how current they are: the supplier of a supplied
// collection does it (after an update, say), those who manage the collection for one without a supplier.
func (s *Store) SetSource(ctx context.Context, a docs.Actor, id uuid.UUID, p SourceParams) (Collection, error) {
	c, err := s.Get(ctx, a, id)
	if err != nil {
		return Collection{}, err
	}
	switch {
	case c.Supplied() && *c.Supplier != a.User.ID:
		return Collection{}, errors.Join(ErrForbidden, errors.New("the supplier of this collection says where its records come from and how current they are"))
	case !c.Supplied() && !CanManage(a, c):
		return Collection{}, ErrForbidden
	}
	if c.Archived {
		return Collection{}, invalid("the collection is archived; restore it first")
	}
	source, asOf := c.Source, c.AsOf
	if p.Source != nil {
		source = strings.TrimSpace(*p.Source)
		if utf8.RuneCountInString(source) > MaxSourceLength {
			return Collection{}, invalid("the source has at most %d characters", MaxSourceLength)
		}
		if strings.ContainsAny(source, "\r\n") {
			return Collection{}, invalid("the source is one line")
		}
	}
	if p.ClearAsOf {
		asOf = nil
	} else if p.AsOf != nil {
		t := p.AsOf.UTC()
		if t.After(time.Now().Add(time.Hour)) {
			return Collection{}, invalid("as_of lies in the future")
		}
		asOf = &t
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Collection{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE collections SET source = $2, as_of = $3 WHERE space_id = $1`, c.ID, source, asOf); err != nil {
		return Collection{}, err
	}
	details := map[string]any{"collection": c.Slug}
	if source != c.Source {
		details["source"] = source
	}
	if asOf != nil {
		details["as_of"] = asOf.Format(time.RFC3339)
	}
	if err := s.record(ctx, tx, a, c, "collection_source", details); err != nil {
		return Collection{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Collection{}, err
	}
	c.Source, c.AsOf = source, asOf
	return c, nil
}
