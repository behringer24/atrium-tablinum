package collections

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/behringer24/atrium-tablinum/internal/docs"
)

// ExplainQuery returns the plan the database makes for the page query of q, planned with its values
// like every query, with sequential scans discouraged: it shows which index the planner can use.
func (s *Store) ExplainQuery(ctx context.Context, a docs.Actor, id uuid.UUID, q Query) (string, error) {
	c, err := s.Get(ctx, a, id)
	if err != nil {
		return "", err
	}
	p, err := s.planPage(c, a, q)
	if err != nil {
		return "", err
	}
	var lines []string
	err = s.readTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL enable_seqscan = off"); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "EXPLAIN "+p.sql, p.args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var l string
			if err := rows.Scan(&l); err != nil {
				return err
			}
			lines = append(lines, l)
		}
		return rows.Err()
	})
	return strings.Join(lines, "\n"), err
}
