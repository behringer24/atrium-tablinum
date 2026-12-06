package mcpserver

import (
	"strings"
	"testing"

	"github.com/behringer24/atrium-tablinum/internal/authz"
)

// update_knowledge with edits changes parts of the content by exact replacements, with the same
// rights, approval, version check and secret filter as a complete update.
func TestUpdateKnowledgeEdits(t *testing.T) {
	e := setup(t, 0)
	anna := e.session(t, "anna@x.de")
	const start = "Alpha one.\n\nBeta two.\n\nGamma three."
	id := e.mustCall(t, anna, "store_knowledge", map[string]any{"title": "Edits", "content": start})["id"].(string)
	content := func() (string, float64) {
		t.Helper()
		got := e.mustCall(t, anna, "get_knowledge", map[string]any{"id": id})
		return got["content"].(string), got["version"].(float64)
	}
	edit := func(old, new string) map[string]any { return map[string]any{"old_text": old, "new_text": new} }

	refused := map[string]struct {
		args map[string]any
		want string
	}{
		"without expected_version": {map[string]any{"edits": []any{edit("Beta", "B")}}, "edits need expected_version"},
		"with content as well":     {map[string]any{"edits": []any{edit("Beta", "B")}, "content": "x", "expected_version": 1}, "either the complete content or edits"},
		"an old text not found":    {map[string]any{"edits": []any{edit("Beta", "B"), edit("Delta", "D")}, "expected_version": 1}, "edit 2: the old text does not occur"},
		"an ambiguous old text":    {map[string]any{"edits": []any{edit("a t", "x")}, "expected_version": 1}, "occurs 2 times"},
		"a stale version":          {map[string]any{"edits": []any{edit("Beta", "B")}, "expected_version": 7}, "expected_version=1"},
		"a secret":                 {map[string]any{"edits": []any{edit("Beta two.", "Beta token ghp_"+strings.Repeat("a1B2", 9)+".")}, "expected_version": 1}, "Content rejected"},
	}
	for name, c := range refused {
		c.args["id"] = id
		if _, msg := e.call(t, anna, "update_knowledge", c.args); !strings.Contains(msg, c.want) {
			t.Errorf("%s: want %q, got %q", name, c.want, msg)
		}
	}
	if got, v := content(); got != start || v != 1 {
		t.Fatalf("a refused edit changed the entry: v%v %q", v, got)
	}

	// Several edits in one call, together with a new title: one new version, nothing else touched.
	up := e.mustCall(t, anna, "update_knowledge", map[string]any{"id": id, "expected_version": 1, "title": "Edited",
		"edits": []any{edit("Beta two.", "Beta 2."), edit("\n\nGamma three.", "")}})
	if up["version"].(float64) != 2 || up["title"] != "Edited" {
		t.Fatalf("edit: %v", up)
	}
	if got, _ := content(); got != "Alpha one.\n\nBeta 2." {
		t.Errorf("content after edits: %q", got)
	}
	if _, msg := e.call(t, anna, "update_knowledge", map[string]any{"id": id, "expected_version": 2, "edits": []any{}}); !strings.Contains(msg, "Nothing to change") {
		t.Errorf("empty edits: %q", msg)
	}

	// Rights and approval are those of a complete update.
	e.team(t, "legal", "Legal", true, map[string]authz.Role{"cora@x.de": authz.Curator, "otto@x.de": authz.Author, "rita@x.de": authz.Reader})
	cora, otto, rita := e.session(t, "cora@x.de"), e.session(t, "otto@x.de"), e.session(t, "rita@x.de")
	rid := e.mustCall(t, cora, "store_knowledge", map[string]any{"title": "Contract template", "content": "Term: 12 months.\n\nNotice: 3 months.", "space": "legal"})["id"].(string)
	e.mustCall(t, cora, "review_knowledge", map[string]any{"id": rid, "decision": "approve", "confirm": true})
	approved := e.mustCall(t, cora, "get_knowledge", map[string]any{"id": rid})
	if approved["status"] != "approved" {
		t.Fatalf("template not approved: %v", approved["status"])
	}
	args := map[string]any{"id": rid, "expected_version": approved["version"], "edits": []any{edit("12 months", "24 months")}}
	if _, msg := e.call(t, rita, "update_knowledge", args); msg == "" {
		t.Error("a reader edited an entry")
	}
	if _, msg := e.call(t, otto, "update_knowledge", args); !strings.Contains(msg, "do not have permission") {
		t.Errorf("an author edited somebody else's entry: %q", msg)
	}
	up = e.mustCall(t, cora, "update_knowledge", args)
	if up["version"].(float64) != approved["version"].(float64)+1 || up["status"] != "approved" {
		t.Errorf("curator edit: %v", up)
	}
	if got := e.mustCall(t, cora, "get_knowledge", map[string]any{"id": rid})["content"]; got != "Term: 24 months.\n\nNotice: 3 months." {
		t.Errorf("content after the curator's edit: %q", got)
	}
	// The audit entry of a team space counts the edits (a personal space keeps no details).
	if n := queryCount(t, e, `SELECT count(*) FROM audit_log WHERE action = 'update' AND (details->>'edits')::int = 1`); n != 1 {
		t.Errorf("audit entries with the number of edits: %d", n)
	}

	// An author's own draft stays a draft when edited; once approved, only curators change it.
	draft := e.mustCall(t, otto, "store_knowledge", map[string]any{"title": "Draft clause", "content": "Clause A.\n\nClause B.", "space": "legal", "force": true})
	did, _ := draft["id"].(string)
	if did == "" {
		t.Fatalf("store of the draft: %v", draft)
	}
	if up := e.mustCall(t, otto, "update_knowledge", map[string]any{"id": did, "expected_version": 1,
		"edits": []any{edit("Clause B.", "Clause B, revised.")}}); up["status"] != "draft" || up["version"].(float64) != 2 {
		t.Errorf("author edit of the own draft: %v", up)
	}
	e.mustCall(t, cora, "review_knowledge", map[string]any{"id": did, "decision": "approve", "confirm": true})
	v := e.mustCall(t, otto, "get_knowledge", map[string]any{"id": did})["version"]
	if _, msg := e.call(t, otto, "update_knowledge", map[string]any{"id": did, "expected_version": v,
		"edits": []any{edit("Clause A.", "Clause A, changed.")}}); !strings.Contains(msg, "only be changed by curators") {
		t.Errorf("an author edited the own approved entry in a space with approval: %q", msg)
	}
}
