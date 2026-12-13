package notify

import (
	"context"

	"github.com/google/uuid"
)

// maxReviewNotices bounds the entries one run announces; the rest follow in the next run. A first run on an
// instance that has many overdue entries is thereby spread out, and each person still gets one mail per space.
const maxReviewNotices = 200

// reviews makes an event for every approved entry of a team space whose review date has come and has not
// been announced for that date. The person told is the responsible person while they are active, else the
// curators and admins of the space (see recipientsOf). Entries are marked in the same transaction as the
// event, so a failed run leaves nothing half done and a second run announces nothing twice.
func (s *Service) reviews(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `SELECT d.id, d.space_id, CASE WHEN ou.status = 'active' THEN d.owner_id END
		FROM documents d
		JOIN spaces sp ON sp.id = d.space_id
		LEFT JOIN users ou ON ou.id = d.owner_id
		WHERE d.kind = 'knowledge' AND d.status = 'approved' AND d.review_due_at <= now()
		  AND (d.expires_at IS NULL OR d.expires_at > now())
		  AND d.review_notified_for IS DISTINCT FROM d.review_due_at
		  AND sp.type = 'team' AND sp.status = 'active'
		ORDER BY d.review_due_at, d.id LIMIT $1`, maxReviewNotices)
	if err != nil {
		return err
	}
	type due struct {
		id, space uuid.UUID
		owner     *uuid.UUID
	}
	var list []due
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.id, &d.space, &d.owner); err != nil {
			rows.Close()
			return err
		}
		list = append(list, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, d := range list {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return err
		}
		space, id := d.space, d.id
		if err := s.Emit(ctx, tx, Event{Kind: ReviewDue, SpaceID: &space, SubjectID: &id, SubjectKind: "knowledge", RecipientID: d.owner}); err != nil {
			tx.Rollback(ctx)
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE documents SET review_notified_for = review_due_at WHERE id = $1`, d.id); err != nil {
			tx.Rollback(ctx)
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	}
	return nil
}
