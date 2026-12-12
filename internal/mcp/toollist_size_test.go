package mcpserver

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"github.com/behringer24/atrium-tablinum/internal/authz"
)

type toolSize struct {
	name                     string
	all, desc, input, output int
}

type listSize struct {
	tools                      int
	total, desc, input, output int
	rows                       []toolSize
}

// measureToolList reads tools/list as the given user and splits the bytes up.
func measureToolList(t *testing.T, e *env, email string) listSize {
	t.Helper()
	res, err := e.session(t, email).ListTools(e.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out listSize
	for _, tool := range res.Tools {
		all, _ := json.Marshal(tool)
		in, _ := json.Marshal(tool.InputSchema)
		o, _ := json.Marshal(tool.OutputSchema)
		r := toolSize{tool.Name, len(all), len(tool.Description), len(in), len(o)}
		out.rows = append(out.rows, r)
		out.total += r.all
		out.desc += r.desc
		out.input += r.input
		out.output += r.output
	}
	out.tools = len(out.rows)
	sort.Slice(out.rows, func(i, j int) bool { return out.rows[i].all > out.rows[j].all })
	return out
}

// TestToolListSize reports what a client receives for tools/list, per role, split into
// description, input schema and output schema. Run it with -v to see the breakdown. A token is
// roughly three to four bytes of JSON, so the token figure is an estimate (bytes / 3.5).
func TestToolListSize(t *testing.T) {
	e := setup(t, 0)
	e.team(t, "support", "Support", false, map[string]authz.Role{"author@x.de": authz.Author, "cur@x.de": authz.Curator, "spaceadmin@x.de": authz.Admin})

	for _, who := range []struct{ label, email string }{
		{"regular user", "author@x.de"}, {"curator", "cur@x.de"}, {"space admin", "spaceadmin@x.de"}, {"instance admin", "boss@x.de"},
	} {
		m := measureToolList(t, e, who.email)
		t.Logf("%-15s %3d tools %7d bytes (~%d tokens): descriptions %d, input schemas %d, output schemas %d",
			who.label, m.tools, m.total, int(float64(m.total)/3.5), m.desc, m.input, m.output)
		if who.email == "author@x.de" {
			for i, r := range m.rows {
				if i == 10 {
					break
				}
				t.Logf("    %-24s %5d bytes (description %d, input %d, output %d)", r.name, r.all, r.desc, r.input, r.output)
			}
		}
	}
}

// The list is the running cost of every conversation, so it has a budget (bytes of the JSON a
// client receives). Raise it knowingly, with a reason in the changelog.
func TestToolListBudget(t *testing.T) {
	e := setup(t, 0)
	for _, c := range []struct {
		label, email string
		max          int
	}{{"instance admin", "boss@x.de", 87000}} {
		m := measureToolList(t, e, c.email)
		if m.total > c.max {
			t.Errorf("%s: tool list is %d bytes, budget %d (run TestToolListSize -v to see which tools grew)", c.label, m.total, c.max)
		}
	}
	plain := measureToolList(t, e, "author@x.de")
	if plain.total > 60000 {
		t.Errorf("regular user: tool list is %d bytes, budget 60000", plain.total)
	}
	if plain.output > 1000 {
		t.Errorf("output schemas are advertised again (%d bytes)", plain.output)
	}
}

// The advertised schema leaves out the null alternative of optional parameters; a client that
// sends null for one is still understood.
func TestNullForOptionalParametersStillAccepted(t *testing.T) {
	e := setup(t, 0)
	e.team(t, "support", "Support", false, map[string]authz.Role{"author@x.de": authz.Author})
	_, msg := e.call(t, e.session(t, "author@x.de"), "search_knowledge", map[string]any{"query": "anything", "spaces": nil, "tags": nil, "types": nil})
	if strings.Contains(msg, "validating") {
		t.Fatalf("null for an optional list refused: %q", msg)
	}
}
