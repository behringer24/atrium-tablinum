package mcpserver

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/spaces"
)

// relationsOf lists the relations of an end and returns them by type, with the label as seen from the end.
func relationsOf(t *testing.T, e *env, email string, args map[string]any) map[string]string {
	t.Helper()
	out := e.mustCall(t, e.session(t, email), "list_relations", args)
	got := map[string]string{}
	for _, r := range out["relations"].([]any) {
		m := r.(map[string]any)
		got[m["type"].(string)] = m["direction"].(string) + " " + m["label"].(string) + " " + m["other"].(map[string]any)["kind"].(string)
	}
	return got
}

// otherIDs lists the relations of an end and returns the ids of their other ends.
func otherIDs(t *testing.T, e *env, email string, args map[string]any) map[string]bool {
	t.Helper()
	got := map[string]bool{}
	for _, r := range e.mustCall(t, e.session(t, email), "list_relations", args)["relations"].([]any) {
		got[r.(map[string]any)["other"].(map[string]any)["id"].(string)] = true
	}
	return got
}

func (e *env) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := e.srv.Pool.QueryRow(e.ctx, sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *env) recordID(t *testing.T, collection, keyField, key string) string {
	t.Helper()
	var id uuid.UUID
	if err := e.srv.Pool.QueryRow(e.ctx, `SELECT o.id FROM collection_objects o JOIN spaces s ON s.id = o.collection_id
WHERE s.slug = $1 AND o.data->>$2 = $3`, collection, keyField, key).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id.String()
}

func TestRelationsEndToEnd(t *testing.T) {
	e := exportEnv(t)
	e.team(t, "sales", "Sales", false, map[string]authz.Role{"lead@x.de": authz.Admin, "deputy@x.de": authz.Admin, "rep@x.de": authz.Author,
		"viewer@x.de": authz.Reader, "counsel@x.de": authz.Reader, "clerk@x.de": authz.Reader, "trainee@x.de": authz.Reader})
	e.team(t, "legal", "Legal", true, map[string]authz.Role{"counsel@x.de": authz.Admin, "clerk@x.de": authz.Curator, "lead@x.de": authz.Reader,
		"trainee@x.de": authz.Author})
	e.team(t, "hr", "HR", false, map[string]authz.Role{"hrboss@x.de": authz.Admin})
	lead, rep, viewer := e.session(t, "lead@x.de"), e.session(t, "rep@x.de"), e.session(t, "viewer@x.de")

	e.mustCall(t, lead, "manage_collection", map[string]any{"action": "create", "space": "sales", "name": "Business partners",
		"fields": partnerFields, "key": []any{"partner_id"}})
	e.mustCall(t, lead, "manage_collection", map[string]any{"action": "create", "space": "sales", "name": "Contacts",
		"fields": []any{map[string]any{"name": "name", "type": "text", "required": true}}, "key": []any{"name"}})
	e.mustCall(t, rep, "write_objects", map[string]any{"collection": "business-partners", "records": []any{
		map[string]any{"data": map[string]any{"partner_id": "P-1", "company_name": "Alpha GmbH"}},
		map[string]any{"data": map[string]any{"partner_id": "P-2", "company_name": "Beta SA"}},
	}})
	e.mustCall(t, rep, "write_objects", map[string]any{"collection": "contacts", "records": []any{map[string]any{"data": map[string]any{"name": "Anna Alpha"}}}})
	strategy := e.mustCall(t, lead, "store_knowledge", map[string]any{"title": "Account strategy Alpha", "content": "Grow the account.", "space": "sales", "force": true})["id"].(string)
	notes := e.mustCall(t, rep, "store_knowledge", map[string]any{"title": "Visit notes Alpha", "content": "Visited in May.", "space": "sales", "force": true})["id"].(string)
	contract := e.mustCall(t, e.session(t, "counsel@x.de"), "store_knowledge", map[string]any{"title": "Framework contract Alpha", "content": "Runs until 2028.", "space": "legal", "force": true})["id"].(string)
	salary := e.mustCall(t, e.session(t, "hrboss@x.de"), "store_knowledge", map[string]any{"title": "Salary bands", "content": "Confidential.", "space": "hr", "force": true})["id"].(string)
	p1 := map[string]any{"kind": "record", "collection": "business-partners", "key": map[string]any{"partner_id": "P-1"}}
	p2 := map[string]any{"kind": "record", "id": e.recordID(t, "business-partners", "partner_id", "P-2")}
	anna := map[string]any{"kind": "record", "collection": "contacts", "key": map[string]any{"name": "Anna Alpha"}}
	entry := func(id string) map[string]any { return map[string]any{"kind": "entry", "id": id} }
	link := func(src map[string]any, typ string, tgt map[string]any) map[string]any {
		return map[string]any{"source": src, "type": typ, "target": tgt}
	}

	// An author links records of a collection they write and their own entry.
	add := map[string]any{"action": "add", "links": []any{
		link(anna, "contact_of", p1),
		map[string]any{"source": entry(notes), "type": "describes", "target": p1, "note": "Notes of the visit in May"},
		link(p1, "related_to", p2),
	}}
	out := e.mustCall(t, rep, "manage_relations", add)
	if len(out["added"].([]any)) != 3 || out["existing"] != nil {
		t.Fatalf("add: %v", out)
	}
	first := out["added"].([]any)[0].(map[string]any)
	if first["source"].(map[string]any)["title"] != "Anna Alpha" || first["target"].(map[string]any)["collection"] != "business-partners" ||
		first["target"].(map[string]any)["space"] != "Sales" {
		t.Fatalf("refs: %v", first)
	}
	// Adding again, also a symmetric one the other way round, changes nothing.
	again := e.mustCall(t, rep, "manage_relations", map[string]any{"action": "add", "links": []any{link(anna, "contact_of", p1), link(p2, "related_to", p1)}})
	if again["added"] != nil || len(again["existing"].([]any)) != 2 {
		t.Fatalf("again: %v", again)
	}
	if n := e.count(t, `SELECT count(*) FROM relations`); n != 3 {
		t.Fatalf("relations: %d", n)
	}

	// Rights at the source.
	refusals := []struct {
		who  string
		args map[string]any
		want string
	}{
		{"viewer@x.de", map[string]any{"action": "add", "links": []any{link(p2, "belongs_to", p1)}}, "records are linked by those who may write records"},
		{"rep@x.de", map[string]any{"action": "add", "links": []any{link(entry(strategy), "describes", p1)}}, "entries are linked by the curators of their space and by their authors"},
		{"trainee@x.de", map[string]any{"action": "add", "links": []any{link(entry(contract), "contract_of", p1)}}, "in a space with mandatory approval only its curators and admins link entries"},
		{"rep@x.de", map[string]any{"action": "add", "links": []any{link(p1, "describes", p1)}}, "two different ends"},
		{"rep@x.de", map[string]any{"action": "add", "links": []any{link(p1, "knows", p2)}}, `"knows" is no relation type`},
	}
	for _, c := range refusals {
		if _, msg := e.call(t, e.session(t, c.who), "manage_relations", c.args); !strings.Contains(msg, c.want) {
			t.Errorf("%s %v: %q, want %q", c.who, c.args, msg, c.want)
		}
	}
	// A curator of the approval space links its entry to a record they can read: who may approve may link.
	e.mustCall(t, e.session(t, "clerk@x.de"), "manage_relations", map[string]any{"action": "add", "links": []any{link(entry(contract), "contract_of", p1)}})
	// The admin of sales links an entry to the contract in legal, which they read.
	e.mustCall(t, lead, "manage_relations", map[string]any{"action": "add", "links": []any{link(entry(strategy), "evidence_for", entry(contract))}})

	// No leak: an entry the caller cannot read is reported exactly like one that does not exist.
	_, hidden := e.call(t, rep, "manage_relations", map[string]any{"action": "add", "links": []any{link(entry(notes), "related_to", entry(salary))}})
	missing := uuid.NewString()
	_, none := e.call(t, rep, "manage_relations", map[string]any{"action": "add", "links": []any{link(entry(notes), "related_to", entry(missing))}})
	if strings.ReplaceAll(hidden, salary, "X") != strings.ReplaceAll(none, missing, "X") || !strings.Contains(none, "was not found") {
		t.Fatalf("leak: %q vs %q", hidden, none)
	}
	if _, msg := e.call(t, rep, "list_relations", map[string]any{"kind": "entry", "id": salary}); msg != "not found" {
		t.Fatalf("list hidden: %q", msg)
	}

	// Both directions, each seen from its end; what starts in a space the caller cannot read is not there.
	want := map[string]string{"contact_of": "in has contact record", "describes": "in is described by entry", "related_to": "out is related to record"}
	if got := relationsOf(t, e, "rep@x.de", p1); len(got) != 3 || got["contact_of"] != want["contact_of"] || got["describes"] != want["describes"] || got["related_to"] != want["related_to"] {
		t.Fatalf("rep sees %v", got)
	}
	if got := relationsOf(t, e, "lead@x.de", p1); len(got) != 4 || got["contract_of"] != "in has contract entry" {
		t.Fatalf("lead sees %v", got)
	}
	if got := relationsOf(t, e, "rep@x.de", anna); got["contact_of"] != "out is contact of record" {
		t.Fatalf("anna: %v", got)
	}
	if got := relationsOf(t, e, "lead@x.de", map[string]any{"kind": "record", "id": e.recordID(t, "business-partners", "partner_id", "P-1"), "direction": "out"}); len(got) != 1 {
		t.Fatalf("out only: %v", got)
	}
	page := e.mustCall(t, lead, "list_relations", map[string]any{"kind": "record", "collection": "business-partners", "key": map[string]any{"partner_id": "P-1"}, "limit": 2})
	if len(page["relations"].([]any)) != 2 || page["next_cursor"] == nil {
		t.Fatalf("page 1: %v", page)
	}
	page2 := e.mustCall(t, lead, "list_relations", map[string]any{"kind": "record", "collection": "business-partners", "key": map[string]any{"partner_id": "P-1"}, "limit": 2, "cursor": page["next_cursor"]})
	if len(page2["relations"].([]any)) != 2 || page2["next_cursor"] != nil {
		t.Fatalf("page 2: %v", page2)
	}

	// A relation may start in a personal space and point to team content, never the other way, also not
	// for the symmetric type.
	mine := e.mustCall(t, rep, "store_knowledge", map[string]any{"title": "My view on Alpha", "content": "Private.", "space": "my personal space", "force": true})["id"].(string)
	mine2 := e.mustCall(t, rep, "store_knowledge", map[string]any{"title": "My plan", "content": "Private too.", "space": "my personal space", "force": true})["id"].(string)
	e.mustCall(t, rep, "manage_relations", map[string]any{"action": "add", "links": []any{link(entry(mine), "describes", p1)}})
	for _, l := range []map[string]any{link(entry(notes), "describes", entry(mine)), link(entry(notes), "related_to", entry(mine))} {
		if _, msg := e.call(t, rep, "manage_relations", map[string]any{"action": "add", "links": []any{l}}); !strings.Contains(msg, "name the personal end as the source") {
			t.Fatalf("team to personal %v: %q", l["type"], msg)
		}
	}
	e.mustCall(t, rep, "manage_relations", map[string]any{"action": "add", "links": []any{link(entry(mine), "related_to", entry(mine2))}})
	// Only the owner sees the link from their notes; for everybody else it does not exist.
	if !otherIDs(t, e, "rep@x.de", p1)[mine] {
		t.Fatal("the owner does not see the link from their notes")
	}
	if otherIDs(t, e, "lead@x.de", p1)[mine] {
		t.Fatal("the lead sees a link from a personal space")
	}
	if _, msg := e.call(t, lead, "list_relations", map[string]any{"kind": "entry", "id": mine}); msg != "not found" {
		t.Fatalf("lead lists the personal entry: %q", msg)
	}

	// An archived collection takes its relations out of sight, and back when it is restored.
	e.mustCall(t, lead, "manage_collection", map[string]any{"action": "archive", "collection": "contacts"})
	if got := relationsOf(t, e, "lead@x.de", p1); got["contact_of"] != "" {
		t.Fatalf("archived contact still listed: %v", got)
	}
	e.mustCall(t, lead, "manage_collection", map[string]any{"action": "unarchive", "collection": "contacts"})
	if got := relationsOf(t, e, "lead@x.de", p1); got["contact_of"] == "" {
		t.Fatalf("restored contact missing: %v", got)
	}

	// The limit of relations per source.
	var p1ID = e.recordID(t, "business-partners", "partner_id", "P-1")
	if _, err := e.srv.Pool.Exec(e.ctx, `INSERT INTO relations (source_kind, source_id, type, target_kind, target_id)
SELECT 'record', $1, 'related_to', 'entry', gen_random_uuid() FROM generate_series(1, 499)`, p1ID); err != nil {
		t.Fatal(err)
	}
	if _, msg := e.call(t, rep, "manage_relations", map[string]any{"action": "add", "links": []any{link(p1, "belongs_to", anna)}}); !strings.Contains(msg, "at most 500 relations start from one record") {
		t.Fatalf("limit: %q", msg)
	}
	if _, err := e.srv.Pool.Exec(e.ctx, `DELETE FROM relations WHERE source_id = $1 AND target_kind = 'entry'`, p1ID); err != nil {
		t.Fatal(err)
	}

	// Removing needs the right to link at one end; the admin of the records removes a link that starts in legal.
	list := e.mustCall(t, lead, "list_relations", map[string]any{"kind": "entry", "id": contract})["relations"].([]any)
	var contractRel string
	for _, r := range list {
		if m := r.(map[string]any); m["type"] == "contract_of" {
			contractRel = m["id"].(string)
		}
	}
	// The viewer cannot read legal: the relation does not exist for them.
	if _, msg := e.call(t, viewer, "manage_relations", map[string]any{"action": "remove", "ids": []any{contractRel}}); !strings.Contains(msg, "was not found") {
		t.Fatalf("viewer remove: %q", msg)
	}
	if _, msg := e.call(t, e.session(t, "trainee@x.de"), "manage_relations", map[string]any{"action": "remove", "ids": []any{contractRel}}); !strings.Contains(msg, "you may not remove the relation") {
		t.Fatalf("trainee remove: %q", msg)
	}
	rm := e.mustCall(t, lead, "manage_relations", map[string]any{"action": "remove", "ids": []any{contractRel}})
	if len(rm["removed"].([]any)) != 1 {
		t.Fatalf("remove: %v", rm)
	}
	rm = e.mustCall(t, rep, "manage_relations", map[string]any{"action": "remove", "links": []any{link(entry(notes), "describes", p1)}})
	if len(rm["removed"].([]any)) != 1 {
		t.Fatalf("remove by spec: %v", rm)
	}
	if _, msg := e.call(t, rep, "manage_relations", map[string]any{"action": "remove", "links": []any{link(entry(notes), "describes", p1)}}); !strings.Contains(msg, "link 1 was not found") {
		t.Fatalf("remove twice: %q", msg)
	}

	// The audit log names the change, the type and the kinds of the ends, never the other end's id for a
	// relation into another space.
	if n := e.count(t, `SELECT count(*) FROM audit_log WHERE action = 'relation_add' AND details->>'type' IS NOT NULL`); n != 5 {
		t.Fatalf("relation_add events: %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM audit_log WHERE action = 'relation_add' AND details IS NULL`); n != 2 {
		t.Fatalf("personal events keep no details: %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM audit_log WHERE action = 'relation_remove'`); n != 2 {
		t.Fatalf("relation_remove events: %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM audit_log WHERE action = 'relation_add' AND details ? 'target'`); n != 0 {
		t.Fatalf("target ids in the audit: %d", n)
	}

	// The export of sales takes the relations that start there, as far as the exporter sees both ends.
	status, files := download(t, e.exportURL(t, "lead@x.de", map[string]any{"space": "sales"}))
	if status != http.StatusOK {
		t.Fatalf("download: %d", status)
	}
	var rels struct {
		Relations []struct {
			Type   string `json:"type"`
			Source struct{ Kind, ID, Collection string }
			Target struct{ Kind, ID, Collection string }
		} `json:"relations"`
	}
	if err := json.Unmarshal([]byte(files["sales/relations.json"]), &rels); err != nil {
		t.Fatalf("relations.json: %v", err)
	}
	types := map[string]bool{}
	for _, r := range rels.Relations {
		types[r.Type] = true
	}
	if len(rels.Relations) != 3 || !types["contact_of"] || !types["related_to"] || !types["evidence_for"] ||
		!strings.Contains(files["sales/index.md"], "[relations.json](relations.json) - 3 relations") {
		t.Fatalf("lead's export: %+v\n%s", rels, files["sales/index.md"])
	}
	// The deputy cannot read legal: the link to the contract stays out.
	_, files = download(t, e.exportURL(t, "deputy@x.de", map[string]any{"space": "sales"}))
	if err := json.Unmarshal([]byte(files["sales/relations.json"]), &rels); err != nil || len(rels.Relations) != 2 || strings.Contains(files["sales/relations.json"], contract) {
		t.Fatalf("deputy's export: %v %s", err, files["sales/relations.json"])
	}
	// The personal space export keeps its relations, also the one to team content; no team export carries them.
	_, files = download(t, e.exportURL(t, "rep@x.de", map[string]any{"space": "my personal space"}))
	if !strings.Contains(anyRelations(files), mine2) || !strings.Contains(anyRelations(files), p1ID) {
		t.Fatalf("personal export: %v", files)
	}

	// Deleting an end removes its relations, whatever deletes it.
	e.mustCall(t, rep, "write_objects", map[string]any{"collection": "business-partners", "records": []any{map[string]any{"id": p2["id"], "delete": true}}})
	if n := e.count(t, `SELECT count(*) FROM relations WHERE type = 'related_to' AND (source_kind = 'record' OR target_kind = 'record')`); n != 0 {
		t.Fatalf("relations of a deleted record: %d", n)
	}
	e.mustCall(t, lead, "delete_knowledge", map[string]any{"id": strategy, "confirm": true})
	if n := e.count(t, `SELECT count(*) FROM relations WHERE source_id = $1 OR target_id = $1`, strategy); n != 0 {
		t.Fatalf("relations of a deleted entry: %d", n)
	}
	e.mustCall(t, lead, "manage_collection", map[string]any{"action": "delete", "collection": "contacts", "confirm": true})
	if n := e.count(t, `SELECT count(*) FROM relations WHERE type = 'contact_of'`); n != 0 {
		t.Fatalf("relations of a deleted collection's records: %d", n)
	}
}

func anyRelations(files map[string]string) string {
	for name, content := range files {
		if strings.HasSuffix(name, "/relations.json") {
			return content
		}
	}
	return ""
}

// A relation follows the visibility of its ends as it is now: a draft shows its relations only to those who
// see the draft, and a lost membership takes the relations into that space out of sight.
func TestRelationsFollowVisibility(t *testing.T) {
	e := setup(t, 0)
	e.team(t, "sales", "Sales", false, map[string]authz.Role{"lead@x.de": authz.Admin, "counsel@x.de": authz.Reader, "writer@x.de": authz.Reader})
	legal := e.team(t, "legal", "Legal", true, map[string]authz.Role{"counsel@x.de": authz.Admin, "writer@x.de": authz.Author, "lead@x.de": authz.Reader})
	lead, counsel := e.session(t, "lead@x.de"), e.session(t, "counsel@x.de")
	e.mustCall(t, lead, "manage_collection", map[string]any{"action": "create", "space": "sales", "name": "Business partners",
		"fields": partnerFields, "key": []any{"partner_id"}})
	e.mustCall(t, lead, "write_objects", map[string]any{"collection": "business-partners", "records": []any{
		map[string]any{"data": map[string]any{"partner_id": "P-1", "company_name": "Alpha GmbH"}}}})
	p1 := map[string]any{"kind": "record", "collection": "business-partners", "key": map[string]any{"partner_id": "P-1"}}
	draft := e.mustCall(t, e.session(t, "writer@x.de"), "store_knowledge", map[string]any{"title": "Draft contract Alpha", "content": "Not yet agreed.", "space": "legal", "force": true})
	if draft["status"] != "draft" {
		t.Fatalf("expected a draft: %v", draft)
	}
	// An author of the approval space does not link, not even their own draft: a relation has no draft.
	if _, msg := e.call(t, e.session(t, "writer@x.de"), "manage_relations", map[string]any{"action": "add", "links": []any{
		map[string]any{"source": map[string]any{"kind": "entry", "id": draft["id"]}, "type": "contract_of", "target": p1}}}); !strings.Contains(msg, "only its curators and admins link entries") {
		t.Fatalf("author in the approval space: %q", msg)
	}
	approved := e.mustCall(t, counsel, "store_knowledge", map[string]any{"title": "Signed contract Alpha", "content": "Agreed.", "space": "legal", "force": true})["id"].(string)
	e.mustCall(t, counsel, "manage_relations", map[string]any{"action": "add", "links": []any{
		map[string]any{"source": map[string]any{"kind": "entry", "id": draft["id"]}, "type": "contract_of", "target": p1},
		map[string]any{"source": map[string]any{"kind": "entry", "id": approved}, "type": "contract_of", "target": p1},
	}})
	if got := e.mustCall(t, counsel, "list_relations", p1)["relations"].([]any); len(got) != 2 {
		t.Fatalf("counsel sees %d", len(got))
	}
	// The lead reads legal but not its drafts.
	if got := e.mustCall(t, lead, "list_relations", p1)["relations"].([]any); len(got) != 1 {
		t.Fatalf("lead sees %d", len(got))
	}
	// Without the membership in legal, nothing of it shows.
	leadUser, err := e.users.GetByEmail(e.ctx, "lead@x.de")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.spaces.RemoveMember(e.ctx, legal.ID, spaces.PrincipalUser, leadUser.ID); err != nil {
		t.Fatal(err)
	}
	out := e.mustCall(t, lead, "list_relations", p1)
	if got := out["relations"].([]any); len(got) != 0 || out["next_cursor"] != nil {
		t.Fatalf("lead sees %v", out)
	}
}
