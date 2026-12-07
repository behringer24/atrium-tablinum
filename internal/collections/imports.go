package collections

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/docs"
)

// An import stages the rows of a CSV, from the chat in parts or from a one-time upload link, checks
// them against the schema (dry run) and commits them in one transaction. Nothing reaches the records
// before the commit, and the commit checks the caller's rights again.

// Import is a staged import.
type Import struct {
	ID           uuid.UUID `json:"id"`
	CollectionID uuid.UUID `json:"-"`
	Mode         string    `json:"mode"`
	Header       []string  `json:"header,omitempty"`
	Rows         int       `json:"rows"`
	Bytes        int64     `json:"bytes"`
	ExpiresAt    time.Time `json:"expires_at"`
	// UploadToken is the secret of the upload link, returned once by StartImport; UploadExpires is when
	// the link stops working.
	UploadToken   string     `json:"-"`
	UploadExpires *time.Time `json:"upload_expires_at,omitempty"`
}

// ErrUploadGone is returned for an unknown, used or expired upload link.
var ErrUploadGone = errors.New("this upload link is unknown, was used already or has expired")

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

// StartImport opens an import into a collection. With upload it also returns the secret of a
// one-time upload link.
func (s *Store) StartImport(ctx context.Context, a docs.Actor, id uuid.UUID, mode string, upload bool) (Import, error) {
	c, err := s.writable(ctx, s.pool, a, id, "")
	if err != nil {
		return Import{}, err
	}
	if _, err := s.newWriter(c, a, WriteParams{Mode: mode}, nil); err != nil {
		return Import{}, err
	}
	if mode == "" {
		mode = ModeInsert
		if len(c.Schema.Key) > 0 {
			mode = ModeUpsert
		}
	}
	im := Import{CollectionID: c.ID, Mode: mode, ExpiresAt: time.Now().Add(s.opt.ImportTTL)}
	var tokenHash *string
	if upload {
		im.UploadToken = randomHex(32)
		h := hashToken(im.UploadToken)
		tokenHash = &h
		t := time.Now().Add(s.opt.UploadLinkTTL)
		im.UploadExpires = &t
	}
	if err := s.pool.QueryRow(ctx, `INSERT INTO collection_imports (collection_id, created_by, mode, upload_token, upload_expires_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`, c.ID, a.User.ID, mode, tokenHash, im.UploadExpires, im.ExpiresAt).Scan(&im.ID); err != nil {
		return Import{}, err
	}
	return im, nil
}

func (s *Store) loadImport(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, a docs.Actor, importID uuid.UUID, lock string) (Import, error) {
	var im Import
	var owner uuid.UUID
	err := q.QueryRow(ctx, `SELECT id, collection_id, created_by, mode, header, rows, bytes, expires_at, upload_expires_at
FROM collection_imports WHERE id = $1 AND expires_at > now()`+lock, importID).Scan(
		&im.ID, &im.CollectionID, &owner, &im.Mode, &im.Header, &im.Rows, &im.Bytes, &im.ExpiresAt, &im.UploadExpires)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && owner != a.User.ID {
		return Import{}, ErrNotFound // somebody else's import does not exist for the caller
	}
	return im, err
}

// AddPart adds a part of CSV text (with its header line) to an import from the chat.
func (s *Store) AddPart(ctx context.Context, a docs.Actor, importID uuid.UUID, text string) (Import, error) {
	if len(text) > s.opt.MaxPartBytes {
		return Import{}, invalid("a part has at most %d KB; send the CSV in several parts, each with the header line", s.opt.MaxPartBytes>>10)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Import{}, err
	}
	defer tx.Rollback(ctx)
	im, err := s.loadImport(ctx, tx, a, importID, " FOR UPDATE")
	if err != nil {
		return Import{}, err
	}
	if _, err := s.writable(ctx, tx, a, im.CollectionID, ""); err != nil {
		return Import{}, err
	}
	n, header, err := s.stage(ctx, tx, im, strings.NewReader(text), int64(len(text)))
	if err != nil {
		return Import{}, err
	}
	im.Rows += n
	im.Bytes += int64(len(text))
	im.Header = header
	return im, tx.Commit(ctx)
}

// Upload reads the body of a one-time upload link into the import it belongs to. The link stands for
// the user who opened the import; the commit checks their rights again. The body is first copied to a
// temporary file, removed right after, so that a slow upload holds no database connection.
func (s *Store) Upload(ctx context.Context, token string, body io.Reader) (Import, error) {
	if !s.UploadOpen(ctx, token) {
		return Import{}, ErrUploadGone
	}
	f, err := os.CreateTemp("", "atrium-import-*.csv")
	if err != nil {
		return Import{}, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := io.Copy(f, body); err != nil {
		return Import{}, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return Import{}, err
	}
	body = f
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Import{}, err
	}
	defer tx.Rollback(ctx)
	var (
		im     Import
		active bool
		owner  uuid.UUID
	)
	err = tx.QueryRow(ctx, `SELECT i.id, i.collection_id, i.mode, i.header, i.rows, i.bytes, i.expires_at, i.created_by, u.status = 'active'
FROM collection_imports i JOIN users u ON u.id = i.created_by
WHERE i.upload_token = $1 AND i.upload_expires_at > now() AND i.expires_at > now() FOR UPDATE OF i`, hashToken(token)).Scan(
		&im.ID, &im.CollectionID, &im.Mode, &im.Header, &im.Rows, &im.Bytes, &im.ExpiresAt, &owner, &active)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !active {
		return Import{}, ErrUploadGone
	}
	if err != nil {
		return Import{}, err
	}
	if im.Rows > 0 {
		return Import{}, invalid("this import already holds rows")
	}
	c, err := s.load(ctx, tx, im.CollectionID, "")
	if err != nil {
		return Import{}, err
	}
	cr := &countingReader{r: body}
	n, header, err := s.stage(ctx, tx, im, cr, s.opt.MaxUploadBytes)
	if err != nil {
		return Import{}, err
	}
	// The link works once.
	if _, err := tx.Exec(ctx, `UPDATE collection_imports SET upload_token = NULL, upload_expires_at = NULL, bytes = $2 WHERE id = $1`, im.ID, cr.n); err != nil {
		return Import{}, err
	}
	uploader := docs.Actor{Client: "upload"}
	uploader.User.ID = owner
	if err := s.record(ctx, tx, uploader, c, "import_upload", map[string]any{"collection": c.Slug, "rows": n, "bytes": cr.n}); err != nil {
		return Import{}, err
	}
	im.Rows, im.Header, im.Bytes, im.UploadExpires = n, header, cr.n, nil
	return im, tx.Commit(ctx)
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// stage parses CSV from r and appends its rows to the import; it returns the number of rows added and
// the header.
func (s *Store) stage(ctx context.Context, tx pgx.Tx, im Import, r io.Reader, maxBytes int64) (int, []string, error) {
	cr, err := csvReader(r)
	if err != nil {
		return 0, nil, err
	}
	header, err := readHeader(cr)
	if err != nil {
		return 0, nil, err
	}
	if len(im.Header) > 0 && !slices.Equal(im.Header, header) {
		return 0, nil, invalid("the header line differs from the one of the first part (%s)", strings.Join(im.Header, ", "))
	}
	if len(im.Header) == 0 {
		if _, err := tx.Exec(ctx, `UPDATE collection_imports SET header = $2 WHERE id = $1`, im.ID, header); err != nil {
			return 0, nil, err
		}
	}
	line := im.Rows
	added := 0
	var batch [][]any
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		_, err := tx.CopyFrom(ctx, pgx.Identifier{"collection_import_rows"}, []string{"import_id", "line", "cells"}, pgx.CopyFromRows(batch))
		batch = batch[:0]
		return err
	}
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if strings.Contains(err.Error(), "request body too large") {
				return 0, nil, invalid("the file is larger than %d MB", maxBytes>>20)
			}
			return 0, nil, invalid("row %d cannot be read: %v", line+1, err)
		}
		if rowEmpty(rec) {
			continue
		}
		line++
		added++
		if line > s.opt.MaxImportRows {
			return 0, nil, invalid("an import has at most %d rows", s.opt.MaxImportRows)
		}
		batch = append(batch, []any{im.ID, line, rec})
		if len(batch) >= 2000 {
			if err := flush(); err != nil {
				return 0, nil, err
			}
		}
	}
	if err := flush(); err != nil {
		return 0, nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE collection_imports SET rows = rows + $2 WHERE id = $1`, im.ID, added); err != nil {
		return 0, nil, err
	}
	return added, header, nil
}

// ImportOptions steer the check and the commit.
type ImportOptions struct {
	// Mapping maps a column to a field; "" or "-" ignores the column. Columns not mapped here go to the
	// field of the same name or alias, or else to extra.
	Mapping map[string]string
	// Force adds records although likely duplicates exist (collections without a key).
	Force bool
	// AcceptSkipped commits although some rows are refused; they are left out and listed.
	AcceptSkipped bool
}

// ColumnMap says where a column goes.
type ColumnMap struct {
	Column string `json:"column"`
	Target string `json:"target"` // field, extra or ignored
	Field  string `json:"field,omitempty"`
}

// FieldProposal suggests a field for a column that goes to extra.
type FieldProposal struct {
	Column   string   `json:"column"`
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Choices  []string `json:"choices,omitempty"`
	Filled   int      `json:"filled"`
	Distinct int      `json:"distinct"`
	Hint     string   `json:"hint,omitempty"`
	Samples  []string `json:"samples,omitempty"`
}

// ImportReport is the result of a check or a commit.
type ImportReport struct {
	ImportID  string          `json:"import_id"`
	Mode      string          `json:"mode"`
	Rows      int             `json:"rows"`
	Columns   []ColumnMap     `json:"columns"`
	Result    WriteResult     `json:"result"`
	Proposals []FieldProposal `json:"proposals,omitempty"`
	Committed bool            `json:"committed"`
}

// columns works out where each column goes.
func columns(sc Schema, header []string, mapping map[string]string) ([]ColumnMap, error) {
	out := make([]ColumnMap, len(header))
	used := map[string]string{}
	for i, h := range header {
		cm := ColumnMap{Column: h, Target: "extra"}
		if to, ok := mapping[h]; ok {
			to = strings.TrimSpace(to)
			switch {
			case to == "" || to == "-":
				cm.Target = "ignored"
			default:
				if _, ok := sc.Field(to); !ok {
					return nil, invalid("mapping: %q is not a field of the schema", to)
				}
				cm.Target, cm.Field = "field", to
			}
		} else {
			cn := ColumnName(h)
			for _, f := range sc.Fields {
				match := cn == f.Name || cn == ColumnName(f.Name)
				for _, al := range f.Aliases {
					match = match || cn == ColumnName(al)
				}
				if match {
					cm.Target, cm.Field = "field", f.Name
					break
				}
			}
		}
		if cm.Target == "field" {
			if other, dup := used[cm.Field]; dup {
				return nil, invalid("the columns %q and %q both map to the field %s; map one of them elsewhere or to \"-\"", other, h, cm.Field)
			}
			used[cm.Field] = h
		}
		out[i] = cm
	}
	for k := range mapping {
		if !slices.Contains(header, k) {
			return nil, invalid("mapping: the CSV has no column %q", k)
		}
	}
	return out, nil
}

// rowItem turns a staged row into an item. Empty cells leave a field as it is.
func rowItem(cols []ColumnMap, line int, cells []string) (Item, *Problem) {
	it := Item{Data: map[string]any{}, Line: line}
	if len(cells) > len(cols) && !rowEmpty(cells[len(cols):]) {
		return it, &Problem{"", fmt.Sprintf("has %d cells, the header %d", len(cells), len(cols))}
	}
	for i, cm := range cols {
		if i >= len(cells) || strings.TrimSpace(cells[i]) == "" || cm.Target == "ignored" {
			continue
		}
		if cm.Target == "field" {
			it.Data[cm.Field] = cells[i]
		} else {
			it.Data[cm.Column] = cells[i]
		}
	}
	return it, nil
}

// CheckImport checks a staged import against the schema and reports what a commit would do.
func (s *Store) CheckImport(ctx context.Context, a docs.Actor, importID uuid.UUID, o ImportOptions) (ImportReport, error) {
	return s.runImport(ctx, a, importID, o, true)
}

// CommitImport writes a staged import in one transaction and removes it.
func (s *Store) CommitImport(ctx context.Context, a docs.Actor, importID uuid.UUID, o ImportOptions) (ImportReport, error) {
	return s.runImport(ctx, a, importID, o, false)
}

func (s *Store) runImport(ctx context.Context, a docs.Actor, importID uuid.UUID, o ImportOptions, dryRun bool) (ImportReport, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ImportReport{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout = '30min'`); err != nil {
		return ImportReport{}, err
	}
	im, err := s.loadImport(ctx, tx, a, importID, " FOR UPDATE")
	if err != nil {
		return ImportReport{}, err
	}
	if im.Rows == 0 {
		return ImportReport{}, invalid("the import holds no rows yet: send CSV parts (action add) or upload the file to the link")
	}
	c, err := s.writable(ctx, tx, a, im.CollectionID, " FOR SHARE OF c")
	if err != nil {
		return ImportReport{}, err
	}
	cols, err := columns(c.Schema, im.Header, o.Mapping)
	if err != nil {
		return ImportReport{}, err
	}
	rep := ImportReport{ImportID: im.ID.String(), Mode: im.Mode, Rows: im.Rows, Columns: cols}
	// First pass: keys that appear more than once, and what the columns for extra hold.
	dupKeys := map[string]bool{}
	seen := map[string]bool{}
	prof := newProfiler(cols)
	if err := eachRow(ctx, tx, im.ID, func(line int, cells []string) error {
		prof.add(cells)
		it, p := rowItem(cols, line, cells)
		if p != nil || len(c.Schema.Key) == 0 {
			return nil
		}
		data := map[string]any{}
		c.Schema.applyPatch(data, map[string]ExtraValue{}, it.Data, patchOpts{lenient: true})
		if k, _, err := c.Schema.KeyOf(data); err == nil {
			if seen[k] {
				dupKeys[k] = true
			}
			seen[k] = true
		}
		return nil
	}); err != nil {
		return ImportReport{}, err
	}
	seen = nil
	w, err := s.newWriter(c, a, WriteParams{Mode: im.Mode, Lenient: true, DryRun: dryRun, Force: o.Force, SkipInvalid: o.AcceptSkipped}, tx)
	if err != nil {
		return ImportReport{}, err
	}
	w.dupKeys = dupKeys
	var (
		items   []Item
		refused []ItemResult
		index   int
	)
	run := func() error {
		if len(items) == 0 {
			return nil
		}
		err := w.chunk(ctx, items, index)
		index += len(items)
		items = items[:0]
		return err
	}
	if err := eachRow(ctx, tx, im.ID, func(line int, cells []string) error {
		it, p := rowItem(cols, line, cells)
		if p != nil {
			refused = append(refused, ItemResult{Index: line - 1, Line: line, Action: ActRefused, Problems: []Problem{*p}})
			return nil
		}
		items = append(items, it)
		if len(items) >= 2000 {
			return run()
		}
		return nil
	}); err != nil {
		return ImportReport{}, err
	}
	if err := run(); err != nil {
		return ImportReport{}, err
	}
	w.res.Refused += len(refused)
	w.res.Items = append(refused, w.res.Items...)
	if len(w.res.Items) > maxItemResults {
		w.res.Items, w.res.ItemsCut = w.res.Items[:maxItemResults], true
	}
	sort.SliceStable(w.res.Items, func(i, j int) bool { return w.res.Items[i].Line < w.res.Items[j].Line })
	rep.Proposals = prof.proposals(c.Schema)
	if dryRun {
		w.res.Written = false
		rep.Result = w.res
		return rep, nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM collection_imports WHERE id = $1`, im.ID); err != nil {
		return ImportReport{}, err
	}
	res, err := w.finish(ctx, "import_commit", map[string]any{"rows": im.Rows})
	if err != nil {
		return ImportReport{}, err
	}
	rep.Result, rep.Committed = res, res.Written
	return rep, nil
}

// eachRow calls fn for every staged row in order, reading in batches.
func eachRow(ctx context.Context, tx pgx.Tx, importID uuid.UUID, fn func(line int, cells []string) error) error {
	last := 0
	for {
		rows, err := tx.Query(ctx, `SELECT line, cells FROM collection_import_rows WHERE import_id = $1 AND line > $2 ORDER BY line LIMIT 5000`, importID, last)
		if err != nil {
			return err
		}
		type row struct {
			line  int
			cells []string
		}
		var batch []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.line, &r.cells); err != nil {
				rows.Close()
				return err
			}
			batch = append(batch, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(batch) == 0 {
			return nil
		}
		for _, r := range batch {
			last = r.line
			if err := fn(r.line, r.cells); err != nil {
				return err
			}
		}
	}
}

// CancelImport removes an import that is not needed any more.
func (s *Store) CancelImport(ctx context.Context, a docs.Actor, importID uuid.UUID) error {
	im, err := s.loadImport(ctx, s.pool, a, importID, "")
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `DELETE FROM collection_imports WHERE id = $1`, im.ID)
	return err
}

// PurgeImports deletes imports that were not committed in time.
func (s *Store) PurgeImports(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM collection_imports WHERE expires_at < now()`)
	return tag.RowsAffected(), err
}

// ImportsOf lists the open imports of the caller in a collection.
func (s *Store) ImportsOf(ctx context.Context, a docs.Actor, id uuid.UUID) ([]Import, error) {
	if !a.Roles.Can(id, authz.Reader) {
		return nil, ErrNotFound
	}
	rows, err := s.pool.Query(ctx, `SELECT id, collection_id, mode, header, rows, bytes, expires_at, upload_expires_at
FROM collection_imports WHERE collection_id = $1 AND created_by = $2 AND expires_at > now() ORDER BY created_at`, id, a.User.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Import
	for rows.Next() {
		var im Import
		if err := rows.Scan(&im.ID, &im.CollectionID, &im.Mode, &im.Header, &im.Rows, &im.Bytes, &im.ExpiresAt, &im.UploadExpires); err != nil {
			return nil, err
		}
		out = append(out, im)
	}
	return out, rows.Err()
}

// profiler looks at the columns that go to extra, to propose fields for them.
type profiler struct {
	cols  []ColumnMap
	stats map[int]*colStat
}

type colStat struct {
	filled                               int
	distinct                             map[string]bool
	samples                              []string
	ints, decDot, decComma, dates, bools int
	maxLen                               int
}

func newProfiler(cols []ColumnMap) *profiler {
	p := &profiler{cols: cols, stats: map[int]*colStat{}}
	for i, c := range cols {
		if c.Target == "extra" {
			p.stats[i] = &colStat{distinct: map[string]bool{}}
		}
	}
	return p
}

var (
	plainInt  = regexp.MustCompile(`^[+-]?\d+$`)
	dotNum    = regexp.MustCompile(`^[+-]?(\d{1,3}(,\d{3})+|\d+)(\.\d+)?$`)
	commaNum  = regexp.MustCompile(`^[+-]?(\d{1,3}(\.\d{3})+|\d+)(,\d+)?$`)
	isoDate   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	germanDay = regexp.MustCompile(`^\d{1,2}\.\d{1,2}\.\d{4}$`)
)

func (p *profiler) add(cells []string) {
	for i, st := range p.stats {
		if i >= len(cells) {
			continue
		}
		v := strings.TrimSpace(cells[i])
		if v == "" {
			continue
		}
		st.filled++
		if len(st.distinct) <= 50 {
			st.distinct[v] = true
		}
		if len(st.samples) < 3 && !slices.Contains(st.samples, v) {
			sample := v
			if len(sample) > 60 {
				sample = sample[:60] + "…"
			}
			st.samples = append(st.samples, sample)
		}
		st.maxLen = max(st.maxLen, len(v))
		switch {
		case plainInt.MatchString(v):
			st.ints++
		case dotNum.MatchString(v):
			st.decDot++
		case commaNum.MatchString(v):
			st.decComma++
		}
		if isoDate.MatchString(v) || germanDay.MatchString(v) {
			st.dates++
		}
		switch strings.ToLower(v) {
		case "true", "false", "yes", "no", "ja", "nein", "x", "wahr", "falsch":
			st.bools++
		}
	}
}

func (p *profiler) proposals(sc Schema) []FieldProposal {
	var out []FieldProposal
	for i, c := range p.cols {
		st := p.stats[i]
		if st == nil || st.filled == 0 {
			continue
		}
		fp := FieldProposal{Column: c.Column, Name: ColumnName(c.Column), Filled: st.filled, Distinct: len(st.distinct), Samples: st.samples}
		if fp.Name == "" || !nameRe.MatchString(fp.Name) || slices.Contains(reserved, fp.Name) {
			fp.Name = "field_" + itoa(i+1)
		}
		if _, taken := sc.Field(fp.Name); taken {
			fp.Name += "_2"
		}
		switch {
		case st.ints == st.filled:
			fp.Type = TypeInteger
		case st.ints+st.decDot == st.filled:
			fp.Type = TypeNumber
		case st.ints+st.decComma == st.filled:
			fp.Type, fp.Hint = TypeNumber, "decimal_comma"
		case st.dates == st.filled:
			fp.Type = TypeDate
		case st.bools == st.filled:
			fp.Type = TypeBoolean
		case len(st.distinct) <= 20 && st.filled >= 2*len(st.distinct) && st.maxLen <= MaxChoiceLen:
			fp.Type = TypeChoice
			for v := range st.distinct {
				fp.Choices = append(fp.Choices, v)
			}
			sort.Strings(fp.Choices)
		default:
			fp.Type = TypeText
		}
		if len(st.distinct) > 50 {
			fp.Distinct = 51 // more than 50
		}
		out = append(out, fp)
	}
	return out
}

// UploadOpen tells whether an upload link exists and still works, without using it.
func (s *Store) UploadOpen(ctx context.Context, token string) bool {
	var ok bool
	_ = s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM collection_imports WHERE upload_token = $1 AND upload_expires_at > now() AND expires_at > now())`,
		hashToken(token)).Scan(&ok)
	return ok
}
