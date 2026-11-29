package notify

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

// What a person has switched off for themselves. The notices are evaluated here, whoever wrote the rows: a row
// means "off", no row means "on". Writing the rows is the business of the edition that offers it.

// ChoiceAll is the kind of a choice that switches every notice off.
const ChoiceAll = "*"

// ErrFloor: this notice cannot be switched off.
var ErrFloor = errors.New("a notice about the instance admin right cannot be switched off: it is the signal that the power to administer everything changed hands")

// Choice is one thing a person has switched off: a kind of notice (an event, DailyReport or ChoiceAll), and for a
// waiting draft optionally one space.
type Choice struct {
	Kind  string
	Space *uuid.UUID // nil = every space
}

// ValidChoiceKind reports whether a person may switch off notices of this kind.
func ValidChoiceKind(k string) error {
	switch {
	case k == ChoiceAll || k == string(DailyReport):
		return nil
	case k == string(InstanceAdminChanged):
		return ErrFloor
	case ValidKind(k):
		return nil
	}
	return fmt.Errorf("unknown kind %q", k)
}

// Choices returns what a person has switched off.
func (s *Service) Choices(ctx context.Context, user uuid.UUID) ([]Choice, error) {
	rows, err := s.pool.Query(ctx, `SELECT kind, space_id FROM notification_choices WHERE user_id = $1 ORDER BY kind, created_at`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Choice
	for rows.Next() {
		var c Choice
		if err := rows.Scan(&c.Kind, &c.Space); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Service) checkChoice(ctx context.Context, c Choice) error {
	if err := ValidChoiceKind(c.Kind); err != nil {
		return err
	}
	if c.Space != nil {
		if c.Kind != string(DraftWaiting) {
			return errors.New("a space can be chosen only for waiting drafts")
		}
		if s.spaces != nil {
			sp, err := s.spaces.GetByID(ctx, *c.Space)
			if err != nil || sp.Type != "team" {
				return errors.New("there is no such team space")
			}
		}
	}
	return nil
}

// SetChoice switches a kind of notice off for the person; doing it twice changes nothing.
func (s *Service) SetChoice(ctx context.Context, user uuid.UUID, c Choice) error {
	if err := s.checkChoice(ctx, c); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO notification_choices (user_id, kind, space_id) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, user, c.Kind, c.Space)
	return err
}

// ClearChoice switches a kind of notice on again.
func (s *Service) ClearChoice(ctx context.Context, user uuid.UUID, c Choice) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM notification_choices WHERE user_id = $1 AND kind = $2 AND space_id IS NOT DISTINCT FROM $3`, user, c.Kind, c.Space)
	return err
}

// ResetChoices removes every choice of the person: they are told as the role says.
func (s *Service) ResetChoices(ctx context.Context, user uuid.UUID) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM notification_choices WHERE user_id = $1`, user)
	return err
}

// ChoiceStats counts the people who have switched something off, for the instance admins: how many, never who.
func (s *Service) ChoiceStats(ctx context.Context) (people int, err error) {
	err = s.pool.QueryRow(ctx, `SELECT count(DISTINCT user_id) FROM notification_choices`).Scan(&people)
	return people, err
}

// choiceSet holds the choices of some people for one routing or sending run.
type choiceSet map[uuid.UUID][]Choice

func (s *Service) choicesOf(ctx context.Context, ids []uuid.UUID) (choiceSet, error) {
	out := choiceSet{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT user_id, kind, space_id FROM notification_choices WHERE user_id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var c Choice
		if err := rows.Scan(&id, &c.Kind, &c.Space); err != nil {
			return nil, err
		}
		out[id] = append(out[id], c)
	}
	return out, rows.Err()
}

// off reports whether the person switched off notices of this kind, for this space if it is one. A notice about the
// instance admin right is never switched off.
func (cs choiceSet) off(user uuid.UUID, kind Kind, space *uuid.UUID) bool {
	if kind == InstanceAdminChanged {
		return false
	}
	for _, c := range cs[user] {
		switch {
		case c.Kind == ChoiceAll:
			return true
		case c.Kind != string(kind):
		case c.Space == nil:
			return true
		case space != nil && *c.Space == *space:
			return true
		}
	}
	return false
}
