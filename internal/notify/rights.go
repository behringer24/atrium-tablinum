package notify

import (
	"fmt"
	"strings"
)

// rightsView is what a mail about a change of roles adds to a section: the role before and after as two
// chips, what the new role means, and what to do when the change is not expected. Such a mail is about who
// may do what, so it opens with a band of its own and says that it is not about content.
type rightsView struct {
	From, To string // the chips; either may be empty
	Meaning  string
	Warn     string
}

// roleMeaning says in a sentence what a role in a team space allows.
func roleMeaning(role string) string {
	switch strings.ToLower(role) {
	case "reader":
		return "A reader can read what is approved in the space."
	case "author":
		return "An author can add and change entries; in a space with approval they start as drafts."
	case "curator":
		return "A curator can review drafts, approve or return them and archive entries."
	case "admin":
		return "An admin can also manage the members and the settings of the space."
	}
	return ""
}

func roleLabel(role string) string {
	if role == "" {
		return ""
	}
	return strings.ToUpper(role[:1]) + role[1:]
}

// applyRights fills the heading and the extra parts of a section for a change of rights. The delivery is
// merged by what happened (its detail), so all its events say the same.
func (sec *section) applyRights(d delivery, space string) {
	where := "a team space"
	if space != "" {
		where = "the space " + space
	}
	f := strings.Fields(d.detail)
	verb := ""
	if len(f) > 0 {
		verb = f[0]
	}
	switch d.kind {
	case MemberChanged:
		v := &rightsView{Warn: "Not expected? Ask an admin of the space."}
		switch verb {
		case "added":
			role := ""
			if len(f) > 1 {
				role = f[1]
			}
			v.To = roleLabel(role)
			v.Meaning = roleMeaning(role)
			sec.Heading = fmt.Sprintf("You were added to %s as %s.", where, v.To)
		case "changed":
			from, to := "", ""
			if len(f) > 2 {
				from, to = f[1], f[2]
			}
			v.From, v.To = roleLabel(from), roleLabel(to)
			v.Meaning = roleMeaning(to)
			sec.Heading = fmt.Sprintf("Your role in %s changed from %s to %s.", where, v.From, v.To)
		default: // removed
			role := ""
			if len(f) > 1 {
				role = f[1]
			}
			v.From, v.To = roleLabel(role), "No role"
			v.Meaning = "You no longer have a role in this space. Unless the space is open to all logged-in users, its entries are no longer visible to you."
			sec.Heading = fmt.Sprintf("You were removed from %s.", where)
		}
		sec.Rights = v
	case InstanceAdminChanged:
		granted := verb == "granted"
		self := len(sec.Items) > 0
		for _, it := range sec.Items {
			if !it.Self {
				self = false
			}
		}
		v := &rightsView{}
		if granted {
			v.To = "Instance admin"
			v.From = "No admin right"
			v.Meaning = "An instance admin is admin in every team space and may use all admin tools. Personal spaces stay closed to everyone but their owner."
		} else {
			v.From = "Instance admin"
			v.To = "No admin right"
			v.Meaning = "Without the right a person is admin only where they were given the role, and can no longer use the admin tools."
		}
		switch {
		case self && len(sec.Items) == 1 && granted:
			sec.Heading = "You were made an instance admin."
			v.Warn = "Not expected? Ask another instance admin."
			sec.Prompt = "What can I do as an instance admin?"
		case self && len(sec.Items) == 1:
			sec.Heading = "Your instance admin right was withdrawn."
			v.Warn = "Not expected? Ask another instance admin."
			sec.Prompt = "Which spaces can I use, and with what role?"
		default:
			n := d.count
			switch {
			case n == 1 && granted && len(sec.Items) == 1:
				sec.Heading = sec.Items[0].Person + " was made an instance admin."
			case n == 1 && len(sec.Items) == 1:
				sec.Heading = "The instance admin right of " + sec.Items[0].Person + " was withdrawn."
			case granted:
				sec.Heading = fmt.Sprintf("%d people were made instance admins.", n)
			default:
				sec.Heading = fmt.Sprintf("The instance admin right of %d people was withdrawn.", n)
			}
			v.Warn = "Not agreed? See who changed it and when: ask your assistant for the audit log."
			sec.Prompt = "Who are the instance admins, and who changed this?"
		}
		sec.Rights = v
	}
}
