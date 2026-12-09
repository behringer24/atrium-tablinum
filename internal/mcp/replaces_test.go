package mcpserver

import (
	"strings"
	"testing"

	"github.com/behringer24/atrium-tablinum/internal/authz"
)

func TestStoreKnowledgeReplaces(t *testing.T) {
	e := exportEnv(t)
	e.team(t, "ops", "Ops", false, map[string]authz.Role{"lead@x.de": authz.Admin, "cur@x.de": authz.Curator, "auth@x.de": authz.Author, "rd@x.de": authz.Reader})
	e.team(t, "gov", "Gov", true, map[string]authz.Role{"lead@x.de": authz.Admin, "cur@x.de": authz.Curator, "auth@x.de": authz.Author})
	lead, cur, auth := e.session(t, "lead@x.de"), e.session(t, "cur@x.de"), e.session(t, "auth@x.de")
	put := func(who string, space, title, body string) string {
		return e.mustCall(t, e.session(t, who), "store_knowledge", map[string]any{"title": title, "content": body, "space": space, "force": true})["id"].(string)
	}
	status := func(id string) string {
		var s string
		if err := e.srv.Pool.QueryRow(e.ctx, `SELECT status FROM documents WHERE id = $1`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	a, b, c := put("lead@x.de", "ops", "Hotel limit 2023", "Alpha: 120 euros."), put("lead@x.de", "ops", "Hotel limit 2024", "Alpha: 130 euros."), put("lead@x.de", "ops", "Hotel limit 2025", "Alpha: 140 euros.")
	other := put("lead@x.de", "gov", "Other space", "Beta.")

	// Without confirmation nothing is stored and the entries are listed.
	args := map[string]any{"title": "Hotel limits", "content": "Alpha: 2023 120, 2024 130, 2025 140 euros.", "space": "ops", "replaces": []any{a, b, c}}
	out := e.mustCall(t, lead, "store_knowledge", args)
	if out["result"] != "replace_confirm_needed" || len(out["replacing"].([]any)) != 3 {
		t.Fatalf("unconfirmed: %v", out)
	}
	if n := e.count(t, `SELECT count(*) FROM documents WHERE title = 'Hotel limits'`); n != 0 {
		t.Fatalf("stored without confirmation: %d", n)
	}
	// The summary is very similar to its sources; that is no duplicate warning.
	args["confirm_replace"] = true
	out = e.mustCall(t, lead, "store_knowledge", args)
	sum := out["id"].(string)
	if out["result"] != "stored" || out["status"] != "approved" || !strings.Contains(out["message"].(string), "3 entries it replaces were archived") {
		t.Fatalf("confirmed: %v", out)
	}
	for _, id := range []string{a, b, c} {
		if status(id) != "archived" {
			t.Fatalf("%s is %s", id, status(id))
		}
	}
	if n := e.count(t, `SELECT count(*) FROM relations WHERE type = 'derived_from' AND source_id = $1`, sum); n != 3 {
		t.Fatalf("derived_from: %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM audit_log WHERE action = 'archive' AND details->>'replaced_by' = $1`, sum); n != 3 {
		t.Fatalf("audit: %d", n)
	}

	// The summary lists its sources for those who may restore them; a reader sees none.
	got := otherIDs(t, e, "cur@x.de", map[string]any{"kind": "entry", "id": sum, "type": "derived_from"})
	if len(got) != 3 || !got[a] {
		t.Fatalf("curator sees %v", got)
	}
	if got := otherIDs(t, e, "rd@x.de", map[string]any{"kind": "entry", "id": sum}); len(got) != 0 {
		t.Fatalf("reader sees %v", got)
	}

	// Tools neither add nor remove the type.
	_, msg := e.call(t, lead, "manage_relations", map[string]any{"action": "add", "links": []any{map[string]any{
		"source": map[string]any{"kind": "entry", "id": sum}, "type": "derived_from", "target": map[string]any{"kind": "entry", "id": other}}}})
	if !strings.Contains(msg, "written by Atrium itself") {
		t.Fatalf("add derived_from: %q", msg)
	}
	rel := e.mustCall(t, cur, "list_relations", map[string]any{"kind": "entry", "id": sum})["relations"].([]any)[0].(map[string]any)["id"].(string)
	if _, msg := e.call(t, lead, "manage_relations", map[string]any{"action": "remove", "ids": []any{rel}}); !strings.Contains(msg, "Atrium writes itself") {
		t.Fatalf("remove derived_from: %q", msg)
	}

	// Another space is refused, so is a draft.
	_, msg = e.call(t, lead, "store_knowledge", map[string]any{"title": "x", "content": "y", "space": "ops", "replaces": []any{other}, "confirm_replace": true})
	if !strings.Contains(msg, "approved entry of this space") {
		t.Fatalf("other space: %q", msg)
	}

	// An author may not archive what a colleague wrote: the summary is a draft, and the curator archives
	// the sources when approving it, except one that changed in the meantime.
	d, f := put("lead@x.de", "ops", "Travel rule A", "Alpha rule A."), put("lead@x.de", "ops", "Travel rule B", "Alpha rule B.")
	out = e.mustCall(t, auth, "store_knowledge", map[string]any{"title": "Travel rules", "content": "Alpha rules A and B.", "space": "ops",
		"replaces": []any{d, f}, "confirm_replace": true, "force": true})
	draft := out["id"].(string)
	if out["status"] != "draft" || !strings.Contains(out["message"].(string), "archived when a curator approves") || status(d) != "approved" {
		t.Fatalf("draft: %v", out)
	}
	e.mustCall(t, lead, "update_knowledge", map[string]any{"id": f, "title": "Travel rule B (changed)"})
	_, msg = e.call(t, cur, "review_knowledge", map[string]any{"id": draft, "decision": "approve"})
	if !strings.Contains(msg, "also archives the entries it replaces") {
		t.Fatalf("review prompt: %q", msg)
	}
	out = e.mustCall(t, cur, "review_knowledge", map[string]any{"id": draft, "decision": "approve", "confirm": true})
	if !strings.Contains(out["message"].(string), "The 1 entries it replaces were archived") || status(d) != "archived" || status(f) != "approved" {
		t.Fatalf("approval: %v (%s, %s)", out, status(d), status(f))
	}
	if n := e.count(t, `SELECT count(*) FROM documents WHERE replaces IS NOT NULL`); n != 0 {
		t.Fatalf("replaces not cleared: %d", n)
	}

	// In a space with approval, an author's summary is a draft anyway.
	g := put("lead@x.de", "gov", "Policy 1", "Alpha one.")
	out = e.mustCall(t, auth, "store_knowledge", map[string]any{"title": "Policy summary", "content": "Alpha summary.", "space": "gov", "replaces": []any{g}, "confirm_replace": true, "force": true})
	if out["status"] != "draft" || status(g) != "approved" {
		t.Fatalf("approval space: %v", out)
	}
}
