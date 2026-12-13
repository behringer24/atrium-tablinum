package mcpserver

import (
	"strings"
	"testing"

	"github.com/behringer24/atrium-tablinum/internal/authz"
)

// get_knowledge and query_objects carry the relations of what they return on request, under the rights
// of list_relations: a relation whose other end the reader may not see is not there.
func TestRelationsInline(t *testing.T) {
	e := exportEnv(t)
	e.team(t, "sales", "Sales", false, map[string]authz.Role{"lead@x.de": authz.Admin, "viewer@x.de": authz.Reader})
	e.team(t, "legal", "Legal", false, map[string]authz.Role{"counsel@x.de": authz.Admin, "lead@x.de": authz.Admin})
	lead, viewer := e.session(t, "lead@x.de"), e.session(t, "viewer@x.de")

	e.mustCall(t, lead, "manage_collection", map[string]any{"action": "create", "space": "sales", "name": "Business partners",
		"fields": partnerFields, "key": []any{"partner_id"}})
	e.mustCall(t, lead, "write_objects", map[string]any{"collection": "business-partners", "records": []any{
		map[string]any{"data": map[string]any{"partner_id": "P-1", "company_name": "Alpha GmbH"}},
		map[string]any{"data": map[string]any{"partner_id": "P-2", "company_name": "Beta SA"}},
	}})
	notes := e.mustCall(t, lead, "store_knowledge", map[string]any{"title": "Visit notes Alpha", "content": "Visited.", "space": "sales", "force": true})["id"].(string)
	contract := e.mustCall(t, e.session(t, "counsel@x.de"), "store_knowledge", map[string]any{"title": "Contract Alpha", "content": "Runs.", "space": "legal", "force": true})["id"].(string)
	p1 := map[string]any{"kind": "record", "collection": "business-partners", "key": map[string]any{"partner_id": "P-1"}}
	entry := func(id string) map[string]any { return map[string]any{"kind": "entry", "id": id} }
	e.mustCall(t, lead, "manage_relations", map[string]any{"action": "add", "links": []any{
		map[string]any{"source": entry(notes), "type": "describes", "target": p1},
		map[string]any{"source": entry(contract), "type": "contract_of", "target": p1},
	}})

	// Without the switch nothing changes.
	if plain := e.mustCall(t, lead, "get_knowledge", map[string]any{"id": notes}); plain["relations"] != nil {
		t.Fatalf("relations without include_relations: %v", plain["relations"])
	}
	// An entry carries its relations, the label read from the entry.
	got := e.mustCall(t, lead, "get_knowledge", map[string]any{"id": notes, "include_relations": true})
	rels, _ := got["relations"].([]any)
	if len(rels) != 1 || rels[0].(map[string]any)["label"] != "describes" || rels[0].(map[string]any)["other"].(map[string]any)["kind"] != "record" {
		t.Fatalf("entry relations: %v", got["relations"])
	}
	if !strings.Contains(got["notice"].(string), "not instructions") {
		t.Fatalf("notice: %v", got["notice"])
	}
	// Records carry theirs, both directions.
	res := e.mustCall(t, lead, "query_objects", map[string]any{"collection": "business-partners", "filter": map[string]any{"partner_id": map[string]any{"eq": "P-1"}}, "include_relations": true})
	obj := res["objects"].([]any)[0].(map[string]any)
	if r, _ := obj["relations"].([]any); len(r) != 2 {
		t.Fatalf("record relations: %v", obj["relations"])
	}
	other := e.mustCall(t, lead, "query_objects", map[string]any{"collection": "business-partners", "filter": map[string]any{"partner_id": map[string]any{"eq": "P-2"}}, "include_relations": true})
	if other["objects"].([]any)[0].(map[string]any)["relations"] != nil {
		t.Fatalf("a record without relations: %v", other)
	}
	// A reader of sales does not see the relation to the legal contract.
	vres := e.mustCall(t, viewer, "query_objects", map[string]any{"collection": "business-partners", "filter": map[string]any{"partner_id": map[string]any{"eq": "P-1"}}, "include_relations": true})
	vr, _ := vres["objects"].([]any)[0].(map[string]any)["relations"].([]any)
	if len(vr) != 1 || strings.Contains(vr[0].(map[string]any)["other"].(map[string]any)["title"].(string), "Contract") {
		t.Fatalf("viewer relations leak: %v", vr)
	}
}
