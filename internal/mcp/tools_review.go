package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/behringer24/atrium-tablinum/internal/docs"
)

// registerCuratorTools adds what only curators (and admins) of a team space need. It lists them
// for everyone; member says whether the caller holds the role, and everyone else gets the compact
// form. The review tools are open to every user at the tool level, because the owner of a personal
// space reviews what others sent them (see package share); docs.Review and skills.Review check the
// role per entry.
func (s *Server) registerCuratorTools(ms *mcp.Server, member bool) {
	addTool(s, ms, "review_knowledge", "Review draft", tierUser, true, s.reviewKnowledge, s.compactFor("review_knowledge", member))
	s.registerCuratorSkillTools(ms, member)
	s.registerEditionTools(ms, tierCurator, member)
}

type reviewIn struct {
	ID       string `json:"id" jsonschema:"ID of the draft"`
	Decision string `json:"decision" jsonschema:"approve = approve, reject = return to the author with a note"`
	Note     string `json:"note,omitempty" jsonschema:"Note for the author; required when returning"`
	Confirm  bool   `json:"confirm,omitempty" jsonschema:"For approve: true only after explicit confirmation by the user"`
}

type reviewOut struct {
	Message  string  `json:"message"`
	Document docInfo `json:"document"`
}

func (s *Server) reviewKnowledge(ctx context.Context, c *call, in reviewIn) (reviewOut, error) {
	id, err := parseID(in.ID)
	if err != nil {
		return reviewOut{}, err
	}
	var approve bool
	switch strings.ToLower(strings.TrimSpace(in.Decision)) {
	case "approve":
		approve = true
	case "reject":
	default:
		return reviewOut{}, userErr("decision must be approve or reject.")
	}
	if approve && !in.Confirm {
		msg := "Approval makes the entry visible to all readers of the space: present the draft to the user, ask for their confirmation and then call again with confirm=true."
		if srcs, err := s.Docs.PendingSources(ctx, c.Actor, id); err == nil && len(srcs) > 0 {
			msg += " This draft is a summary: approving it also archives the entries it replaces (" + titleList(srcs) + "). Tell the user."
		}
		return reviewOut{}, userErr(msg)
	}
	d, err := s.Docs.Review(ctx, c.Actor, docs.ReviewParams{ID: id, Approve: approve, Note: in.Note})
	if err != nil {
		return reviewOut{}, err
	}
	info, err := s.docInfo(ctx, d, false)
	if err != nil {
		return reviewOut{}, err
	}
	msg := "The draft has been approved and is now visible to all readers of the space."
	if d.SourcesArchived > 0 {
		msg += fmt.Sprintf(" The %d entries it replaces were archived (restorable; the relation derived_from remembers them).", d.SourcesArchived)
	}
	if !approve {
		msg = "The draft has been returned with your note. The author sees it on the entry and can revise it, after which it goes back into review."
	}
	return reviewOut{Message: msg, Document: info}, nil
}

// titleList names entries by their titles for a message to the assistant.
func titleList(list []docs.Document) string {
	titles := make([]string, len(list))
	for i, d := range list {
		titles[i] = fmt.Sprintf("%q", d.Title)
	}
	return strings.Join(titles, ", ")
}
