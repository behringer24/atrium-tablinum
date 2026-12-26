package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/behringer24/atrium-tablinum/internal/users"
)

// Extension hooks. They are filled from init() by an edition that adds to this package; by default
// they stay empty and nothing changes.
var (
	// editionStart run once when the server starts, before it answers the first request (for example to record
	// something of the configuration in the database for a program beside the server).
	editionStart []func(s *Server)
	// editionTools add tools to a server. They are called once for each group of tools that a session's role
	// opens (tierUser, tierCurator, tierSpaceAdmin, tierInstanceAdmin, and tierService for a service
	// account) and register only the tools of that
	// group, so a tool appears exactly for the roles that may call it. Each decides itself whether it
	// applies (for example by looking at s.Edition).
	editionTools []func(s *Server, ms *mcp.Server, group tier)
	// editionDescriptions are the default descriptions of those tools, rendered like the built-in ones
	// (templates, overrides from config).
	editionDescriptions = map[string]string{}
	// editionSupport add named parts to the support bundle.
	editionSupport []func(ctx context.Context, s *Server) (name string, part any, err error)
	// editionOffboarded run when admin_offboard_user has locked an account, and may add to the answer
	// (an edition may add counts and hints). The account is already locked then, so they
	// cannot fail the call.
	editionOffboarded []func(ctx context.Context, s *Server, u users.User, out *offboardOut)
)

// registerEditionTools lets an edition add the tools of one group. member says whether the session
// holds the role of the group: the curator and space admin tools of the core are listed for everyone
// (in a compact form for whoever lacks the role), but an edition tool knows only its group, so it is
// offered to the holders alone and does not turn up in everybody's list.
func (s *Server) registerEditionTools(ms *mcp.Server, group tier, member bool) {
	if !member {
		return
	}
	for _, add := range editionTools {
		add(s, ms, group)
	}
}
