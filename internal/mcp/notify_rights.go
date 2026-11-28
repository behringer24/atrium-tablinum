package mcpserver

import (
	"context"
	"log/slog"

	"github.com/google/uuid"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/notify"
	"github.com/behringer24/atrium-tablinum/internal/spaces"
)

// directRole is the role a user holds through their own entry in a space (not through a group, the default
// role or a space above), authz.None if there is none.
func (s *Server) directRole(ctx context.Context, space, user uuid.UUID) authz.Role {
	ms, err := s.Spaces.Members(ctx, space)
	if err != nil {
		return authz.None
	}
	for _, m := range ms {
		if m.PrincipalType == spaces.PrincipalUser && m.PrincipalID == user {
			return m.Role
		}
	}
	return authz.None
}

// noticeRole tells a person that their entry in a space was added, changed or removed (docs/design/notifications.md).
// Entries of groups are not announced: they change the role of many people at once, and each person's role is
// worked out from several entries. The change has been made when this runs, so a failure is logged and not
// returned: the caller must not report an error for a change that happened.
func (s *Server) noticeRole(ctx context.Context, c *call, space uuid.UUID, ptype string, user uuid.UUID, before, after authz.Role) {
	if ptype != spaces.PrincipalUser || before == after {
		return
	}
	var detail string
	switch {
	case before == authz.None:
		detail = "added " + after.String()
	case after == authz.None:
		detail = "removed " + before.String()
	default:
		detail = "changed " + before.String() + " " + after.String()
	}
	s.emitRights(ctx, c, notify.Event{Kind: notify.MemberChanged, SpaceID: &space, RecipientID: &user, Detail: detail})
}

// noticeInstanceAdmin tells the person and the other instance admins that the right was granted or revoked.
func (s *Server) noticeInstanceAdmin(ctx context.Context, c *call, user uuid.UUID, granted bool) {
	detail := "revoked"
	if granted {
		detail = "granted"
	}
	s.emitRights(ctx, c, notify.Event{Kind: notify.InstanceAdminChanged, RecipientID: &user, Detail: detail})
}

func (s *Server) emitRights(ctx context.Context, c *call, ev notify.Event) {
	if s.Notify == nil || s.Pool == nil {
		return
	}
	actor := c.Actor.User.ID
	ev.ActorID = &actor
	if err := s.Notify.Emit(ctx, s.Pool, ev); err != nil {
		slog.Error("Notification about a change of rights failed", "event", ev.Kind, "error", err)
	}
}
