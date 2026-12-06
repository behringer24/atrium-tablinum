package collections

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/docs"
)

// An export writes the records of a collection to a file on the server's side, all of them or those a
// filter picks out, with the same filter, fields and order as a query: the records never pass through
// an assistant. It reads them in one statement of one snapshot, so that the file shows one state of the
// collection and its schema, even while others write.

// Export formats.
const (
	FormatCSV  = "csv"
	FormatJSON = "json"
)

// exportFormatVersion is the version of the layout of an export, named in its manifest.
const exportFormatVersion = 1

// Export describes the file of an export.
type Export struct {
	Filter map[string]any
	// Select lists the fields, in their order; empty = all fields of the schema.
	Select []string
	Sort   []SortKey
	// Format is FormatCSV (the default) or FormatJSON.
	Format string
	// Separator separates the values of a CSV: ',' (the default), ';' or '\t'.
	Separator rune
	// DecimalComma writes the numbers of a CSV with a decimal comma (1234,5).
	DecimalComma bool
	// Raw writes the texts of a CSV unchanged. Otherwise a text that a spreadsheet would take for a
	// formula gets a leading apostrophe (csvSafe).
	Raw bool
	// Extra adds the values kept in extra, Metadata the ID, revision and time of the last change of
	// every record.
	Extra    bool
	Metadata bool
	// Zip writes a ZIP with the file, the schema (schema.json) and a manifest (manifest.json).
	Zip bool

	// via names, in the audit entry, the export that took the collection along (ExportInto).
	via string
}

// exportSink is where an export writes: a plain file to w, or the files of a bundle into the archive zw,
// below the folder dir. own says that the archive is the export's own and is closed by it.
type exportSink struct {
	w   io.Writer
	zw  *zip.Writer
	dir string
	own bool
}

// ExportResult says what an export wrote.
type ExportResult struct {
	Collection Collection
	Records    int
	// Escaped counts the texts of a CSV that got an apostrophe.
	Escaped int
}

// errSeparator is the message for a separator an export does not know.
const errSeparator = "separator must be comma, semicolon or tab"

// separators maps the names of a separator to the separators of a CSV; empty is the default comma.
var separators = map[string]rune{"": ',', "comma": ',', ",": ',', "semicolon": ';', ";": ';', "tab": '\t'}

// ParseSeparator reads the name of a CSV separator: comma (the default, also when empty), semicolon or
// tab, or the character itself.
func ParseSeparator(name string) (rune, error) {
	// A tab is checked before the spaces around a name are cut, which would leave nothing of it.
	if name == "\t" {
		return '\t', nil
	}
	sep, ok := separators[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return 0, invalid(errSeparator)
	}
	return sep, nil
}

// normalize checks the description of the file and fills in its defaults.
func (e *Export) normalize() error {
	switch e.Format {
	case "":
		e.Format = FormatCSV
	case FormatCSV, FormatJSON:
	default:
		return invalid("format must be csv or json")
	}
	switch e.Separator {
	case 0:
		e.Separator = ','
	case ',', ';', '\t':
	default:
		return invalid(errSeparator)
	}
	if e.Format == FormatJSON && (e.DecimalComma || e.Raw || e.Separator != ',') {
		return invalid("separator, decimal_comma and raw are for csv; json keeps every value unchanged")
	}
	return nil
}

// FileName is the name of the file a download gets: the slug of the collection, the date and the
// format, or zip.
func (e Export) FileName(c Collection, now time.Time) string {
	if e.Zip {
		return c.Slug + "-" + now.UTC().Format("2006-01-02") + ".zip"
	}
	return e.dataName(c, now)
}

// dataName is the name of the file with the records (inside the ZIP, if there is one).
func (e Export) dataName(c Collection, now time.Time) string {
	ext := e.Format
	if ext == "" {
		ext = FormatCSV
	}
	return c.Slug + "-" + now.UTC().Format("2006-01-02") + "." + ext
}

// exportable checks that the caller may export the collection. Only those who manage it do: an export
// takes out all records at once, more than reading them a page at a time. A reader is told that the
// right is missing; to anybody else the collection does not exist.
func exportable(a docs.Actor, c Collection) error {
	if CanManage(a, c) {
		return nil
	}
	if !c.Archived && a.Roles.Can(c.ID, authz.Reader) {
		return ErrForbidden
	}
	return ErrNotFound
}

// CheckExport checks an export before its link is handed out: the right of the caller and that the
// filter, fields and order fit the schema. Records is the number of records the export would hold now,
// when it can be told quickly (nil when counting took longer than a query may).
func (s *Store) CheckExport(ctx context.Context, a docs.Actor, id uuid.UUID, e Export) (c Collection, records *int, err error) {
	c, err = s.Get(ctx, a, id)
	if err != nil {
		return Collection{}, nil, err
	}
	if err := exportable(a, c); err != nil {
		return Collection{}, nil, err
	}
	if err := e.normalize(); err != nil {
		return Collection{}, nil, err
	}
	ps, err := planSelection(c, e.Filter, e.Sort, e.Select)
	if err != nil {
		return Collection{}, nil, err
	}
	var n int
	if len(e.Filter) == 0 {
		cnt, err := loadCounts(ctx, s.pool, c.ID)
		if err != nil {
			return Collection{}, nil, err
		}
		return c, &cnt.Objects, nil
	}
	err = s.readTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM collection_objects o WHERE `+ps.where, ps.args[:ps.whereArgs]...).Scan(&n)
	})
	var te *TimeoutError
	if errors.As(err, &te) {
		return c, nil, nil
	}
	if err != nil {
		return Collection{}, nil, err
	}
	return c, &n, nil
}

// Export writes the file of an export to w. The rights are checked again, in the snapshot the records
// are read in. An error after the first bytes leaves w with an incomplete file: the caller must not
// hand it on as complete.
func (s *Store) Export(ctx context.Context, a docs.Actor, id uuid.UUID, e Export, w io.Writer, now time.Time) (ExportResult, error) {
	sink := exportSink{w: w}
	if e.Zip {
		sink = exportSink{zw: zip.NewWriter(w), own: true}
	}
	return s.export(ctx, a, id, e, sink, now)
}

// ExportInto writes the bundle of a collection (the file with the records, schema.json and manifest.json)
// into an archive the caller writes and closes, below the folder dir ("sales/collections/partners/"). It
// is how the export of a space takes its collections along; via names that export in the audit entry.
// Before anything is written, the rights are checked like for Export: ErrNotFound or ErrForbidden then
// leave the archive as it was.
func (s *Store) ExportInto(ctx context.Context, a docs.Actor, id uuid.UUID, e Export, zw *zip.Writer, dir, via string, now time.Time) (ExportResult, error) {
	e.Zip = true
	e.via = via
	return s.export(ctx, a, id, e, exportSink{zw: zw, dir: dir}, now)
}

func (s *Store) export(ctx context.Context, a docs.Actor, id uuid.UUID, e Export, sink exportSink, now time.Time) (ExportResult, error) {
	if err := e.normalize(); err != nil {
		return ExportResult{}, err
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return ExportResult{}, err
	}
	defer tx.Rollback(ctx)
	// One statement reads every record, so the limit of a query does not fit; plan it with its values
	// like every query (readTx).
	if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL statement_timeout = %d", s.opt.ExportTimeout.Milliseconds())); err != nil {
		return ExportResult{}, err
	}
	if _, err := tx.Exec(ctx, "SET LOCAL plan_cache_mode = force_custom_plan"); err != nil {
		return ExportResult{}, err
	}
	// The collection is read in the snapshot of its records, so that schema and records match.
	c, err := s.load(ctx, tx, id, "")
	if err != nil {
		return ExportResult{}, err
	}
	if err := exportable(a, c); err != nil {
		return ExportResult{}, err
	}
	fields := e.Select
	if len(fields) == 0 {
		for _, f := range c.Schema.Fields {
			fields = append(fields, f.Name)
		}
	}
	ps, err := planSelection(c, e.Filter, e.Sort, fields)
	if err != nil {
		return ExportResult{}, err
	}
	res := ExportResult{Collection: c}
	zw := sink.zw
	out := sink.w
	if zw != nil {
		if out, err = zw.CreateHeader(&zip.FileHeader{Name: sink.dir + e.dataName(c, now), Method: zip.Deflate, Modified: now}); err != nil {
			return ExportResult{}, err
		}
	}
	bw := bufio.NewWriterSize(out, 64<<10)
	var rw recordWriter
	if e.Format == FormatJSON {
		rw = &jsonRecords{w: bw, e: e, fields: ps.sel}
	} else {
		rw = newCSVRecords(bw, e, c.Schema, ps.sel)
	}
	if err := rw.begin(); err != nil {
		return ExportResult{}, err
	}
	rows, err := tx.Query(ctx, `SELECT o.id, o.revision, o.data, o.extra, o.updated_at FROM collection_objects o WHERE `+ps.where+
		` ORDER BY `+strings.Join(ps.order, ", "), ps.args...)
	if err != nil {
		return ExportResult{}, exportErr(err, s.opt.ExportTimeout)
	}
	for rows.Next() {
		var (
			o           Object
			oid         uuid.UUID
			data, extra []byte
		)
		if err := rows.Scan(&oid, &o.Revision, &data, &extra, &o.UpdatedAt); err != nil {
			rows.Close()
			return ExportResult{}, err
		}
		o.ID = oid.String()
		if o.Data, err = decodeData(data); err != nil {
			rows.Close()
			return ExportResult{}, err
		}
		if e.Extra {
			if o.Extra, err = decodeExtra(extra); err != nil {
				rows.Close()
				return ExportResult{}, err
			}
		}
		if err := rw.write(o); err != nil {
			rows.Close()
			return ExportResult{}, err
		}
		res.Records++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return ExportResult{}, exportErr(err, s.opt.ExportTimeout)
	}
	if err := rw.end(); err != nil {
		return ExportResult{}, err
	}
	if err := bw.Flush(); err != nil {
		return ExportResult{}, err
	}
	res.Escaped = rw.escaped()
	if zw != nil {
		if err := writeZipJSON(zw, sink.dir+"schema.json", now, exportSchema(c)); err != nil {
			return ExportResult{}, err
		}
		if err := writeZipJSON(zw, sink.dir+"manifest.json", now, exportManifest(c, e, ps.sel, res, now)); err != nil {
			return ExportResult{}, err
		}
		if sink.own {
			if err := zw.Close(); err != nil {
				return ExportResult{}, err
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return ExportResult{}, err
	}
	details := map[string]any{"collection": c.Slug, "records": res.Records, "format": e.Format, "fields": len(ps.sel),
		"filtered": len(e.Filter) > 0, "zip": e.Zip}
	if e.via != "" {
		details["via"] = e.via
	}
	if err := s.record(ctx, s.pool, a, c, "collection_export", details); err != nil {
		return res, err
	}
	return res, nil
}

// exportErr words a statement that hit the limit of an export.
func exportErr(err error, limit time.Duration) error {
	if strings.Contains(err.Error(), "statement timeout") {
		return invalid("the export took longer than %s", limit)
	}
	return err
}

// ---- files ---------------------------------------------------------------------------------

type recordWriter interface {
	begin() error
	write(o Object) error
	end() error
	escaped() int
}

// csvRecords writes a CSV as spreadsheets read it: UTF-8 with a byte order mark (so that Excel knows the
// encoding), a header line with the field names, lines ended by CRLF. The values are written so that
// an import into the collection reads them back: numbers exactly (with a decimal comma when asked),
// dates as YYYY-MM-DD, yes/no as true and false, a list with the separator of its field, an empty cell
// for a missing value.
type csvRecords struct {
	bw     *bufio.Writer
	w      *csv.Writer
	e      Export
	fields []Field
	n      int
}

func newCSVRecords(bw *bufio.Writer, e Export, sc Schema, names []string) *csvRecords {
	r := &csvRecords{bw: bw, w: csv.NewWriter(bw), e: e}
	r.w.Comma = e.Separator
	r.w.UseCRLF = true
	for _, n := range names {
		f, _ := sc.Field(n)
		r.fields = append(r.fields, f)
	}
	return r
}

func (r *csvRecords) begin() error {
	if _, err := r.bw.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		return err
	}
	var head []string
	if r.e.Metadata {
		head = append(head, "id", "revision", "updated_at")
	}
	for _, f := range r.fields {
		head = append(head, f.Name)
	}
	if r.e.Extra {
		head = append(head, "extra")
	}
	return r.w.Write(head)
}

func (r *csvRecords) write(o Object) error {
	row := make([]string, 0, len(r.fields)+4)
	if r.e.Metadata {
		row = append(row, o.ID, itoa(o.Revision), o.UpdatedAt.UTC().Format(time.RFC3339))
	}
	for _, f := range r.fields {
		row = append(row, r.cell(f, o.Data[f.Name]))
	}
	if r.e.Extra {
		x := ""
		if len(o.Extra) > 0 {
			b, err := marshalJSON(o.Extra)
			if err != nil {
				return err
			}
			x = string(b)
		}
		row = append(row, x)
	}
	return r.w.Write(row)
}

func (r *csvRecords) cell(f Field, v any) string {
	var s string
	switch x := v.(type) {
	case nil:
		return ""
	case Number:
		s = string(x)
		if r.e.DecimalComma {
			s = strings.Replace(s, ".", ",", 1)
		}
		return s
	case bool:
		if x {
			return "true"
		}
		return "false"
	case string:
		s = x
	case []any:
		sep := f.ListSeparator
		if sep == "" {
			sep = ";"
		}
		items := make([]string, len(x))
		for i, it := range x {
			items[i] = fmt.Sprint(it)
		}
		s = strings.Join(items, sep+" ")
	default:
		s = fmt.Sprint(x)
	}
	if f.Type == TypeDate || r.e.Raw {
		return s
	}
	if safe, changed := csvSafe(s); changed {
		r.n++
		return safe
	}
	return s
}

// csvSafe puts an apostrophe before a text that a spreadsheet would take for a formula: one that starts
// with =, +, -, @, a tab or a carriage return. A spreadsheet shows the text then as it is, and the
// apostrophe is not part of the cell.
func csvSafe(s string) (string, bool) {
	if s == "" {
		return s, false
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s, true
	}
	return s, false
}

func (r *csvRecords) end() error {
	r.w.Flush()
	return r.w.Error()
}

func (r *csvRecords) escaped() int { return r.n }

// jsonRecords writes a JSON array with one object per record and line: the fields in the chosen order
// (a field without a value is left out), with id, revision and updated_at first when asked and extra
// last. Numbers are exact, nothing is changed.
type jsonRecords struct {
	w      *bufio.Writer
	e      Export
	fields []string
	n      int
}

func (r *jsonRecords) begin() error {
	_, err := r.w.WriteString("[")
	return err
}

func (r *jsonRecords) write(o Object) error {
	sep := ",\n"
	if r.n == 0 {
		sep = "\n"
	}
	r.n++
	if _, err := r.w.WriteString(sep + "{"); err != nil {
		return err
	}
	first := true
	put := func(k string, v any) error {
		b, err := marshalJSON(v)
		if err != nil {
			return err
		}
		if !first {
			if err := r.w.WriteByte(','); err != nil {
				return err
			}
		}
		first = false
		kb, _ := marshalJSON(k)
		if _, err := r.w.Write(kb); err != nil {
			return err
		}
		if err := r.w.WriteByte(':'); err != nil {
			return err
		}
		_, err = r.w.Write(b)
		return err
	}
	if r.e.Metadata {
		if err := put("id", o.ID); err != nil {
			return err
		}
		if err := put("revision", o.Revision); err != nil {
			return err
		}
		if err := put("updated_at", o.UpdatedAt.UTC().Format(time.RFC3339)); err != nil {
			return err
		}
	}
	for _, n := range r.fields {
		if v, ok := o.Data[n]; ok && v != nil {
			if err := put(n, v); err != nil {
				return err
			}
		}
	}
	if r.e.Extra && len(o.Extra) > 0 {
		if err := put("extra", o.Extra); err != nil {
			return err
		}
	}
	return r.w.WriteByte('}')
}

func (r *jsonRecords) end() error {
	end := "]\n"
	if r.n > 0 {
		end = "\n]\n"
	}
	_, err := r.w.WriteString(end)
	return err
}

func (r *jsonRecords) escaped() int { return 0 }

// marshalJSON encodes like json.Marshal, without escaping <, > and & (the file is no web page).
func marshalJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

func writeZipJSON(zw *zip.Writer, name string, now time.Time, v any) error {
	f, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: now})
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return err
}

// exportSchema is schema.json of a ZIP: the collection and its complete field catalogue, so that the
// records can be read and imported again with the same types, units and import hints.
func exportSchema(c Collection) any {
	return map[string]any{
		"collection":     map[string]any{"name": c.Name, "slug": c.Slug, "description": c.Description},
		"schema_version": c.Version,
		"fields":         c.Schema.Fields,
		"key":            nonNilStr(c.Schema.Key),
		"compare":        nonNilStr(c.Schema.Compare),
	}
}

// exportManifest is manifest.json of a ZIP: what the file holds and how it is written. It says whether
// a filter chose the records, never the values of the filter.
func exportManifest(c Collection, e Export, fields []string, res ExportResult, now time.Time) any {
	m := map[string]any{
		"format_version": exportFormatVersion,
		"collection":     map[string]any{"id": c.ID, "name": c.Name, "slug": c.Slug},
		"schema_version": c.Version,
		"exported_at":    now.UTC().Format(time.RFC3339),
		"file":           e.dataName(c, now),
		"format":         e.Format,
		"records":        res.Records,
		"fields":         fields,
		"filtered":       len(e.Filter) > 0,
		"archived":       c.Archived,
		"include_extra":  e.Extra,
		"include_ids":    e.Metadata,
	}
	if len(e.Sort) > 0 {
		m["sort"] = e.Sort
	}
	if e.Format == FormatCSV {
		m["csv"] = map[string]any{"separator": string(e.Separator), "decimal_comma": e.DecimalComma,
			"formulas_escaped": !e.Raw, "escaped_values": res.Escaped, "encoding": "UTF-8 with byte order mark"}
	}
	return m
}
