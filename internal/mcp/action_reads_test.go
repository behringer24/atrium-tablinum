package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type mixedIn struct {
	Action string `json:"action"`
}

func (in mixedIn) readsOnly() bool { return in.Action == "get" }

// A tool that changes things with some of its actions only: the reading ones count against the limit of reads.
func TestReadingActionsDoNotUseUpTheWrites(t *testing.T) {
	saved := editionTools
	t.Cleanup(func() { editionTools = saved })
	editionTools = append(editionTools[:len(editionTools):len(editionTools)], func(s *Server, ms *mcp.Server, group tier) {
		if group == tierUser {
			addTool(s, ms, "ed_mixed", "Edition tool that reads and writes", tierUser, true,
				func(context.Context, *call, mixedIn) (noOut, error) { return noOut{}, nil })
		}
	})
	e := setup(t, 1) // one write a minute
	e.srv.reads = newLimiter(4, e.srv.limiter.window)
	anna := e.session(t, "anna@x.de")
	do := func(action string) string {
		_, msg := e.call(t, anna, "ed_mixed", map[string]any{"action": action})
		return msg
	}
	for i := 0; i < 3; i++ {
		if msg := do("get"); msg != "" {
			t.Fatalf("read %d: %s", i+1, msg)
		}
	}
	if msg := do("set"); msg != "" {
		t.Fatalf("the write after three reads: %s", msg)
	}
	if msg := do("set"); !strings.Contains(msg, "too many write operations") {
		t.Errorf("the second write: %q", msg)
	}
	// Reads go on without a write left, up to the limit of their own.
	if msg := do("get"); msg != "" {
		t.Errorf("the fourth read: %s", msg)
	}
	if msg := do("get"); !strings.Contains(msg, "too many requests") {
		t.Errorf("the fifth read: %q", msg)
	}
}
