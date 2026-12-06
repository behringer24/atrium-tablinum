package mcpserver

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/behringer24/atrium-tablinum/internal/authz"
)

// fetch opens a link and returns status, headers and body.
func fetch(t *testing.T, url string) (int, http.Header, []byte) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, body
}

func TestExportObjectsThroughToolAndLink(t *testing.T) {
	e := exportEnv(t)
	e.team(t, "sales", "Sales", false, map[string]authz.Role{"lead@x.de": authz.Admin, "rep@x.de": authz.Author, "viewer@x.de": authz.Reader})
	lead := e.session(t, "lead@x.de")
	e.mustCall(t, lead, "manage_collection", map[string]any{"action": "create", "space": "sales", "name": "Business partners",
		"fields": partnerFields, "key": []any{"partner_id"}})
	e.mustCall(t, e.session(t, "rep@x.de"), "write_objects", map[string]any{"collection": "business-partners", "records": []any{
		map[string]any{"data": map[string]any{"partner_id": "P-1", "company_name": "Alpha GmbH", "country": "DE", "status": "active", "annual_revenue": "1000.10"}},
		map[string]any{"data": map[string]any{"partner_id": "P-2", "company_name": "@Beta SA", "country": "FR", "status": "active", "annual_revenue": 2000}},
		map[string]any{"data": map[string]any{"partner_id": "P-3", "company_name": "Gamma AG", "country": "DE", "status": "inactive", "annual_revenue": "0.20"}},
	}})

	// Readers and authors read the records a page at a time; only admins export them.
	for _, who := range []string{"viewer@x.de", "rep@x.de"} {
		if _, msg := e.call(t, e.session(t, who), "export_objects", map[string]any{"collection": "business-partners"}); !strings.Contains(msg, "Only the admins of a collection export it") {
			t.Fatalf("%s: %q", who, msg)
		}
	}
	if _, msg := e.call(t, e.session(t, "stranger@x.de"), "export_objects", map[string]any{"collection": "business-partners"}); msg != "not found" {
		t.Fatalf("stranger: %q", msg)
	}
	// Every mistake in the arguments is answered alike: "invalid input" and what is wrong.
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"separator": "pipe"}, "invalid input\nseparator must be comma, semicolon or tab"},
		{map[string]any{"select": []any{"nope"}}, "invalid input\nselect: field \"nope\" is not in the schema"},
		{map[string]any{"format": "json", "decimal_comma": true}, "invalid input\nseparator, decimal_comma and raw are for csv; json keeps every value unchanged"},
	} {
		c.args["collection"] = "business-partners"
		if _, msg := e.call(t, lead, "export_objects", c.args); msg != c.want {
			t.Fatalf("%v: %q", c.args, msg)
		}
	}

	// A CSV for a spreadsheet with German settings, downloaded once.
	out := e.mustCall(t, lead, "export_objects", map[string]any{"collection": "business-partners", "separator": "semicolon", "decimal_comma": true,
		"sort": []any{map[string]any{"field": "partner_id"}}})
	dl := out["download"].(map[string]any)
	url := dl["url"].(string)
	if !strings.HasPrefix(url, e.srv.set.BaseURL+"/export/") || out["records"] != float64(3) || !strings.HasPrefix(dl["file"].(string), "business-partners-") ||
		!strings.Contains(dl["curl"].(string), url) || !strings.Contains(out["message"].(string), "ten minutes") {
		t.Fatalf("export_objects: %v", out)
	}
	status, head, body := fetch(t, url)
	if status != http.StatusOK || head.Get("Content-Type") != "text/csv; charset=utf-8" || !strings.Contains(head.Get("Content-Disposition"), dl["file"].(string)) ||
		head.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("download: HTTP %d %v", status, head)
	}
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF})))
	r.Comma = ';'
	rows, err := r.ReadAll()
	if err != nil || len(rows) != 4 || strings.Join(rows[0], ";") != "partner_id;company_name;country;status;annual_revenue" ||
		rows[1][4] != "1000,1" || rows[2][1] != "'@Beta SA" {
		t.Fatalf("csv %q %v", rows, err)
	}
	if status, _, _ := fetch(t, url); status != http.StatusNotFound {
		t.Fatalf("second download: HTTP %d", status)
	}

	// JSON of a filter: exact values, nothing escaped.
	out = e.mustCall(t, lead, "export_objects", map[string]any{"collection": "Business partners", "format": "json",
		"filter": map[string]any{"status": map[string]any{"eq": "active"}}, "select": []any{"company_name", "annual_revenue"}})
	status, head, body = fetch(t, out["download"].(map[string]any)["url"].(string))
	var recs []map[string]any
	if status != http.StatusOK || head.Get("Content-Type") != "application/json" || json.Unmarshal(body, &recs) != nil || len(recs) != 2 ||
		out["records"] != float64(2) {
		t.Fatalf("json: HTTP %d %s", status, body)
	}
	if !bytes.Contains(body, []byte(`"company_name":"@Beta SA"`)) || !bytes.Contains(body, []byte(`"annual_revenue":1000.1`)) {
		t.Fatalf("json values:\n%s", body)
	}

	// The right is checked again at the download: a former admin's link no longer works.
	url = e.mustCall(t, lead, "export_objects", map[string]any{"collection": "business-partners"})["download"].(map[string]any)["url"].(string)
	e.mustCall(t, e.session(t, "boss@x.de"), "space_add_member", map[string]any{"space": "sales", "user_email": "lead@x.de", "role": "reader"})
	if status, _, _ := fetch(t, url); status != http.StatusNotFound {
		t.Fatalf("download after losing the right: HTTP %d", status)
	}
	if status, _, _ := fetch(t, e.srv.set.BaseURL+"/export/forged.token"); status != http.StatusNotFound {
		t.Fatalf("forged link: HTTP %d", status)
	}

	// A user holds a bounded number of unused links.
	e.mustCall(t, e.session(t, "boss@x.de"), "space_add_member", map[string]any{"space": "sales", "user_email": "lead@x.de", "role": "admin"})
	lead = e.session(t, "lead@x.de")
	for i := 0; i < maxPendingPerUser-1; i++ {
		e.mustCall(t, lead, "export_objects", map[string]any{"collection": "business-partners"})
	}
	if _, msg := e.call(t, lead, "export_objects", map[string]any{"collection": "business-partners"}); !strings.Contains(msg, "export links that were not used") {
		t.Fatalf("eleventh link: %q", msg)
	}

	// Each download is in the audit log, with the collection it took the records from.
	found := 0
	for _, en := range e.mustCall(t, e.session(t, "boss@x.de"), "admin_audit_log", map[string]any{"action": "collection_export"})["entries"].([]any) {
		if en.(map[string]any)["action"] == "collection_export" {
			if d, _ := en.(map[string]any)["details"].(map[string]any); d["collection"] != "business-partners" {
				t.Fatalf("audit details %v", d)
			}
			found++
		}
	}
	if found != 2 {
		t.Fatalf("%d exports in the audit log", found)
	}
}
