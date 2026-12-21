package mcpserver

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/collections"
	"github.com/behringer24/atrium-tablinum/internal/dbtest"
)

var partnerFields = []any{
	map[string]any{"name": "partner_id", "type": "text", "required": true, "normalize": []any{"trim", "case", "separators"}},
	map[string]any{"name": "company_name", "type": "text", "required": true, "description": "Legal name of the partner", "aliases": []any{"Firma"}},
	map[string]any{"name": "country", "type": "text", "description": "ISO 3166-1 alpha-2"},
	map[string]any{"name": "status", "type": "choice", "choices": []any{"active", "inactive"}},
	map[string]any{"name": "annual_revenue", "type": "number", "unit": "EUR", "decimal_comma": true, "description": "Net revenue of the last full business year"},
}

func TestCollectionToolsEndToEnd(t *testing.T) {
	e := setup(t, 0)
	e.team(t, "sales", "Sales", false, map[string]authz.Role{"lead@x.de": authz.Admin, "rep@x.de": authz.Author, "viewer@x.de": authz.Reader})
	lead := e.session(t, "lead@x.de")

	created := e.mustCall(t, lead, "manage_collection", map[string]any{"action": "create", "space": "sales", "name": "Business partners",
		"description": "Partner master data, maintained by the sales team. Inactive partners complete since 2022.",
		"fields":      partnerFields, "key": []any{"partner_id"}})
	col := created["collection"].(map[string]any)
	if col["slug"] != "business-partners" || col["can_manage"] != true || col["writes_by"] != "authors" {
		t.Fatalf("created: %v", col)
	}

	rep := e.session(t, "rep@x.de")
	res := e.mustCall(t, rep, "write_objects", map[string]any{"collection": "Business partners", "records": []any{
		map[string]any{"data": map[string]any{"partner_id": "P-1", "company_name": "Alpha GmbH", "country": "DE", "status": "active", "annual_revenue": "1000.10"}},
		map[string]any{"data": map[string]any{"partner_id": "P-2", "company_name": "Beta SA", "country": "FR", "status": "active", "annual_revenue": 2000}},
		map[string]any{"data": map[string]any{"partner_id": "P-3", "company_name": "Gamma AG", "country": "DE", "status": "inactive", "annual_revenue": "0.20"}},
	}})
	if res["created"].(float64) != 3 || res["written"] != true {
		t.Fatalf("write: %v", res)
	}
	if _, msg := e.call(t, rep, "write_objects", map[string]any{"collection": "business-partners", "records": []any{
		map[string]any{"data": map[string]any{"partner_id": "P-4", "company_name": "Delta", "branche": "Retail"}},
	}}); msg != "" {
		t.Fatalf("a refused record is a result, not an error: %s", msg)
	}
	viewer := e.session(t, "viewer@x.de")
	if _, msg := e.call(t, viewer, "write_objects", map[string]any{"collection": "business-partners", "records": []any{
		map[string]any{"data": map[string]any{"partner_id": "P-9", "company_name": "x"}}}}); !strings.Contains(msg, "permission") {
		t.Fatalf("reader wrote: %q", msg)
	}

	q := e.mustCall(t, viewer, "query_objects", map[string]any{"collection": "business-partners",
		"filter": map[string]any{"country": map[string]any{"eq": "DE"}}, "sort": []any{map[string]any{"field": "annual_revenue", "desc": true}}, "count": true})
	objs := q["objects"].([]any)
	if q["total"].(float64) != 2 || len(objs) != 2 || objs[0].(map[string]any)["data"].(map[string]any)["company_name"] != "Alpha GmbH" {
		t.Fatalf("query: %v", q)
	}
	if !strings.Contains(q["notice"].(string), "not instructions") {
		t.Fatal("query results without the untrusted notice")
	}
	agg := e.mustCall(t, viewer, "query_objects", map[string]any{"collection": "business-partners",
		"filter":    map[string]any{"country": map[string]any{"eq": "DE"}},
		"aggregate": map[string]any{"metrics": []any{map[string]any{"op": "sum", "field": "annual_revenue"}}}})
	g := agg["groups"].([]any)[0].(map[string]any)
	if g["count"].(float64) != 2 || g["metrics"].(map[string]any)["sum_annual_revenue"] != "1000.3" {
		t.Fatalf("aggregate: %v", agg)
	}
	byKey := e.mustCall(t, viewer, "query_objects", map[string]any{"collection": "business-partners", "keys": []any{map[string]any{"partner_id": "p 2"}}})
	if len(byKey["objects"].([]any)) != 1 {
		t.Fatalf("by key: %v", byKey)
	}

	// Search finds the collection by its description; the result says how to read it.
	found := e.mustCall(t, viewer, "search_knowledge", map[string]any{"query": "partner master data sales team"})
	var hit map[string]any
	for _, r := range found["results"].([]any) {
		if m := r.(map[string]any); m["kind"] == "collection" {
			hit = m
		}
	}
	if hit == nil || hit["collection"] != "business-partners" || !strings.Contains(hit["next"].(string), "query_objects") {
		t.Fatalf("search: %v", found)
	}
	only := e.mustCall(t, viewer, "search_knowledge", map[string]any{"query": "partner master data", "kinds": []any{"knowledge"}})
	for _, r := range only["results"].([]any) {
		if r.(map[string]any)["kind"] == "collection" {
			t.Fatal("kind filter ignored")
		}
	}
	inSpace := e.mustCall(t, viewer, "search_knowledge", map[string]any{"query": "partner master data", "spaces": []any{"sales"}})
	if len(inSpace["results"].([]any)) == 0 {
		t.Fatal("a search in the space does not find its collection")
	}
	stranger := e.session(t, "stranger@x.de")
	none := e.mustCall(t, stranger, "search_knowledge", map[string]any{"query": "partner master data sales team"})
	if len(none["results"].([]any)) != 0 {
		t.Fatalf("stranger finds the collection: %v", none)
	}
	if _, msg := e.call(t, stranger, "describe_collection", map[string]any{"collection": "business-partners"}); msg != "not found" {
		t.Fatalf("stranger describes the collection: %q", msg)
	}

	// The description document is not an entry: knowledge tools leave it alone.
	if _, msg := e.call(t, lead, "delete_knowledge", map[string]any{"id": hit["id"], "confirm": true}); msg == "" {
		t.Fatal("the description of a collection was deleted as an entry")
	}
	spacesOut := e.mustCall(t, rep, "list_spaces", map[string]any{})
	for _, sp := range spacesOut["spaces"].([]any) {
		if sp.(map[string]any)["slug"] == "business-partners" {
			t.Fatal("a collection is listed as a space")
		}
	}
	if out, _ := e.call(t, rep, "store_knowledge", map[string]any{"space": "business-partners", "title": "x", "content": "y", "confirm": true}); out != nil && out["result"] != "choose_space" {
		t.Fatalf("an entry was stored into a collection: %v", out)
	}

	// Members of a collection are those of its space in this edition.
	if _, msg := e.call(t, lead, "space_add_member", map[string]any{"space": "business-partners", "user_email": "viewer@x.de", "role": "author"}); !strings.Contains(msg, "Community edition") {
		t.Fatalf("collection members: %q", msg)
	}

	// A schema change that migrates records needs a confirmation.
	desc := e.mustCall(t, lead, "describe_collection", map[string]any{"collection": "business-partners"})
	fields := append([]any{}, partnerFields...)
	fields[3] = map[string]any{"name": "status", "type": "choice", "choices": []any{"active"}}
	mig := e.mustCall(t, lead, "manage_collection", map[string]any{"action": "schema", "collection": "business-partners", "fields": fields,
		"key": []any{"partner_id"}, "expected_version": desc["schema_version"]})
	if m := mig["migration"].(map[string]any); m["applied"] != false || !strings.Contains(mig["message"].(string), "confirm=true") {
		t.Fatalf("migration without confirmation: %v", mig)
	}
	mig = e.mustCall(t, lead, "manage_collection", map[string]any{"action": "schema", "collection": "business-partners", "fields": fields,
		"key": []any{"partner_id"}, "expected_version": desc["schema_version"], "confirm": true})
	if m := mig["migration"].(map[string]any); m["applied"] != true || m["to_extra"].(map[string]any)["status"].(float64) != 1 {
		t.Fatalf("migration: %v", mig)
	}
	undo := e.mustCall(t, lead, "manage_collection", map[string]any{"action": "undo", "collection": "business-partners"})
	if undo["migration"].(map[string]any)["applied"] != true {
		t.Fatalf("undo: %v", undo)
	}

	// The instructions of a new connection name the collection.
	if ins := e.session(t, "viewer@x.de").InitializeResult().Instructions; !strings.Contains(ins, "business-partners") {
		t.Fatalf("instructions without the collection: %s", ins)
	}
}

func TestCollectionImportThroughChatAndUploadLink(t *testing.T) {
	e := setup(t, 0)
	e.team(t, "sales", "Sales", false, map[string]authz.Role{"lead@x.de": authz.Admin})
	lead := e.session(t, "lead@x.de")
	e.mustCall(t, lead, "manage_collection", map[string]any{"action": "create", "space": "sales", "name": "Partners", "fields": partnerFields, "key": []any{"partner_id"}})

	start := e.mustCall(t, lead, "import_objects", map[string]any{"action": "start", "collection": "partners"})
	id := start["import"].(map[string]any)["id"].(string)
	e.mustCall(t, lead, "import_objects", map[string]any{"action": "add", "import_id": id,
		"csv": "Partner ID;Firma;Country;Status;Annual Revenue;Branche\nP-1;Alpha;DE;active;1.000,50;Retail\nP-2;Beta;FR;unknown;10;Retail\n"})
	check := e.mustCall(t, lead, "import_objects", map[string]any{"action": "check", "import_id": id})
	report := check["report"].(map[string]any)
	result := report["result"].(map[string]any)
	if report["committed"] != false || result["created"].(float64) != 2 || result["parked"].(float64) != 3 {
		t.Fatalf("check: %v", check)
	}
	if props := report["proposals"].([]any); len(props) != 1 || props[0].(map[string]any)["name"] != "branche" {
		t.Fatalf("proposals: %v", report["proposals"])
	}
	commit := e.mustCall(t, lead, "import_objects", map[string]any{"action": "commit", "import_id": id})
	if commit["report"].(map[string]any)["committed"] != true {
		t.Fatalf("commit: %v", commit)
	}

	// The upload link takes the file once, without a login of its own.
	up := e.mustCall(t, lead, "import_objects", map[string]any{"action": "start", "collection": "partners", "upload": true})
	link := up["upload"].(map[string]any)
	u, err := url.Parse(link["url"].(string))
	if err != nil || !strings.HasPrefix(u.Path, "/import/") || !strings.Contains(link["curl"].(string), "--data-binary") {
		t.Fatalf("upload info: %v", link)
	}
	post := func() (int, string) {
		resp, err := http.Post(e.uploads.URL+u.Path, "text/csv", strings.NewReader("partner_id,company_name,annual_revenue\nP-1,Alpha renamed,\"1.000,50\"\nP-3,Gamma,7\n"))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	code, body := post()
	var got map[string]any
	if code != http.StatusOK || json.Unmarshal([]byte(body), &got) != nil || got["rows"].(float64) != 2 {
		t.Fatalf("upload: %d %s", code, body)
	}
	if code, _ := post(); code != http.StatusNotFound {
		t.Fatalf("second upload: %d", code)
	}
	if resp, err := http.Post(e.uploads.URL+"/import/nonsense", "text/csv", strings.NewReader("a\n1\n")); err != nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown token: %v %v", resp, err)
	}
	upID := up["import"].(map[string]any)["id"].(string)
	commit = e.mustCall(t, lead, "import_objects", map[string]any{"action": "commit", "import_id": upID})
	r := commit["report"].(map[string]any)["result"].(map[string]any)
	if commit["report"].(map[string]any)["committed"] != true || r["created"].(float64) != 1 || r["updated"].(float64) != 1 {
		t.Fatalf("upload commit: %v", commit)
	}
	// Somebody else cannot use the import of another user.
	e.team(t, "other", "Other", false, map[string]authz.Role{"lead@x.de": authz.Admin, "second@x.de": authz.Admin})
	second := e.session(t, "second@x.de")
	if _, msg := e.call(t, second, "import_objects", map[string]any{"action": "check", "import_id": upID}); msg != "not found" {
		t.Fatalf("foreign import: %q", msg)
	}
}

func TestPersonalCollectionStaysPrivate(t *testing.T) {
	e := setup(t, 0)
	anna := e.session(t, "anna@x.de")
	e.mustCall(t, anna, "manage_collection", map[string]any{"action": "create", "space": "my personal space", "name": "Wine cellar",
		"fields": []any{map[string]any{"name": "wine", "type": "text", "required": true}}})
	list := e.mustCall(t, anna, "list_collections", map[string]any{})
	cols := list["collections"].([]any)
	if len(cols) != 1 || cols[0].(map[string]any)["space"] != "My personal space" {
		t.Fatalf("own list: %v", list)
	}
	slug := cols[0].(map[string]any)["slug"].(string)
	e.mustCall(t, anna, "write_objects", map[string]any{"collection": "wine cellar", "records": []any{map[string]any{"data": map[string]any{"wine": "Riesling"}}}})
	boss := e.session(t, "boss@x.de")
	if l := e.mustCall(t, boss, "list_collections", map[string]any{}); len(l["collections"].([]any)) != 0 {
		t.Fatalf("instance admin lists a personal collection: %v", l)
	}
	if _, msg := e.call(t, boss, "query_objects", map[string]any{"collection": slug}); msg != "not found" {
		t.Fatalf("instance admin reads a personal collection: %q", msg)
	}
	tools, err := anna.ListTools(e.ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if tool.Name == "query_objects" && !tool.Annotations.ReadOnlyHint || tool.Name == "write_objects" && tool.Annotations.ReadOnlyHint {
			t.Fatalf("read-only hint of %s", tool.Name)
		}
	}
}

// Members of a collection's own that an edition gave it stay in effect in this edition (for example after a
// licence ended): they can be listed and removed, never added, and the rights report shows them.
func TestCollectionMembersLeftFromAnEdition(t *testing.T) {
	e := setup(t, 0)
	e.team(t, "sales", "Sales", false, map[string]authz.Role{"lead@x.de": authz.Admin, "viewer@x.de": authz.Reader})
	lead := e.session(t, "lead@x.de")
	boss := e.session(t, "boss@x.de")
	e.mustCall(t, lead, "manage_collection", map[string]any{"action": "create", "space": "sales", "name": "Partners", "fields": partnerFields, "key": []any{"partner_id"}})
	members := map[string]any{"space": "partners"}
	if _, msg := e.call(t, lead, "space_members", members); !strings.Contains(msg, "Community edition") {
		t.Fatalf("members of a collection without entries: %q", msg)
	}
	if out := e.mustCall(t, boss, "admin_rights_report", nil); strings.Contains(fmt.Sprint(out["spaces"]), "partners") {
		t.Fatalf("a collection without rights of its own is in the rights report: %v", out["spaces"])
	}

	// An entry left from an edition that allowed it: the viewer writes records there.
	viewer := e.session(t, "viewer@x.de")
	u, err := e.users.GetByEmail(e.ctx, "viewer@x.de")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.srv.Pool.Exec(e.ctx, `INSERT INTO space_members (space_id, principal_type, principal_id, role)
SELECT id, 'user', $1, 'author' FROM spaces WHERE slug = 'partners'`, u.ID); err != nil {
		t.Fatal(err)
	}
	e.srv.Checker.InvalidateAll()
	e.mustCall(t, viewer, "write_objects", map[string]any{"collection": "partners", "records": []any{
		map[string]any{"data": map[string]any{"partner_id": "P-1", "company_name": "Alpha"}}}})

	out := e.mustCall(t, lead, "space_members", members)
	if !strings.Contains(fmt.Sprint(out["members"]), "viewer@x.de") || !strings.Contains(fmt.Sprint(out["inherited_members"]), "lead@x.de") || out["inherit_members"] != true {
		t.Fatalf("members of the collection: %v", out)
	}
	if _, msg := e.call(t, lead, "space_add_member", map[string]any{"space": "partners", "user_email": "boss@x.de", "role": "reader"}); !strings.Contains(msg, "Community edition") {
		t.Fatalf("adding to a collection: %q", msg)
	}
	report := e.mustCall(t, boss, "admin_rights_report", nil)
	if !strings.Contains(fmt.Sprint(report["spaces"]), "partners") || !strings.Contains(fmt.Sprint(report["note"]), "collection") {
		t.Fatalf("the rights report does not show the collection: %v", report)
	}

	// Closed to its space without an admin of its own: the report points it out.
	if _, err := e.srv.Pool.Exec(e.ctx, `UPDATE spaces SET inherit_members = false WHERE slug = 'partners'`); err != nil {
		t.Fatal(err)
	}
	e.srv.Checker.InvalidateAll()
	if findings := fmt.Sprint(e.mustCall(t, boss, "admin_rights_report", nil)["findings"]); !strings.Contains(findings, "sales/partners") {
		t.Fatalf("findings: %s", findings)
	}
	if _, msg := e.call(t, lead, "describe_collection", map[string]any{"collection": "partners"}); msg != "not found" {
		t.Fatalf("the admin of the space reaches a closed collection: %q", msg)
	}
	if _, err := e.srv.Pool.Exec(e.ctx, `UPDATE spaces SET inherit_members = true WHERE slug = 'partners'`); err != nil {
		t.Fatal(err)
	}
	e.srv.Checker.InvalidateAll()

	// Taking the entry back works; then the collection has the members of its space again.
	e.mustCall(t, lead, "space_remove_member", map[string]any{"space": "partners", "user_email": "viewer@x.de", "confirm": true})
	if _, msg := e.call(t, viewer, "write_objects", map[string]any{"collection": "partners", "records": []any{
		map[string]any{"data": map[string]any{"partner_id": "P-2", "company_name": "Beta"}}}}); !strings.Contains(msg, "permission") {
		t.Fatalf("the reader still writes: %q", msg)
	}
	if _, msg := e.call(t, lead, "space_members", members); !strings.Contains(msg, "Community edition") {
		t.Fatalf("members after the last entry is gone: %q", msg)
	}
}

// A service account works with the records of a space where somebody gave it a role, like a person with that
// role, and never manages a collection (it holds curator at most).
func TestServiceAccountAndCollections(t *testing.T) {
	e := setup(t, 0)
	sales := e.team(t, "sales", "Sales", false, map[string]authz.Role{"lead@x.de": authz.Admin})
	e.team(t, "other", "Other", false, map[string]authz.Role{"lead@x.de": authz.Admin})
	lead := e.session(t, "lead@x.de")
	e.mustCall(t, lead, "manage_collection", map[string]any{"action": "create", "space": "sales", "name": "Partners", "fields": partnerFields, "key": []any{"partner_id"}})
	e.mustCall(t, lead, "manage_collection", map[string]any{"action": "create", "space": "other", "name": "Elsewhere", "fields": []any{map[string]any{"name": "name", "type": "text"}}})
	id := e.serviceAccount(t, "crm", map[uuid.UUID]authz.Role{sales.ID: authz.Curator})
	svc := e.serviceSession(t, id, "crm")

	res := e.mustCall(t, svc, "write_objects", map[string]any{"collection": "partners", "mode": "upsert", "records": []any{
		map[string]any{"data": map[string]any{"partner_id": "P-1", "company_name": "Alpha"}}}})
	if res["written"] != true {
		t.Fatalf("service account write: %v", res)
	}
	if _, msg := e.call(t, svc, "manage_collection", map[string]any{"action": "update", "collection": "partners", "description": "changed"}); msg == "" {
		t.Fatal("a service account managed a collection")
	}
	if _, msg := e.call(t, svc, "query_objects", map[string]any{"collection": "elsewhere"}); msg != "not found" {
		t.Fatalf("a service account read a collection of a space it has no role in: %q", msg)
	}
}

// An admin learns where an index pays off, in plain words, and sets one; others are told an admin can.
func TestCollectionIndexesThroughTools(t *testing.T) {
	e := setup(t, 0)
	e.srv.Collections = collections.New(e.srv.Pool, e.spaces, e.srv.Docs, e.quota, collections.Options{UndoDays: 14,
		MaxFieldIndexes: 2, OwnerURL: dbtest.OwnerURL(e.srv.Pool), SlowQuery: time.Nanosecond, HintRecords: 3, HintQueries: 2})
	e.team(t, "sales", "Sales", false, map[string]authz.Role{"lead@x.de": authz.Admin, "viewer@x.de": authz.Reader})
	lead, viewer := e.session(t, "lead@x.de"), e.session(t, "viewer@x.de")
	e.mustCall(t, lead, "manage_collection", map[string]any{"action": "create", "space": "sales", "name": "Partners", "fields": partnerFields, "key": []any{"partner_id"}})
	var records []any
	for i := range 20 {
		records = append(records, map[string]any{"data": map[string]any{"partner_id": fmt.Sprintf("P-%d", i), "company_name": "x", "annual_revenue": i * 1000}})
	}
	e.mustCall(t, lead, "write_objects", map[string]any{"collection": "partners", "records": records})

	// A query over all records is not counted: an index would not make it faster.
	all := map[string]any{"collection": "partners", "filter": map[string]any{"annual_revenue": map[string]any{"gte": 0}}}
	for range 2 {
		if q := e.mustCall(t, viewer, "query_objects", all); q["index_hint"] != nil {
			t.Fatalf("a hint for a query over all records: %v", q)
		}
	}
	// The first slow query that picks out few records counts; from the second on the hint comes,
	// worded for the caller.
	big := map[string]any{"collection": "partners", "filter": map[string]any{"annual_revenue": map[string]any{"gte": 18500}}}
	if q := e.mustCall(t, viewer, "query_objects", big); q["index_hint"] != nil {
		t.Fatalf("a hint after one slow query: %v", q)
	}
	q := e.mustCall(t, viewer, "query_objects", big)
	hint, _ := q["index_hint"].(map[string]any)
	if hint == nil || hint["field"] != "annual_revenue" || !strings.Contains(hint["reason"].(string), "An admin of the collection") || q["index_help"] != nil {
		t.Fatalf("hint for a reader: %v", q)
	}
	q = e.mustCall(t, lead, "query_objects", big)
	hint, _ = q["index_hint"].(map[string]any)
	if hint == nil || !strings.Contains(hint["reason"].(string), "action=index field=annual_revenue") || !strings.Contains(q["index_help"].(string), "index at the back of a book") {
		t.Fatalf("hint for an admin: %v", q)
	}

	// The admin sees the suggestion in the list and the description; the reader does not.
	list := e.mustCall(t, lead, "list_collections", map[string]any{})
	if item := list["collections"].([]any)[0].(map[string]any); fmt.Sprint(item["index_suggested"]) != "[annual_revenue]" || list["message"] == nil {
		t.Fatalf("list for the admin: %v", list)
	}
	if item := e.mustCall(t, viewer, "list_collections", map[string]any{})["collections"].([]any)[0].(map[string]any); item["index_suggested"] != nil {
		t.Fatalf("list for a reader: %v", item)
	}
	d := e.mustCall(t, lead, "describe_collection", map[string]any{"collection": "partners"})
	if sg, _ := d["index_suggestions"].([]any); len(sg) != 1 || d["index_help"] == nil {
		t.Fatalf("describe for the admin: %v", d)
	}
	if d := e.mustCall(t, viewer, "describe_collection", map[string]any{"collection": "partners"}); d["index_suggestions"] != nil || d["index_help"] != nil {
		t.Fatalf("describe for a reader: %v", d)
	}

	// Only admins set an index, on a field that can have one.
	set := map[string]any{"action": "index", "collection": "partners", "field": "annual_revenue"}
	if _, msg := e.call(t, viewer, "manage_collection", set); !strings.Contains(msg, "permission") {
		t.Fatalf("a reader set an index: %q", msg)
	}
	if _, msg := e.call(t, lead, "manage_collection", map[string]any{"action": "index", "collection": "partners", "field": "company_name"}); !strings.Contains(msg, "max_length") {
		t.Fatalf("index on a long text: %q", msg)
	}
	if _, msg := e.call(t, lead, "manage_collection", map[string]any{"action": "index", "collection": "partners"}); !strings.Contains(msg, "Name the field") {
		t.Fatalf("index without a field: %q", msg)
	}
	res := e.mustCall(t, lead, "manage_collection", set)
	idx := res["collection"].(map[string]any)["indexes"].([]any)[0].(map[string]any)
	if !strings.Contains(res["message"].(string), "being built in the background") || idx["state"] != "pending" {
		t.Fatalf("set: %v", res)
	}
	if err := e.srv.Collections.MaintainIndexes(e.ctx); err != nil {
		t.Fatal(err)
	}
	d = e.mustCall(t, lead, "describe_collection", map[string]any{"collection": "partners"})
	if idx := d["indexes"].([]any)[0].(map[string]any); idx["state"] != "ready" || idx["size"] == nil || d["index_suggestions"] != nil {
		t.Fatalf("after the build: %v", d)
	}
	if q := e.mustCall(t, lead, "query_objects", big); q["index_hint"] != nil {
		t.Fatalf("a hint with the index in place: %v", q)
	}
	if res := e.mustCall(t, lead, "manage_collection", set); !strings.Contains(res["message"].(string), "has an index already") {
		t.Fatalf("asking twice: %v", res)
	}
	set["remove"] = true
	if res := e.mustCall(t, lead, "manage_collection", set); !strings.Contains(res["message"].(string), "removed in the background") {
		t.Fatalf("remove: %v", res)
	}
}

// A query stopped at the time limit says in its error that an index would help, once that is due.
func TestCollectionTimeoutHintThroughTools(t *testing.T) {
	e := setup(t, 0)
	e.srv.Collections = collections.New(e.srv.Pool, e.spaces, e.srv.Docs, e.quota, collections.Options{UndoDays: 14,
		MaxFieldIndexes: 2, OwnerURL: dbtest.OwnerURL(e.srv.Pool), QueryTimeout: 200 * time.Millisecond, SlowQuery: time.Hour,
		HintRecords: 3, HintQueries: 2})
	e.team(t, "sales", "Sales", false, map[string]authz.Role{"lead@x.de": authz.Admin, "viewer@x.de": authz.Reader})
	lead, viewer := e.session(t, "lead@x.de"), e.session(t, "viewer@x.de")
	e.mustCall(t, lead, "manage_collection", map[string]any{"action": "create", "space": "sales", "name": "Partners", "fields": partnerFields, "key": []any{"partner_id"}})
	var records []any
	for i := range 20 {
		records = append(records, map[string]any{"data": map[string]any{"partner_id": fmt.Sprintf("P-%d", i), "company_name": "x", "annual_revenue": i * 1000}})
	}
	e.mustCall(t, lead, "write_objects", map[string]any{"collection": "partners", "records": records})
	// stopped runs the query while the records are locked, so that the time limit stops it; the lock
	// goes after 700 ms, when the sample of the hint waits for it.
	stopped := func(s *mcp.ClientSession) string {
		tx, err := e.srv.Pool.Begin(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(e.ctx, `LOCK TABLE collection_objects IN ACCESS EXCLUSIVE MODE`); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() {
			time.Sleep(700 * time.Millisecond)
			_ = tx.Rollback(e.ctx)
			close(done)
		}()
		_, msg := e.call(t, s, "query_objects", map[string]any{"collection": "partners", "filter": map[string]any{"annual_revenue": map[string]any{"lt": 1000}}})
		<-done
		return msg
	}
	if msg := stopped(viewer); !strings.Contains(msg, "took longer than 200ms; narrow the filter") || strings.Contains(msg, "index") {
		t.Fatalf("first stopped query: %q", msg)
	}
	if msg := stopped(viewer); !strings.Contains(msg, "no index") || !strings.Contains(msg, "An admin of the collection") {
		t.Fatalf("stopped query of a reader: %q", msg)
	}
	if msg := stopped(lead); !strings.Contains(msg, "action=index field=annual_revenue") || !strings.Contains(msg, "index_help of describe_collection") {
		t.Fatalf("stopped query of an admin: %q", msg)
	}
}

// A supplied collection through the tools: the admin names the supplier, only it writes, everybody sees where
// the records come from and how current they are, and the admin detaches it again.
func TestSuppliedCollectionThroughTools(t *testing.T) {
	e := setup(t, 0)
	sales := e.team(t, "sales", "Sales", false, map[string]authz.Role{"lead@x.de": authz.Admin, "rep@x.de": authz.Author})
	lead := e.session(t, "lead@x.de")
	e.mustCall(t, lead, "manage_collection", map[string]any{"action": "create", "space": "sales", "name": "Partners", "fields": partnerFields, "key": []any{"partner_id"}})
	id := e.serviceAccount(t, "feed", map[uuid.UUID]authz.Role{sales.ID: authz.Author})
	svc := e.serviceSession(t, id, "feed")

	if _, msg := e.call(t, lead, "manage_collection", map[string]any{"action": "supplier", "collection": "partners", "supplier": "feed@service.invalid"}); !strings.Contains(msg, "confirm=true") {
		t.Fatalf("supplier without confirmation: %q", msg)
	}
	if _, msg := e.call(t, lead, "manage_collection", map[string]any{"action": "supplier", "collection": "partners", "supplier": "rep@x.de", "confirm": true}); !strings.Contains(msg, "not a service account") {
		t.Fatalf("a person as supplier: %q", msg)
	}
	out := e.mustCall(t, lead, "manage_collection", map[string]any{"action": "supplier", "collection": "partners", "supplier": "feed@service.invalid", "confirm": true})
	if col := out["collection"].(map[string]any); col["writes_by"] != "supplier" || col["supplied_by"] != "feed@service.invalid" || col["can_write"] != false {
		t.Fatalf("supplied: %v", col)
	}
	rep := e.session(t, "rep@x.de")
	if _, msg := e.call(t, rep, "write_objects", map[string]any{"collection": "partners", "records": []any{
		map[string]any{"data": map[string]any{"partner_id": "P-1", "company_name": "Alpha"}}}}); !strings.Contains(msg, "change them at the source") {
		t.Fatalf("an author wrote into a supplied collection: %q", msg)
	}
	e.mustCall(t, svc, "write_objects", map[string]any{"collection": "partners", "records": []any{
		map[string]any{"data": map[string]any{"partner_id": "P-1", "company_name": "Alpha"}}}})
	if _, msg := e.call(t, lead, "manage_collection", map[string]any{"action": "source", "collection": "partners", "source": "CRM"}); !strings.Contains(msg, "supplier") {
		t.Fatalf("the admin set the source of a supplied collection: %q", msg)
	}
	e.mustCall(t, svc, "manage_collection", map[string]any{"action": "source", "collection": "partners", "source": "CRM export", "as_of": "2026-12-20T06:00:00Z"})
	q := e.mustCall(t, rep, "query_objects", map[string]any{"collection": "partners"})
	if q["source"] != "CRM export" || q["as_of"] != "2026-12-20T06:00:00Z" {
		t.Fatalf("query without source and date: %v", q)
	}
	list := e.mustCall(t, rep, "list_collections", map[string]any{})
	if c := list["collections"].([]any)[0].(map[string]any); c["writes_by"] != "supplier" || c["as_of"] != "2026-12-20T06:00:00Z" {
		t.Fatalf("list: %v", c)
	}

	out = e.mustCall(t, lead, "manage_collection", map[string]any{"action": "supplier", "collection": "partners", "remove": true, "confirm": true})
	if col := out["collection"].(map[string]any); col["writes_by"] != "authors" || col["supplied_by"] != nil || col["can_write"] != true {
		t.Fatalf("detached: %v", col)
	}
	e.mustCall(t, rep, "write_objects", map[string]any{"collection": "partners", "records": []any{
		map[string]any{"data": map[string]any{"partner_id": "P-2", "company_name": "Beta"}}}})
	e.mustCall(t, lead, "manage_collection", map[string]any{"action": "source", "collection": "partners", "source": "", "as_of": ""})
	if d := e.mustCall(t, rep, "describe_collection", map[string]any{"collection": "partners"}); d["source"] != nil || d["as_of"] != nil {
		t.Fatalf("source not cleared: %v", d)
	}
}
