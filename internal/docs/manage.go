package docs

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/ingest"
)

type MoveParams struct {
	ID      uuid.UUID
	SpaceID uuid.UUID // target space
}

// Move relocates an approved knowledge entry into another space. The actor needs the
// right to edit the entry in its current space and write access (author or higher) in the
// target space. Approval rules of the target apply: an entry moved into an approval space
// by a non-curator becomes a draft there.
func (s *Store) Move(ctx context.Context, a Actor, p MoveParams) (Document, error) {
	cur, err := fetch(ctx, s.pool, a, p.ID, false)
	if err != nil {
		return Document{}, err
	}
	if cur.Kind != "knowledge" {
		return Document{}, errors.Join(ingest.ErrInvalid, errors.New("handoffs cannot be moved"))
	}
	if err := canEdit(a, cur); err != nil {
		return Document{}, err
	}
	if err := checkManaged(a, cur); err != nil {
		return Document{}, err
	}
	src, srcRole, err := s.writableSpace(ctx, a, cur.SpaceID)
	if err != nil {
		return Document{}, err
	}
	if cur.Status != "approved" {
		return Document{}, errors.Join(ingest.ErrInvalid, errors.New("only approved entries can be moved"))
	}
	// Authors may not take approved entries out of an approval space on their own.
	if src.Type == "team" && src.RequireApproval && srcRole < authz.Curator {
		return Document{}, ErrNeedsApproval
	}
	dst, dstRole, err := s.writableSpace(ctx, a, p.SpaceID)
	if err != nil {
		return Document{}, err
	}
	if dst.ID == src.ID {
		return Document{}, errors.Join(ingest.ErrInvalid, errors.New("the entry is already in this space"))
	}
	// A binding rule moves only with curators on both sides.
	if cur.Type == TypeRule && (src.Type == "team" && srcRole < authz.Curator || dst.Type == "team" && dstRole < authz.Curator) {
		return Document{}, ErrRule
	}
	if err := s.checkQuota(ctx, dst, 1, int64(len(cur.Content))); err != nil {
		return Document{}, err
	}
	status := statusFor(dst, dstRole, false)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Document{}, err
	}
	defer tx.Rollback(ctx)
	locked, err := fetch(ctx, tx, a, p.ID, true)
	if err != nil {
		return Document{}, err
	}
	if locked.Version != cur.Version {
		return Document{}, ErrConflict
	}
	version := locked.Version + 1
	// Chunks carry no space; search and visibility follow documents.space_id. A personal space has
	// no responsible person: its owner answers for everything in it.
	if _, err := tx.Exec(ctx, `UPDATE documents SET space_id = $2, status = $3, review_note = NULL, replaces = NULL,
		version = $4, updated_at = now(), updated_by = $5, owner_id = CASE WHEN $6 THEN NULL ELSE owner_id END WHERE id = $1`,
		p.ID, dst.ID, status, version, a.User.ID, dst.Type == "personal"); err != nil {
		return Document{}, err
	}
	if err := writeVersion(ctx, tx, p.ID, version, dst.ID, locked.Title, locked.Content, locked.Tags, status, a.User.ID); err != nil {
		return Document{}, err
	}
	from := src.Slug
	if src.Type == "personal" {
		from = "personal"
	}
	if err := record(ctx, tx, a, "move", dst, p.ID, map[string]any{"from": from, "status": status}); err != nil {
		return Document{}, err
	}
	if status == "draft" {
		if err := s.noticeDraft(ctx, tx, a, dst, p.ID); err != nil {
			return Document{}, err
		}
	}
	doc, err := fetch(ctx, tx, a, p.ID, false)
	if err != nil {
		return Document{}, err
	}
	return doc, tx.Commit(ctx)
}

// Delete removes an entry for good, including chunks and version history. Only admins of
// the entry's space may do this (instance admins count as admins of every team space; the
// owner is admin of their personal space). Everyone else can archive instead.
func (s *Store) Delete(ctx context.Context, a Actor, id uuid.UUID) error {
	// fetchAny: an admin can delete an archived entry directly, without restoring it first.
	cur, err := fetchAny(ctx, s.pool, a, id, false)
	if err != nil {
		return err
	}
	if cur.Kind == "collection" { // the description of a collection goes with the collection only
		return ErrNotFound
	}
	if a.Roles.Role(cur.SpaceID) < authz.Admin {
		return ErrForbidden
	}
	sp, err := s.spaces.GetByID(ctx, cur.SpaceID)
	if err != nil {
		return ErrNotFound
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	locked, err := fetchAny(ctx, tx, a, id, true)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM documents WHERE id = $1`, id); err != nil {
		return err
	}
	// The title stays in the log of team spaces (the entry itself is gone); personal
	// spaces keep no details.
	if err := record(ctx, tx, a, "delete", sp, id, map[string]any{"title": locked.Title}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
