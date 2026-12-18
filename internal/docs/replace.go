package docs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/ingest"
	"github.com/behringer24/atrium-tablinum/internal/spaces"
)

// MaxReplaces is the number of entries one summary may replace.
const MaxReplaces = 20

// maxSourceTitle is the part of the summary's title that goes into the note of a provenance relation.
const maxSourceTitle = 200

// pendingSource is a source a draft summary is to replace: the entry and the version the summary was
// written from.
type pendingSource struct {
	ID      uuid.UUID `json:"id"`
	Version int       `json:"version"`
}

// replaceSources checks the entries a new summary is to replace and returns them as read now. They must
// be approved entries of the space of the summary that the caller sees, and no tool may keep them up to
// date: replacing across spaces is deliberately not supported.
func (s *Store) replaceSources(ctx context.Context, a Actor, sp spaces.Space, ids []uuid.UUID) ([]Document, error) {
	if len(ids) > MaxReplaces {
		return nil, errors.Join(ingest.ErrInvalid, fmt.Errorf("a summary replaces at most %d entries", MaxReplaces))
	}
	seen := map[uuid.UUID]bool{}
	var out []Document
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		d, err := fetch(ctx, s.pool, a, id, false)
		if err != nil || d.Kind != "knowledge" || d.SpaceID != sp.ID || d.Status != "approved" {
			// One message for every reason, so that it tells nothing about entries the caller does not see.
			return nil, errors.Join(ingest.ErrInvalid, fmt.Errorf("%s is not an approved entry of this space; a summary replaces approved entries of its own space only", id))
		}
		if d.ManagedBy != nil {
			return nil, errors.Join(ingest.ErrInvalid, fmt.Errorf("%s is kept up to date by a tool and cannot be replaced", id))
		}
		out = append(out, d)
	}
	return out, nil
}

// canArchive reports whether the caller may archive the entry: the right to archive (Archive), not
// counting the case that the entry is not approved.
func canArchive(a Actor, sp spaces.Space, role authz.Role, d Document) bool {
	if canEdit(a, d) != nil {
		return false
	}
	return !(sp.Type == "team" && sp.RequireApproval && role < authz.Curator)
}

// archiveReplaced archives a source of a summary in the transaction, unless it changed since it was
// read (another version, no longer approved): such a source is left alone and false is returned.
func (s *Store) archiveReplaced(ctx context.Context, tx pgx.Tx, a Actor, sp spaces.Space, src pendingSource, summary uuid.UUID) (bool, error) {
	locked, err := fetch(ctx, tx, a, src.ID, true)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if locked.Status != "approved" || locked.Version != src.Version || locked.SpaceID != sp.ID {
		return false, nil
	}
	version := locked.Version + 1
	if _, err := tx.Exec(ctx, `UPDATE documents SET status = 'archived', version = $2, updated_at = now(), updated_by = $3
		WHERE id = $1`, src.ID, version, a.User.ID); err != nil {
		return false, err
	}
	if err := writeVersion(ctx, tx, src.ID, version, sp.ID, locked.Title, locked.Content, locked.Tags, "archived", a.User.ID); err != nil {
		return false, err
	}
	return true, record(ctx, tx, a, "archive", sp, src.ID, map[string]any{"replaced_by": summary.String()})
}

// derivedFrom records that the summary was derived from the source. The relation is written by the server
// only (package relations refuses the type for tools); its note is what the archived source carries.
func derivedFrom(ctx context.Context, tx pgx.Tx, a Actor, summary, source uuid.UUID, title string) error {
	if utf8.RuneCountInString(title) > maxSourceTitle {
		title = string([]rune(title)[:maxSourceTitle]) + "..."
	}
	_, err := tx.Exec(ctx, `INSERT INTO relations (source_kind, source_id, type, target_kind, target_id, note, created_by)
		VALUES ('entry', $1, 'derived_from', 'entry', $2, $3, $4) ON CONFLICT DO NOTHING`,
		summary, source, fmt.Sprintf("Summarised in %q", title), a.User.ID)
	return err
}

// applyReplaces writes the provenance of a new summary and, when archive is set, archives its sources in
// the same transaction; otherwise the summary is a draft and keeps the sources for its approval. It
// returns the sources archived.
func (s *Store) applyReplaces(ctx context.Context, tx pgx.Tx, a Actor, sp spaces.Space, summary uuid.UUID, title string, srcs []Document, archive bool) (int, error) {
	archived := 0
	var pending []pendingSource
	for _, d := range srcs {
		if err := derivedFrom(ctx, tx, a, summary, d.ID, title); err != nil {
			return 0, err
		}
		ps := pendingSource{ID: d.ID, Version: d.Version}
		if !archive {
			pending = append(pending, ps)
			continue
		}
		ok, err := s.archiveReplaced(ctx, tx, a, sp, ps, summary)
		if err != nil {
			return 0, err
		}
		if ok {
			archived++
		}
	}
	if len(pending) > 0 {
		raw, err := json.Marshal(pending)
		if err != nil {
			return 0, err
		}
		if _, err := tx.Exec(ctx, `UPDATE documents SET replaces = $2 WHERE id = $1`, summary, raw); err != nil {
			return 0, err
		}
	}
	return archived, nil
}

// releaseReplaces archives the sources a draft summary waited to replace, when a curator approves it, and
// forgets them. A source that changed since the summary was written is left alone.
func (s *Store) releaseReplaces(ctx context.Context, tx pgx.Tx, a Actor, sp spaces.Space, summary uuid.UUID) (int, error) {
	var raw []byte
	if err := tx.QueryRow(ctx, `SELECT replaces FROM documents WHERE id = $1`, summary).Scan(&raw); err != nil {
		return 0, err
	}
	if len(raw) == 0 {
		return 0, nil
	}
	var pending []pendingSource
	if err := json.Unmarshal(raw, &pending); err != nil {
		return 0, err
	}
	archived := 0
	for _, ps := range pending {
		ok, err := s.archiveReplaced(ctx, tx, a, sp, ps, summary)
		if err != nil {
			return 0, err
		}
		if ok {
			archived++
		}
	}
	_, err := tx.Exec(ctx, `UPDATE documents SET replaces = NULL WHERE id = $1`, summary)
	return archived, err
}

// PendingSources lists the entries a draft summary would archive when it is approved, as far as the actor
// sees them and they are still unchanged. Nothing for any other entry.
func (s *Store) PendingSources(ctx context.Context, a Actor, id uuid.UUID) ([]Document, error) {
	if _, err := fetch(ctx, s.pool, a, id, false); err != nil {
		return nil, err
	}
	var raw []byte
	if err := s.pool.QueryRow(ctx, `SELECT replaces FROM documents WHERE id = $1`, id).Scan(&raw); err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}
	var pending []pendingSource
	if err := json.Unmarshal(raw, &pending); err != nil {
		return nil, err
	}
	var out []Document
	for _, ps := range pending {
		if d, err := fetch(ctx, s.pool, a, ps.ID, false); err == nil && d.Status == "approved" && d.Version == ps.Version {
			out = append(out, d)
		}
	}
	return out, nil
}
