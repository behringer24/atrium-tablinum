package notify

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/users"
)

// mergeWindow is how long an instant notice waits for more of its kind before it is sent as one.
const mergeWindow = time.Minute

// Planned is one delivery a router decided on.
type Planned struct {
	Connection string
	// Recipient is the person a mail goes to; uuid.Nil for a web hook.
	Recipient uuid.UUID
	SendAfter time.Time
}

// RoutedEvent is an event as the router sees it.
type RoutedEvent struct {
	ID        uuid.UUID
	Event     Event
	CreatedAt time.Time
	settings  map[string]Setting
	people    *people
}

// Router decides where an event goes. It knows nothing about sending, and the code that emits events
// knows nothing about routing, so the way events find their connections can change without touching
// either.
type Router interface {
	Route(ctx context.Context, ev RoutedEvent) ([]Planned, error)
}

// globalRouter is the built-in one: every connection an instance admin switched on gets the events
// the admin chose for it; a mail goes to the people the event names by their role.
type globalRouter struct{ s *Service }

func (r globalRouter) Route(ctx context.Context, ev RoutedEvent) ([]Planned, error) {
	var out []Planned
	var recipients []uuid.UUID
	resolved := false
	for _, c := range r.s.inUse() {
		st := ev.settings[c.Name]
		if !st.Enabled || !hasEvent(st.Events, ev.Event.Kind) {
			continue
		}
		at := ev.CreatedAt.Add(mergeWindow)
		if st.Mode == "digest" {
			at = nextDigest(ev.CreatedAt, st.DigestAt)
		}
		if c.Type != "smtp" {
			out = append(out, Planned{Connection: c.Name, SendAfter: at})
			continue
		}
		if !resolved {
			var err error
			if recipients, err = r.s.recipientsOf(ctx, ev); err != nil {
				return nil, err
			}
			resolved = true
		}
		for _, id := range recipients {
			out = append(out, Planned{Connection: c.Name, Recipient: id, SendAfter: at})
		}
	}
	return out, nil
}

func hasEvent(list []Kind, k Kind) bool {
	for _, e := range list {
		if e == k {
			return true
		}
	}
	return false
}

// recipientsOf names the people who get a mail about the event, by their role at this moment. The person
// who caused the event is not told about their own action; locked accounts and service accounts get nothing.
// A role in a team space is told to the person it belongs to only, never to the other members of the space.
func (s *Service) recipientsOf(ctx context.Context, ev RoutedEvent) ([]uuid.UUID, error) {
	var cands []users.User
	switch ev.Event.Kind {
	case DraftApproved, DraftReturned, ItemReceived, MemberChanged:
		if ev.Event.RecipientID == nil {
			return nil, nil
		}
		u, err := s.users.Get(ctx, *ev.Event.RecipientID)
		if err != nil {
			return nil, nil // the account is gone: nobody to tell
		}
		cands = []users.User{u}
	case HealthChanged, TaskFailed:
		for _, u := range ev.people.all {
			if u.InstanceAdmin {
				cands = append(cands, u)
				continue
			}
			if ev.Event.Kind != TaskFailed || ev.Event.SpaceID == nil || !u.Active || u.IsService() {
				continue
			}
			// The task keeps a space or collection up to date: its admins can do something about it.
			roles, err := ev.people.rolesOf(ctx, s, u)
			if err != nil {
				return nil, err
			}
			if roles.Can(*ev.Event.SpaceID, authz.Admin) {
				cands = append(cands, u)
			}
		}
	case InstanceAdminChanged:
		// The person whose right changed, and the other instance admins: a change of who holds the right
		// to administer everything is the one thing none of them should learn by chance.
		if ev.Event.RecipientID != nil {
			if u, err := s.users.Get(ctx, *ev.Event.RecipientID); err == nil {
				cands = append(cands, u)
			}
		}
		for _, u := range ev.people.all {
			if u.InstanceAdmin {
				cands = append(cands, u)
			}
		}
	case ReviewDue:
		if ev.Event.SpaceID == nil {
			return nil, nil
		}
		// The responsible person, if they are still active and may read the space; else the people who care
		// for the space, as for a waiting draft.
		if ev.Event.RecipientID != nil {
			if u, err := s.users.Get(ctx, *ev.Event.RecipientID); err == nil && u.Active {
				if roles, err := ev.people.rolesOf(ctx, s, u); err == nil && roles.Can(*ev.Event.SpaceID, authz.Reader) {
					cands = []users.User{u}
					break
				}
			}
		}
		var err error
		if cands, err = s.curatorsOf(ctx, ev, ReviewDue); err != nil {
			return nil, err
		}
	case DraftWaiting:
		if ev.Event.SpaceID == nil {
			return nil, nil
		}
		var err error
		if cands, err = s.curatorsOf(ctx, ev, DraftWaiting); err != nil {
			return nil, err
		}
	}
	var out []uuid.UUID
	seen := map[uuid.UUID]bool{}
	for _, u := range cands {
		if !u.Active || u.IsService() || u.Email == "" || seen[u.ID] {
			continue
		}
		seen[u.ID] = true
		if ev.Event.ActorID != nil && *ev.Event.ActorID == u.ID {
			continue
		}
		out = append(out, u.ID)
	}
	// What the people chose for themselves. A waiting draft was settled in curatorsOf, with the fallback.
	if ev.Event.Kind != DraftWaiting && ev.Event.Kind != InstanceAdminChanged && len(out) > 0 {
		cs, err := s.choicesOf(ctx, out)
		if err != nil {
			return nil, err
		}
		kept := out[:0]
		for _, id := range out {
			if !cs.off(id, ev.Event.Kind, ev.Event.SpaceID) {
				kept = append(kept, id)
			}
		}
		out = kept
	}
	return out, nil
}

// curatorsOf names the curators and admins of the event's space who are to be told, after what they chose for
// themselves.
func (s *Service) curatorsOf(ctx context.Context, ev RoutedEvent, kind Kind) ([]users.User, error) {
	var cands []users.User
	// The curators and admins of the space. An instance admin is admin of every space without having been
	// made one, and would be told of every draft everywhere; so an instance admin is told only when the space
	// has no admin of its own, all of them then. That also reminds them to name one. An instance admin who is
	// curator or admin of the space by an entry of their own is told like anybody else.
	space := *ev.Event.SpaceID
	var fallback []users.User
	explicitAdmin := false
	for _, u := range ev.people.all {
		if !u.Active || u.IsService() {
			continue
		}
		roles, err := ev.people.rolesOf(ctx, s, u)
		if err != nil {
			return nil, err
		}
		if !roles.Can(space, authz.Curator) {
			continue
		}
		explicit := roles
		if u.InstanceAdmin {
			if explicit, err = s.checker.ExplicitRoles(ctx, u); err != nil {
				return nil, err
			}
		}
		if explicit.Can(space, authz.Admin) && u.Email != "" {
			explicitAdmin = true
		}
		switch {
		case explicit.Can(space, authz.Curator):
			cands = append(cands, u)
		case u.InstanceAdmin:
			fallback = append(fallback, u)
		}
	}
	// What the people chose for themselves comes before the fallback: somebody who switched the space off is
	// not told, and so does not count as the admin who sees the draft.
	cs, err := s.choicesOf(ctx, userIDs(append(append([]users.User{}, cands...), fallback...)))
	if err != nil {
		return nil, err
	}
	keep := func(in []users.User) []users.User {
		var out []users.User
		for _, u := range in {
			if !cs.off(u.ID, kind, &space) {
				out = append(out, u)
			}
		}
		return out
	}
	told := keep(cands)
	if explicitAdmin {
		// An admin of the space by entry exists; it counts only if that admin is told.
		explicitAdmin = false
		for _, u := range told {
			if r, err := ev.people.explicitRoles(ctx, s, u); err == nil && r.Can(space, authz.Admin) && u.Email != "" {
				explicitAdmin = true
			}
		}
	}
	cands = told
	if !explicitAdmin {
		cands = append(cands, keep(fallback)...)
	}
	return cands, nil
}

func userIDs(us []users.User) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(us))
	for _, u := range us {
		out = append(out, u.ID)
	}
	return out
}

// explicitRoles is rolesOf without the role of admin in every space of an instance admin; cached for the run.
func (p *people) explicitRoles(ctx context.Context, s *Service, u users.User) (authz.Roles, error) {
	if !u.InstanceAdmin {
		return p.rolesOf(ctx, s, u)
	}
	if p.explicit == nil {
		p.explicit = map[uuid.UUID]authz.Roles{}
	}
	if r, ok := p.explicit[u.ID]; ok {
		return r, nil
	}
	r, err := s.checker.ExplicitRoles(ctx, u)
	if err != nil {
		return nil, err
	}
	p.explicit[u.ID] = r
	return r, nil
}

// people caches the accounts and their roles for one run of the routing.
type people struct {
	all      []users.User
	roles    map[uuid.UUID]authz.Roles
	explicit map[uuid.UUID]authz.Roles
}

func (p *people) rolesOf(ctx context.Context, s *Service, u users.User) (authz.Roles, error) {
	if r, ok := p.roles[u.ID]; ok {
		return r, nil
	}
	r, err := s.checker.EffectiveRoles(ctx, u)
	if err != nil {
		return nil, err
	}
	p.roles[u.ID] = r
	return r, nil
}
