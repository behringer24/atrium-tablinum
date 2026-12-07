package docs

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/behringer24/atrium-tablinum/internal/ingest"
)

// The description document of a collection (kind 'collection') is what makes a collection findable by
// search_knowledge. It lives in the collection's own node, so it is visible exactly to those who may
// read the collection. It is written only by package collections, never through the knowledge tools,
// and it describes the collection and its fields, never its records.

// CollectionText is the prepared (validated and embedded) text of a description document. Embedding
// happens before the transaction that writes it.
type CollectionText struct {
	n    ingest.Normalized
	prep ingest.Prepared
}

// PrepareCollectionText validates and embeds the title and text of a description document.
func (s *Store) PrepareCollectionText(ctx context.Context, title, content string) (CollectionText, error) {
	n, err := s.ing.Validate(title, content, []string{"collection"})
	if err != nil {
		return CollectionText{}, err
	}
	prep, err := s.ing.PrepareUpTo(ctx, n.Title, n.Content, s.opt.InlineIndexSections)
	if err != nil {
		return CollectionText{}, err
	}
	return CollectionText{n: n, prep: prep}, nil
}

// PutCollectionDoc writes the description document of the collection node space inside tx: a new
// document when id is nil, else a new version of the document id. It returns the document's id.
func (s *Store) PutCollectionDoc(ctx context.Context, tx pgx.Tx, a Actor, space uuid.UUID, id *uuid.UUID, t CollectionText) (uuid.UUID, error) {
	var (
		docID   uuid.UUID
		version = 1
	)
	if id == nil {
		if err := tx.QueryRow(ctx, `
INSERT INTO documents (space_id, kind, title, content, tags, status, author_id, source, updated_by, knowledge_type)
VALUES ($1, 'collection', $2, $3, $4, 'approved', $5, $6, $5, 'documentation') RETURNING id`,
			space, t.n.Title, t.n.Content, t.n.Tags, a.User.ID, source(a)).Scan(&docID); err != nil {
			return uuid.Nil, err
		}
	} else {
		docID = *id
		if err := tx.QueryRow(ctx, `
UPDATE documents SET title = $2, content = $3, tags = $4, version = version + 1, updated_at = now(), updated_by = $5
WHERE id = $1 AND kind = 'collection' AND space_id = $6 RETURNING version`,
			docID, t.n.Title, t.n.Content, t.n.Tags, a.User.ID, space).Scan(&version); err != nil {
			return uuid.Nil, err
		}
	}
	if err := writeVersion(ctx, tx, docID, version, space, t.n.Title, t.n.Content, t.n.Tags, "approved", a.User.ID); err != nil {
		return uuid.Nil, err
	}
	if err := s.ing.ReplaceChunks(ctx, tx, docID, t.prep); err != nil {
		return uuid.Nil, err
	}
	return docID, nil
}
