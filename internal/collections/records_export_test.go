package collections_test

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/collections"
)

// readCSV parses an exported CSV: it starts with the byte order mark and uses sep.
func readCSV(t *testing.T, b []byte, sep rune) [][]string {
	t.Helper()
	if !bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("CSV without byte order mark: %q", b[:min(len(b), 20)])
	}
	r := csv.NewReader(bytes.NewReader(b[3:]))
	r.Comma = sep
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("CSV does not parse: %v\n%s", err, b)
	}
	return rows
}

func TestExportCSVJSONAndZip(t *testing.T) {
	e := setup(t, collections.Options{})
	sales := e.team(t, "sales", false, map[string]authz.Role{"lead@x.de": authz.Admin, "rep@x.de": authz.Author, "viewer@x.de": authz.Reader})
	lead := e.actor(t, "lead@x.de")
	c, err := e.store.Create(e.ctx, lead, collections.CreateParams{ParentID: sales.ID, Name: "Partners", Schema: partners()})
	if err != nil {
		t.Fatal(err)
	}
	lead = e.actor(t, "lead@x.de")
	rep, viewer, stranger := e.actor(t, "rep@x.de"), e.actor(t, "viewer@x.de"), e.actor(t, "stranger@x.de")
	res, err := e.store.Write(e.ctx, rep, c.ID, collections.WriteParams{Items: items(
		map[string]any{"partner_id": "P-1", "company_name": "Muster GmbH", "country": "DE", "status": "active", "annual_revenue": "245000.10", "currency": "EUR", "contract_end": "2027-03-31", "products": []any{"Payment", "Affiliate"}},
		map[string]any{"partner_id": "P-2", "company_name": "=1+2", "country": "FR", "status": "active", "annual_revenue": "-1250.5"},
		map[string]any{"partner_id": "P-3", "company_name": "Semi;colon, \"quoted\"\nsecond line", "country": "FR", "status": "inactive", "annual_revenue": 120000},
		map[string]any{"partner_id": "P-4", "company_name": "Beispiel AG <&>", "country": "DE", "status": "prospect"},
	)})
	if err != nil || !res.Written {
		t.Fatalf("write: %+v %v", res, err)
	}
	if res, err = e.store.Write(e.ctx, rep, c.ID, collections.WriteParams{Lenient: true, Items: items(
		map[string]any{"partner_id": "P-5", "company_name": "Parked", "annual_revenue": "viel", "branche": "Retail"})}); err != nil || res.Parked != 2 {
		t.Fatalf("lenient write: %+v %v", res, err)
	}
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	export := func(spec collections.Export) ([]byte, collections.ExportResult) {
		t.Helper()
		var b bytes.Buffer
		r, err := e.store.Export(e.ctx, lead, c.ID, spec, &b, now)
		if err != nil {
			t.Fatalf("export %+v: %v", spec, err)
		}
		return b.Bytes(), r
	}
	sortByID := []collections.SortKey{{Field: "partner_id"}}

	// Only those who manage the collection export it; a reader learns that the right is missing, a
	// stranger nothing. The same holds at the download.
	if _, _, err := e.store.CheckExport(e.ctx, rep, c.ID, collections.Export{}); !errors.Is(err, collections.ErrForbidden) {
		t.Fatalf("author may export: %v", err)
	}
	if _, _, err := e.store.CheckExport(e.ctx, viewer, c.ID, collections.Export{}); !errors.Is(err, collections.ErrForbidden) {
		t.Fatalf("reader may export: %v", err)
	}
	if _, _, err := e.store.CheckExport(e.ctx, stranger, c.ID, collections.Export{}); !errors.Is(err, collections.ErrNotFound) {
		t.Fatalf("stranger: %v", err)
	}
	if _, err := e.store.Export(e.ctx, viewer, c.ID, collections.Export{}, io.Discard, now); !errors.Is(err, collections.ErrForbidden) {
		t.Fatalf("reader exported: %v", err)
	}
	// The check counts the records the export would hold.
	if _, n, err := e.store.CheckExport(e.ctx, lead, c.ID, collections.Export{}); err != nil || n == nil || *n != 5 {
		t.Fatalf("count of all: %v %v", n, err)
	}
	if _, n, err := e.store.CheckExport(e.ctx, lead, c.ID, collections.Export{Filter: map[string]any{"country": map[string]any{"eq": "FR"}}}); err != nil || n == nil || *n != 2 {
		t.Fatalf("count of a filter: %v %v", n, err)
	}
	for _, bad := range []collections.Export{
		{Format: "xml"},
		{Format: collections.FormatJSON, DecimalComma: true},
		{Separator: '|'},
		{Select: []string{"nope"}},
		{Filter: map[string]any{"nope": map[string]any{"eq": 1}}},
		{Sort: []collections.SortKey{{Field: "products"}}},
	} {
		if _, _, err := e.store.CheckExport(e.ctx, lead, c.ID, bad); !errors.Is(err, collections.ErrInvalid) {
			t.Fatalf("%+v accepted: %v", bad, err)
		}
	}

	// CSV: all fields of the schema in its order, values as an import reads them, a formula escaped.
	out, r := export(collections.Export{Sort: sortByID})
	rows := readCSV(t, out, ',')
	if r.Records != 5 || len(rows) != 6 || r.Escaped != 1 {
		t.Fatalf("records %d rows %d escaped %d", r.Records, len(rows), r.Escaped)
	}
	if got := strings.Join(rows[0], ","); got != "partner_id,company_name,country,status,annual_revenue,currency,contract_end,products" {
		t.Fatalf("header %s", got)
	}
	if !bytes.Contains(out, []byte("\r\n")) {
		t.Fatal("lines do not end with CRLF")
	}
	q, err := e.store.Query(e.ctx, lead, c.ID, collections.Query{Sort: sortByID})
	if err != nil {
		t.Fatal(err)
	}
	p1 := rows[1]
	if p1[0] != "P-1" || p1[4] != fmt.Sprint(q.Objects[0].Data["annual_revenue"]) || p1[6] != "2027-03-31" || p1[7] != "Payment; Affiliate" {
		t.Fatalf("P-1 %q", p1)
	}
	if rows[2][1] != "'=1+2" || rows[2][4] != fmt.Sprint(q.Objects[1].Data["annual_revenue"]) || !strings.HasPrefix(rows[2][4], "-") {
		t.Fatalf("P-2 %q (a formula is escaped, a negative number is not)", rows[2])
	}
	if rows[3][1] != "Semi;colon, \"quoted\"\nsecond line" || rows[5][4] != "" || rows[5][2] != "" {
		t.Fatalf("P-3 %q P-5 %q", rows[3], rows[5])
	}
	if out, r = export(collections.Export{Sort: sortByID, Raw: true}); r.Escaped != 0 || readCSV(t, out, ',')[2][1] != "=1+2" {
		t.Fatalf("raw: escaped %d", r.Escaped)
	}

	// Semicolons and decimal commas for a spreadsheet with German settings; the file imports into a
	// collection of the same schema with the same values (the field reads decimal commas).
	out, _ = export(collections.Export{Sort: sortByID, Separator: ';', DecimalComma: true, Raw: true})
	rows = readCSV(t, out, ';')
	if !strings.Contains(rows[1][4], ",") || strings.Contains(rows[1][4], ".") {
		t.Fatalf("decimal comma: %q", rows[1][4])
	}
	copyOf, err := e.store.Create(e.ctx, lead, collections.CreateParams{ParentID: sales.ID, Name: "Partners copy", Schema: partners()})
	if err != nil {
		t.Fatal(err)
	}
	lead = e.actor(t, "lead@x.de")
	im, err := e.store.StartImport(e.ctx, lead, copyOf.ID, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.AddPart(e.ctx, lead, im.ID, string(out)); err != nil {
		t.Fatal(err)
	}
	rep2, err := e.store.CommitImport(e.ctx, lead, im.ID, collections.ImportOptions{})
	if err != nil || !rep2.Committed || rep2.Result.Created != 5 {
		t.Fatalf("import of the export: %+v %v", rep2, err)
	}
	back, err := e.store.Query(e.ctx, lead, copyOf.ID, collections.Query{Sort: sortByID})
	if err != nil {
		t.Fatal(err)
	}
	for i := range q.Objects {
		a, _ := json.Marshal(q.Objects[i].Data)
		b, _ := json.Marshal(back.Objects[i].Data)
		if !bytes.Equal(a, b) {
			t.Fatalf("round trip of record %d:\n%s\n%s", i, a, b)
		}
	}

	// JSON: exact values, ids first, extra last, a field without a value left out, nothing escaped.
	out, r = export(collections.Export{Format: collections.FormatJSON, Sort: sortByID, Metadata: true, Extra: true})
	if r.Records != 5 || !bytes.HasPrefix(out, []byte("[\n{\"id\":")) || !bytes.Contains(out, []byte("Beispiel AG <&>")) {
		t.Fatalf("json:\n%s", out)
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	var recs []map[string]any
	if err := dec.Decode(&recs); err != nil {
		t.Fatalf("json does not parse: %v\n%s", err, out)
	}
	if len(recs) != 5 || recs[0]["id"] != q.Objects[0].ID || recs[1]["company_name"] != "=1+2" ||
		fmt.Sprint(recs[0]["annual_revenue"]) != fmt.Sprint(q.Objects[0].Data["annual_revenue"]) {
		t.Fatalf("json records %v", recs)
	}
	if _, has := recs[3]["annual_revenue"]; has {
		t.Fatalf("a missing value is written: %v", recs[3])
	}
	if x, ok := recs[4]["extra"].(map[string]any); !ok || x["branche"] == nil || x["annual_revenue"] == nil {
		t.Fatalf("extra of P-5: %v", recs[4])
	}
	if out, _ = export(collections.Export{Format: collections.FormatJSON, Filter: map[string]any{"country": map[string]any{"eq": "GB"}}}); string(out) != "[]\n" {
		t.Fatalf("empty export %q", out)
	}

	// ZIP: the file, the schema and a manifest that tells what is in it, but not the filter's values.
	out, r = export(collections.Export{Zip: true, Filter: map[string]any{"country": map[string]any{"eq": "FR"}}, Select: []string{"partner_id", "company_name"}, Extra: true})
	zr, err := zip.NewReader(bytes.NewReader(out), int64(len(out)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		files[f.Name] = b
	}
	data, ok := files["partners-2026-12-06.csv"]
	if !ok || len(files) != 3 || files["schema.json"] == nil || files["manifest.json"] == nil || r.Records != 2 {
		t.Fatalf("zip holds %v", len(files))
	}
	if rows = readCSV(t, data, ','); strings.Join(rows[0], ",") != "partner_id,company_name,extra" || len(rows) != 3 {
		t.Fatalf("csv in the zip %q", rows)
	}
	var man map[string]any
	if err := json.Unmarshal(files["manifest.json"], &man); err != nil {
		t.Fatal(err)
	}
	if man["records"] != float64(2) || man["filtered"] != true || man["file"] != "partners-2026-12-06.csv" || bytes.Contains(files["manifest.json"], []byte("FR")) {
		t.Fatalf("manifest %s", files["manifest.json"])
	}
	var sc struct {
		Fields []collections.Field `json:"fields"`
		Key    []string            `json:"key"`
	}
	if err := json.Unmarshal(files["schema.json"], &sc); err != nil || len(sc.Fields) != 8 || sc.Key[0] != "partner_id" || !sc.Fields[4].DecimalComma {
		t.Fatalf("schema %s %v", files["schema.json"], err)
	}
	if name := (collections.Export{Zip: true}).FileName(c, now); name != "partners-2026-12-06.zip" {
		t.Fatalf("file name %s", name)
	}

	// Every export is in the audit log, with the collection and counts and never values.
	var n, named int
	var details []byte
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*), count(*) FILTER (WHERE details->>'collection' = 'partners'), max(details::text)
		FROM audit_log WHERE action = 'collection_export'`).Scan(&n, &named, &details); err != nil || n != 6 || named != 6 {
		t.Fatalf("audit: %d exports, %d name the collection, %v", n, named, err)
	}
	if bytes.Contains(details, []byte("FR")) || bytes.Contains(details, []byte("Muster")) {
		t.Fatalf("audit details carry values: %s", details)
	}

	// An archived collection is still exported by its admins.
	if _, err := e.store.SetArchived(e.ctx, lead, c.ID, true); err != nil {
		t.Fatal(err)
	}
	lead = e.actor(t, "lead@x.de")
	if _, _, err := e.store.CheckExport(e.ctx, lead, c.ID, collections.Export{}); err != nil {
		t.Fatalf("archived: %v", err)
	}
	if _, _, err := e.store.CheckExport(e.ctx, e.actor(t, "viewer@x.de"), c.ID, collections.Export{}); !errors.Is(err, collections.ErrNotFound) {
		t.Fatalf("reader of an archived collection: %v", err)
	}
}

// An export that takes longer than its limit ends with an error instead of an incomplete file that
// looks complete.
func TestParseSeparator(t *testing.T) {
	for name, want := range map[string]rune{"": ',', "comma": ',', ",": ',', " Semicolon ": ';', ";": ';', "TAB": '\t', "\t": '\t'} {
		if got, err := collections.ParseSeparator(name); err != nil || got != want {
			t.Fatalf("%q: %q %v", name, got, err)
		}
	}
	for _, name := range []string{"pipe", "|", "  x"} {
		if _, err := collections.ParseSeparator(name); !errors.Is(err, collections.ErrInvalid) || !strings.Contains(err.Error(), "separator must be comma, semicolon or tab") {
			t.Fatalf("%q: %v", name, err)
		}
	}
}

func TestExportTimeout(t *testing.T) {
	e := setup(t, collections.Options{ExportTimeout: 200 * time.Millisecond})
	sp := e.team(t, "ops", false, map[string]authz.Role{"lead@x.de": authz.Admin})
	lead := e.actor(t, "lead@x.de")
	c, err := e.store.Create(e.ctx, lead, collections.CreateParams{ParentID: sp.ID, Name: "Partners", Schema: partners()})
	if err != nil {
		t.Fatal(err)
	}
	lead = e.actor(t, "lead@x.de")
	tx, err := e.pool.Begin(e.ctx)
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
	_, err = e.store.Export(e.ctx, lead, c.ID, collections.Export{}, io.Discard, time.Now())
	<-done
	if !errors.Is(err, collections.ErrInvalid) || !strings.Contains(err.Error(), "took longer than 200ms") {
		t.Fatalf("export past its limit: %v", err)
	}
}
