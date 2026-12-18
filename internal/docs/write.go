package docs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/behringer24/atrium-tablinum/internal/audit"
	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/ingest"
	"github.com/behringer24/atrium-tablinum/internal/spaces"
)

const maxSourceLen = 40

type StoreParams struct {
	SpaceID uuid.UUID
	Title   string
	Content string
	Tags    []string
	// Force stores even if very similar entries exist in the space.
	Force bool
	// Draft asks for status draft: a curator of the space has to release the entry before
	// others see it (for example an admin writing for a field outside their own). Only team
	// spaces have drafts. Authors of approval spaces get drafts anyway.
	Draft bool
	// Type is the knowledge type (empty: documentation); rule needs a curator in a team space.
	Type string
	// OwnerID names the responsible person (team spaces only); the caller checked that they are
	// active and can read the space. ReviewDue is the review date.
	OwnerID   *uuid.UUID
	ReviewDue *time.Time
	// Origins are references to the originals the knowledge was taken from (see NormalizeOrigins).
	Origins []Origin
	// Replaces names approved entries of the same space that the new entry sums up (at most MaxReplaces).
	// Without ConfirmReplace nothing is stored and the result lists the entries; with it the summary is
	// stored and the sources are archived in the same transaction, or, when the caller may not archive
	// them all (or the summary is a draft), when a curator approves the draft.
	Replaces       []uuid.UUID
	ConfirmReplace bool

	// syncKey and managedBy are set by Sync only: the stable key of an entry that a tool keeps up to
	// date, and the account of that tool.
	syncKey   string
	managedBy *uuid.UUID
}

// checkMeta applies the rules for type, responsible person and review date of an entry in sp,
// written by an actor with role.
func checkMeta(sp spaces.Space, role authz.Role, typ string, owner *uuid.UUID) error {
	if !ValidType(typ) {
		return errors.Join(ingest.ErrInvalid, errors.New("type must be rule, documentation, recommendation or experience"))
	}
	if typ == TypeRule && sp.Type == "team" && role < authz.Curator {
		return ErrRule
	}
	if owner != nil && sp.Type != "team" {
		return errors.Join(ingest.ErrInvalid, errors.New("a responsible person can be named in team spaces only"))
	}
	return nil
}

// StoreResult holds either the stored document or, when similar entries exist and Force
// was not set, nothing stored and the candidates to ask the user about.
type StoreResult struct {
	Document   *Document
	Duplicates []ingest.Duplicate
	// Replacing lists the entries a summary would replace, when Replaces was set without ConfirmReplace;
	// nothing was stored then.
	Replacing []Document
	// SourcesArchived counts the sources archived with the summary; SourcesPending those that wait for the
	// approval of the draft summary.
	SourcesArchived int
	SourcesPending  int
}

// writableSpace checks that the actor may write to the space and returns it.
func (s *Store) writableSpace(ctx context.Context, a Actor, id uuid.UUID) (spaces.Space, authz.Role, error) {
	role := a.Roles.Role(id)
	if role == authz.None {
		return spaces.Space{}, role, ErrNotFound
	}
	sp, err := s.spaces.GetByID(ctx, id)
	if err != nil {
		return spaces.Space{}, role, ErrNotFound
	}
	// A collection holds records, not entries; its description is written by package collections.
	if sp.Archived || sp.IsCollection() {
		return spaces.Space{}, role, ErrNotFound
	}
	if role < authz.Author {
		return spaces.Space{}, role, ErrForbidden
	}
	return sp, role, nil
}

// statusFor applies the approval rules of concept 7.5 to a new entry; draft is the explicit
// request of the author. In a space with mandatory approval only admins create approved entries
// directly; everybody else, curators included, starts with a draft. A curator releases their own
// draft afterwards with review_knowledge, which is a deliberate step (see Review).
func statusFor(sp spaces.Space, role authz.Role, draft bool) string {
	if sp.Type == "team" && (draft || needsReview(sp, role)) {
		return "draft"
	}
	return "approved"
}

// needsReview: entries that someone below admin brings into a team space with mandatory approval
// (new or moved in) are drafts first.
func needsReview(sp spaces.Space, role authz.Role) bool {
	return sp.Type == "team" && sp.RequireApproval && role < authz.Admin
}

func source(a Actor) string {
	c := strings.ToLower(strings.TrimSpace(a.Client))
	if c == "" {
		return "api"
	}
	if len(c) > maxSourceLen {
		c = c[:maxSourceLen]
	}
	return c
}

// Store saves a new knowledge entry (concept section 10).
func (s *Store) Store(ctx context.Context, a Actor, p StoreParams) (StoreResult, error) {
	sp, role, err := s.writableSpace(ctx, a, p.SpaceID)
	if err != nil {
		return StoreResult{}, err
	}
	if p.Draft && sp.Type == "personal" {
		return StoreResult{}, errors.Join(ingest.ErrInvalid, errors.New("drafts exist only in team spaces"))
	}
	if p.Type == "" {
		p.Type = TypeDocumentation
	}
	if err := checkMeta(sp, role, p.Type, p.OwnerID); err != nil {
		return StoreResult{}, err
	}
	n, err := s.ing.Validate(p.Title, p.Content, p.Tags)
	if err != nil {
		return StoreResult{}, err
	}
	origins, err := NormalizeOrigins(p.Origins)
	if err != nil {
		return StoreResult{}, err
	}
	var srcs []Document
	if len(p.Replaces) > 0 {
		if srcs, err = s.replaceSources(ctx, a, sp, p.Replaces); err != nil {
			return StoreResult{}, err
		}
		if !p.ConfirmReplace {
			return StoreResult{Replacing: srcs}, nil
		}
	}
	if err := s.checkQuota(ctx, sp, 1, int64(len(n.Content))); err != nil {
		return StoreResult{}, err
	}
	prep, err := s.ing.PrepareUpTo(ctx, n.Title, n.Content, s.opt.InlineIndexSections)
	if err != nil {
		return StoreResult{}, err
	}
	if !p.Force {
		dups, err := s.ing.FindDuplicates(ctx, s.pool, a.Scope(), sp.ID, prep, s.opt.DuplicateThreshold, nil)
		if err != nil {
			return StoreResult{}, err
		}
		if len(dups) == 0 {
			// The vector check cannot see entries whose sections are still pending, nor this
			// one's if the embedding service did not answer: compare title and text as well.
			if dups, err = s.ing.FindExactDuplicates(ctx, s.pool, a.Scope(), sp.ID, n.Title, n.Content, nil); err != nil {
				return StoreResult{}, err
			}
		}
		// A summary is very similar to what it replaces; that is no reason to stop.
		dups = withoutSources(dups, srcs)
		if len(dups) > 0 {
			return StoreResult{Duplicates: dups}, nil
		}
	}

	status := statusFor(sp, role, p.Draft)
	// Whoever may not archive the sources stores the summary as a draft; the curator archives them when
	// releasing it. A personal space is always its owner's.
	for _, d := range srcs {
		if status == "approved" && !canArchive(a, sp, role, d) {
			status = "draft"
		}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return StoreResult{}, err
	}
	defer tx.Rollback(ctx)

	var id uuid.UUID
	err = tx.QueryRow(ctx, `
INSERT INTO documents (space_id, kind, title, content, tags, status, author_id, source, updated_by, knowledge_type, owner_id, review_due_at, origins, sync_key, managed_by)
VALUES ($1, 'knowledge', $2, $3, $4, $5, $6, $7, $6, $8, $9, $10, $11, NULLIF($12, ''), $13) RETURNING id`,
		sp.ID, n.Title, n.Content, n.Tags, status, a.User.ID, source(a), p.Type, p.OwnerID, p.ReviewDue, origins, p.syncKey, p.managedBy).Scan(&id)
	if err != nil {
		return StoreResult{}, err
	}
	if err := writeVersion(ctx, tx, id, 1, sp.ID, n.Title, n.Content, n.Tags, status, a.User.ID); err != nil {
		return StoreResult{}, err
	}
	if err := s.ing.ReplaceChunks(ctx, tx, id, prep); err != nil {
		return StoreResult{}, err
	}
	if err := record(ctx, tx, a, "store", sp, id, storeDetails(status, p.Type, len(srcs))); err != nil {
		return StoreResult{}, err
	}
	archived := 0
	if len(srcs) > 0 {
		if archived, err = s.applyReplaces(ctx, tx, a, sp, id, n.Title, srcs, status == "approved"); err != nil {
			return StoreResult{}, err
		}
	}
	if status == "draft" {
		if err := s.noticeDraft(ctx, tx, a, sp, id); err != nil {
			return StoreResult{}, err
		}
	}
	doc, err := fetch(ctx, tx, a, id, false)
	if err != nil {
		return StoreResult{}, err
	}
	doc.IndexPending = prep.Pending
	res := StoreResult{Document: &doc, SourcesArchived: archived}
	if status == "draft" {
		res.SourcesPending = len(srcs)
	}
	return res, tx.Commit(ctx)
}

type UpdateParams struct {
	ID      uuid.UUID
	Title   *string
	Content *string
	Tags    *[]string
	Type    *string
	// ExpectedVersion is the version the caller started from. If it is set and the entry has moved
	// on, nothing is changed and the call fails with a *VersionConflict.
	ExpectedVersion *int
	// OwnerID names a new responsible person, ClearOwner removes the one named; the caller checked
	// that a new person is active and can read the space. ReviewDue and ClearReviewDue likewise.
	OwnerID        *uuid.UUID
	ClearOwner     bool
	ReviewDue      *time.Time
	ClearReviewDue bool
	// Origins replaces the references to the originals; nil leaves them, an empty list removes them.
	Origins *[]Origin
	// Edits change the content by exact replacements instead of passing all of it (see ApplyEdits).
	// They exclude Content and need ExpectedVersion, so that they land in the text the caller read.
	Edits []Edit
}

// Edit replaces one exact piece of the content of an entry; an empty New deletes it.
type Edit struct{ Old, New string }

// MaxEdits is the number of replacements one update may carry.
const MaxEdits = 100

// ApplyEdits applies the edits in order. Each old text must occur exactly once in the content as it
// stands when its edit is applied, so that no edit lands in a place the caller did not mean; if one
// does not, nothing is applied.
func ApplyEdits(content string, edits []Edit) (string, error) {
	if len(edits) > MaxEdits {
		return "", fmt.Errorf("%w: at most %d edits per call, not %d; send the rest in a further call, or the complete content",
			ingest.ErrInvalid, MaxEdits, len(edits))
	}
	for i, e := range edits {
		if e.Old == "" {
			return "", fmt.Errorf("%w: edit %d has no old text. Nothing was saved", ingest.ErrInvalid, i+1)
		}
		switch n := occurrences(content, e.Old); n {
		case 1:
			content = strings.Replace(content, e.Old, e.New, 1)
		case 0:
			return "", fmt.Errorf("%w: edit %d: the old text does not occur in the entry (as it stands after the edits before it). "+
				"Nothing was saved. Copy the old text exactly from the current content (get_knowledge), with its spaces and line breaks",
				ingest.ErrInvalid, i+1)
		default:
			return "", fmt.Errorf("%w: edit %d: the old text occurs %d times in the entry. Nothing was saved. "+
				"Include more of the surrounding text so that it occurs exactly once", ingest.ErrInvalid, i+1, n)
		}
	}
	return content, nil
}

// occurrences counts where sub starts in s, overlapping ones included: "aa" occurs twice in "aaa",
// and replacing it there would be ambiguous.
func occurrences(s, sub string) int {
	n := 0
	for i := strings.Index(s, sub); i >= 0; {
		n++
		next := strings.Index(s[i+1:], sub)
		if next < 0 {
			break
		}
		i += 1 + next
	}
	return n
}

// VersionConflict is the error of an update that started from an outdated version. It matches
// ErrConflict, and its message tells the caller what to do.
type VersionConflict struct{ Expected, Current int }

func (e *VersionConflict) Error() string {
	return fmt.Sprintf("the entry is at version %d, not %d: somebody changed it in the meantime. "+
		"Nothing was saved. Load the entry again (get_knowledge), merge your change into the current text, "+
		"and call again with expected_version=%d.", e.Current, e.Expected, e.Current)
}

func (e *VersionConflict) Is(target error) bool { return target == ErrConflict }

// metaOnly reports whether p changes only the responsible person, the review date or the origins:
// none of them says anything new about the content, so no version is written and the entry is not re-indexed.
func (p UpdateParams) metaOnly() bool {
	return p.Title == nil && p.Content == nil && p.Tags == nil && p.Type == nil && len(p.Edits) == 0
}

// canEdit: own entries need author, foreign entries need curator.
func canEdit(a Actor, d Document) error {
	role := a.Roles.Role(d.SpaceID)
	switch {
	case role == authz.None:
		return ErrNotFound
	case role >= authz.Curator, role >= authz.Author && d.AuthorID == a.User.ID:
		return nil
	}
	return ErrForbidden
}

// checkManaged refuses a change by anybody but the account that keeps the entry up to date.
func checkManaged(a Actor, d Document) error {
	if d.ManagedBy != nil && *d.ManagedBy != a.User.ID {
		return ErrManaged
	}
	return nil
}

// Update replaces title, content, tags and/or type, re-indexes the entry if its text changed, and
// sets or clears the responsible person and the review date. A change of only the latter two
// writes no version.
func (s *Store) Update(ctx context.Context, a Actor, p UpdateParams) (Document, error) {
	cur, err := fetch(ctx, s.pool, a, p.ID, false)
	if err != nil {
		return Document{}, err
	}
	if cur.Kind != "knowledge" {
		return Document{}, errors.Join(ingest.ErrInvalid, errors.New("handoffs are not changed through update_knowledge"))
	}
	if err := canEdit(a, cur); err != nil {
		return Document{}, err
	}
	if err := checkManaged(a, cur); err != nil {
		return Document{}, err
	}
	sp, role, err := s.writableSpace(ctx, a, cur.SpaceID)
	if err != nil {
		return Document{}, err
	}
	// A binding rule is the curators' business, whatever is changed about it.
	if cur.Type == TypeRule && sp.Type == "team" && role < authz.Curator {
		return Document{}, ErrRule
	}
	if len(p.Edits) > 0 {
		switch {
		case p.Content != nil:
			return Document{}, fmt.Errorf("%w: pass either the complete content or edits, not both", ingest.ErrInvalid)
		case p.ExpectedVersion == nil:
			return Document{}, fmt.Errorf("%w: edits need expected_version, the version of the entry you loaded, "+
				"so that they change the text you read", ingest.ErrInvalid)
		}
	}
	if p.ExpectedVersion != nil && *p.ExpectedVersion != cur.Version {
		return Document{}, &VersionConflict{Expected: *p.ExpectedVersion, Current: cur.Version}
	}

	title, content, tags, typ := cur.Title, cur.Content, cur.Tags, cur.Type
	if p.Title != nil {
		title = *p.Title
	}
	if p.Content != nil {
		content = *p.Content
	}
	if len(p.Edits) > 0 {
		if content, err = ApplyEdits(cur.Content, p.Edits); err != nil {
			return Document{}, err
		}
	}
	if p.Tags != nil {
		tags = *p.Tags
	}
	if p.Type != nil {
		typ = *p.Type
	}
	owner, reviewDue := cur.OwnerID, cur.ReviewDue
	if p.OwnerID != nil || p.ClearOwner {
		owner = p.OwnerID
	}
	if p.ReviewDue != nil || p.ClearReviewDue {
		reviewDue = p.ReviewDue
	}
	origins := cur.Origins
	if p.Origins != nil {
		if origins, err = NormalizeOrigins(*p.Origins); err != nil {
			return Document{}, err
		}
	}
	if err := checkMeta(sp, role, typ, p.OwnerID); err != nil {
		return Document{}, err
	}
	n, err := s.ing.Validate(title, content, tags)
	if err != nil {
		return Document{}, err
	}

	status := cur.Status
	if cur.Status == "rejected" {
		status = "draft" // a revised rejected entry goes back to review
	}
	if sp.Type == "team" && sp.RequireApproval && role < authz.Curator {
		if cur.Status == "approved" {
			return Document{}, ErrNeedsApproval
		}
		status = "draft" // an author revising their own draft or rejected entry
	}
	if p.metaOnly() {
		return s.updateMeta(ctx, a, sp, cur, owner, reviewDue, origins)
	}
	if delta := int64(len(n.Content) - len(cur.Content)); delta > 0 {
		if err := s.checkQuota(ctx, sp, 0, delta); err != nil {
			return Document{}, err
		}
	}
	// The index depends on title and content only; tags and type need no new embeddings.
	reindex := n.Title != cur.Title || n.Content != cur.Content
	var prep ingest.Prepared
	if reindex {
		if prep, err = s.ing.PrepareUpTo(ctx, n.Title, n.Content, s.opt.InlineIndexSections); err != nil {
			return Document{}, err
		}
	}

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
	if _, err := tx.Exec(ctx, `UPDATE documents SET title = $2, content = $3, tags = $4, status = $5,
		review_note = CASE WHEN $5 = 'draft' THEN NULL ELSE review_note END,
		version = $6, updated_at = now(), updated_by = $7, knowledge_type = $8, owner_id = $9, review_due_at = $10, origins = $11 WHERE id = $1`,
		p.ID, n.Title, n.Content, n.Tags, status, version, a.User.ID, typ, owner, reviewDue, origins); err != nil {
		return Document{}, err
	}
	if err := writeVersion(ctx, tx, p.ID, version, sp.ID, n.Title, n.Content, n.Tags, status, a.User.ID); err != nil {
		return Document{}, err
	}
	if reindex {
		if err := s.ing.ReplaceChunks(ctx, tx, p.ID, prep); err != nil {
			return Document{}, err
		}
	}
	details := map[string]any{"version": version}
	if typ != cur.Type {
		details["type"] = typ
	}
	if len(p.Edits) > 0 {
		details["edits"] = len(p.Edits)
	}
	if err := record(ctx, tx, a, "update", sp, p.ID, details); err != nil {
		return Document{}, err
	}
	if status == "draft" && cur.Status != "draft" { // a returned entry that was revised goes back to review
		if err := s.noticeDraft(ctx, tx, a, sp, p.ID); err != nil {
			return Document{}, err
		}
	}
	doc, err := fetch(ctx, tx, a, p.ID, false)
	if err != nil {
		return Document{}, err
	}
	doc.IndexPending = prep.Pending
	return doc, tx.Commit(ctx)
}

// Archive hides an entry from reading and search. The text stays for versions/restore.
func (s *Store) Archive(ctx context.Context, a Actor, id uuid.UUID) error {
	cur, err := fetch(ctx, s.pool, a, id, false)
	if err != nil {
		return err
	}
	if err := canEdit(a, cur); err != nil {
		return err
	}
	sp, role, err := s.writableSpace(ctx, a, cur.SpaceID)
	if err != nil {
		return err
	}
	// Like changing or moving, taking an approved entry away from the readers of a space with
	// approval is for curators: an author's own draft or returned entry is theirs to archive.
	if cur.Status == "approved" && sp.Type == "team" && sp.RequireApproval && role < authz.Curator {
		return ErrNeedsApproval
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	locked, err := fetch(ctx, tx, a, id, true)
	if err != nil {
		return err
	}
	if locked.Status == "approved" && sp.Type == "team" && sp.RequireApproval && role < authz.Curator {
		return ErrNeedsApproval // it was approved between the two reads
	}
	version := locked.Version + 1
	if _, err := tx.Exec(ctx, `UPDATE documents SET status = 'archived', version = $2, updated_at = now(), updated_by = $3
		WHERE id = $1`, id, version, a.User.ID); err != nil {
		return err
	}
	if err := writeVersion(ctx, tx, id, version, sp.ID, locked.Title, locked.Content, locked.Tags, "archived", a.User.ID); err != nil {
		return err
	}
	if err := record(ctx, tx, a, "archive", sp, id, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Unarchive brings an archived entry back with the status it had before. Whoever may
// archive an entry may restore it. In an approval space an author's restored entry goes
// back to review, so the archive is no way around the release.
func (s *Store) Unarchive(ctx context.Context, a Actor, id uuid.UUID) (Document, error) {
	cur, err := fetchAny(ctx, s.pool, a, id, false)
	if err != nil {
		return Document{}, err
	}
	if cur.Kind != "knowledge" || cur.Status != "archived" {
		return Document{}, errors.Join(ingest.ErrInvalid, errors.New("the entry is not archived"))
	}
	if err := canEdit(a, cur); err != nil {
		return Document{}, err
	}
	sp, role, err := s.writableSpace(ctx, a, cur.SpaceID)
	if err != nil {
		return Document{}, err
	}
	if err := s.checkQuota(ctx, sp, 1, int64(len(cur.Content))); err != nil {
		return Document{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Document{}, err
	}
	defer tx.Rollback(ctx)
	locked, err := fetchAny(ctx, tx, a, id, true)
	if err != nil {
		return Document{}, err
	}
	if locked.Version != cur.Version || locked.Status != "archived" {
		return Document{}, ErrConflict
	}
	status := "approved"
	if err := tx.QueryRow(ctx, `SELECT status FROM document_versions
		WHERE document_id = $1 AND status <> 'archived' ORDER BY version DESC LIMIT 1`, id).Scan(&status); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Document{}, err
	}
	// Restoring brings back a state that was approved before, so curators keep it; authors go
	// back to review.
	if status == "approved" && sp.Type == "team" && sp.RequireApproval && role < authz.Curator {
		status = "draft"
	}
	version := locked.Version + 1
	if _, err := tx.Exec(ctx, `UPDATE documents SET status = $2, review_note = CASE WHEN $2 = 'draft' THEN NULL ELSE review_note END,
		version = $3, updated_at = now(), updated_by = $4 WHERE id = $1`, id, status, version, a.User.ID); err != nil {
		return Document{}, err
	}
	if err := writeVersion(ctx, tx, id, version, sp.ID, locked.Title, locked.Content, locked.Tags, status, a.User.ID); err != nil {
		return Document{}, err
	}
	if status == "draft" {
		if err := s.noticeDraft(ctx, tx, a, sp, id); err != nil {
			return Document{}, err
		}
	}
	if err := record(ctx, tx, a, "unarchive", sp, id, map[string]any{"version": version}); err != nil {
		return Document{}, err
	}
	doc, err := fetch(ctx, tx, a, id, false)
	if err != nil {
		return Document{}, err
	}
	return doc, tx.Commit(ctx)
}

// writeVersion records a state of an entry. The knowledge type is taken from the entry as it is in
// this transaction, so every caller writes the version after changing the entry.
func writeVersion(ctx context.Context, tx pgx.Tx, id uuid.UUID, version int, space uuid.UUID, title, content string, tags []string, status string, by uuid.UUID) error {
	_, err := tx.Exec(ctx, `INSERT INTO document_versions (document_id, version, space_id, title, content, tags, status, changed_by, knowledge_type)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, knowledge_type FROM documents WHERE id = $1`, id, version, space, title, content, tags, status, by)
	return err
}

// record writes an audit event; inside personal spaces it keeps no details.
func record(ctx context.Context, tx pgx.Tx, a Actor, action string, sp spaces.Space, doc uuid.UUID, details map[string]any) error {
	uid, sid, did := a.User.ID, sp.ID, doc
	return audit.Insert(ctx, tx, audit.Event{
		UserID: &uid, Client: source(a), Action: action, SpaceID: &sid, DocumentID: &did,
		Personal: sp.Type == "personal", Details: details,
	})
}

// checkQuota enforces the limits of a space (see package quota): those of its owner in a
// personal space, its own in a team space, each falling back to the runtime and the configured
// defaults. addDocs/addBytes are the growth the pending write causes. The limits are read on
// every call, so a change by an instance admin applies to the next write.
func (s *Store) checkQuota(ctx context.Context, sp spaces.Space, addDocs int, addBytes int64) error {
	if s.opt.Quota == nil {
		return nil
	}
	lim, err := s.opt.Quota.Resolve(ctx, sp)
	if err != nil {
		return err
	}
	maxDocs, maxBytes := lim.Documents, lim.Bytes
	var docs int
	var bytes int64
	err = s.pool.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE kind = 'knowledge'), COALESCE(sum(octet_length(content)), 0)
FROM documents WHERE space_id = $1 AND status <> 'archived' AND (expires_at IS NULL OR expires_at > now())`,
		sp.ID).Scan(&docs, &bytes)
	if err != nil {
		return err
	}
	if maxDocs > 0 && addDocs > 0 && docs+addDocs > maxDocs {
		return errors.Join(ErrQuota, fmt.Errorf("too many entries: the limit of this space is %d (an instance admin can raise it)", maxDocs))
	}
	if maxBytes > 0 && addBytes > 0 && bytes+addBytes > maxBytes {
		return errors.Join(ErrQuota, fmt.Errorf("storage limit reached: this space may hold %d KB (an instance admin can raise it)", maxBytes>>10))
	}
	return nil
}

// handoffExpiry converts a TTL in days to an absolute time.
func handoffExpiry(days int) time.Time { return time.Now().Add(time.Duration(days) * 24 * time.Hour) }

func storeDetails(status, typ string, replaces int) map[string]any {
	d := map[string]any{"status": status, "type": typ}
	if replaces > 0 {
		d["replaces"] = replaces
	}
	return d
}

// withoutSources drops the duplicates that are the sources of a summary.
func withoutSources(dups []ingest.Duplicate, srcs []Document) []ingest.Duplicate {
	if len(srcs) == 0 {
		return dups
	}
	skip := map[uuid.UUID]bool{}
	for _, d := range srcs {
		skip[d.ID] = true
	}
	var out []ingest.Duplicate
	for _, d := range dups {
		if !skip[d.ID] {
			out = append(out, d)
		}
	}
	return out
}
