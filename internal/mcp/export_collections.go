package mcpserver

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/behringer24/atrium-tablinum/internal/collections"
	"github.com/behringer24/atrium-tablinum/internal/docs"
)

// export_objects hands out a link to a file with the records of a collection, made on the server's side
// at the download (collections/export.go), so that the records never pass through the assistant. The
// link is the one of export_knowledge (export.go): signed, single-use, ten minutes. What it exports is
// kept in memory under a random id that the link names, so that a long filter does not make a long
// link; like the key of the links, it does not survive a restart.

// collectionScope marks the scope of a link that exports records.
const collectionScope = "collection:"

// maxPendingPerUser bounds the export links of records a user holds at once.
const maxPendingPerUser = 10

type pendingExport struct {
	user       uuid.UUID
	collection uuid.UUID
	spec       collections.Export
	expires    time.Time
}

// pendingExports keeps what the open links of export_objects export.
type pendingExports struct {
	mu   sync.Mutex
	jobs map[string]pendingExport
}

func newPendingExports() *pendingExports {
	return &pendingExports{jobs: map[string]pendingExport{}}
}

// put keeps an export until its link expires and returns its id.
func (p *pendingExports) put(job pendingExport, now time.Time) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	mine := 0
	for id, j := range p.jobs {
		switch {
		case !now.Before(j.expires):
			delete(p.jobs, id)
		case j.user == job.user:
			mine++
		}
	}
	if mine >= maxPendingPerUser {
		return "", userErr(fmt.Sprintf("You hold %d export links that were not used yet. Use one of them, or wait until they expire (ten minutes).", mine))
	}
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic("no randomness: " + err.Error())
	}
	id := base64.RawURLEncoding.EncodeToString(b)
	p.jobs[id] = job
	return id, nil
}

// get returns the export of a link of the user, without using it up.
func (p *pendingExports) get(id string, user uuid.UUID, now time.Time) (pendingExport, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	j, ok := p.jobs[id]
	if !ok || j.user != user || !now.Before(j.expires) {
		return pendingExport{}, false
	}
	return j, true
}

func (p *pendingExports) drop(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.jobs, id)
}

// ---- tool ------------------------------------------------------------------------------

type exportObjectsIn struct {
	Collection   string         `json:"collection" jsonschema:"The collection: slug or name"`
	Filter       map[string]any `json:"filter,omitempty" jsonschema:"Only the records this filter picks out, as in query_objects; default all records"`
	Select       []string       `json:"select,omitempty" jsonschema:"Only these fields, in this order; default all fields of the schema"`
	Sort         []sortIn       `json:"sort,omitempty" jsonschema:"Order, at most 3 fields, as in query_objects; default the order of the record ids"`
	Format       string         `json:"format,omitempty" jsonschema:"csv (default, for spreadsheets) or json (every value exactly as stored)"`
	Separator    string         `json:"separator,omitempty" jsonschema:"csv: comma (default), semicolon (for a spreadsheet with German settings) or tab"`
	DecimalComma bool           `json:"decimal_comma,omitempty" jsonschema:"csv: numbers with a decimal comma (1234,5), for a spreadsheet with German settings"`
	Raw          bool           `json:"raw,omitempty" jsonschema:"csv: texts unchanged. By default a text that a spreadsheet would run as a formula (starting with =, +, -, @) gets a leading apostrophe"`
	Extra        bool           `json:"include_extra,omitempty" jsonschema:"true = also the values kept in extra (did not fit the schema)"`
	Metadata     bool           `json:"include_ids,omitempty" jsonschema:"true = also id, revision and time of the last change of every record"`
	Zip          bool           `json:"zip,omitempty" jsonschema:"true = a ZIP with the file, the schema (schema.json) and a manifest (manifest.json)"`
}

type downloadInfo struct {
	URL        string `json:"url"`
	File       string `json:"file"`
	ExpiresAt  string `json:"expires_at"`
	Curl       string `json:"curl"`
	PowerShell string `json:"powershell"`
}

type exportObjectsOut struct {
	Collection string `json:"collection"`
	// Records is the number of records the export holds now, where it could be counted quickly.
	Records  *int         `json:"records,omitempty"`
	Download downloadInfo `json:"download"`
	Message  string       `json:"message"`
}

// separators maps the names of export_objects to the separators of a CSV.
var separators = map[string]rune{"": ',', "comma": ',', ",": ',', "semicolon": ';', ";": ';', "tab": '\t', "\t": '\t'}

func (s *Server) exportObjects(ctx context.Context, c *call, in exportObjectsIn) (exportObjectsOut, error) {
	col, err := s.resolveCollection(ctx, c.Actor, in.Collection, true)
	if err != nil {
		return exportObjectsOut{}, err
	}
	sep, ok := separators[strings.ToLower(strings.TrimSpace(in.Separator))]
	if !ok {
		return exportObjectsOut{}, userErr("separator must be comma, semicolon or tab.")
	}
	spec := collections.Export{Filter: in.Filter, Select: in.Select, Format: strings.ToLower(strings.TrimSpace(in.Format)),
		DecimalComma: in.DecimalComma, Raw: in.Raw, Extra: in.Extra, Metadata: in.Metadata, Zip: in.Zip}
	if spec.Format != collections.FormatJSON {
		spec.Separator = sep
	}
	for _, sk := range in.Sort {
		spec.Sort = append(spec.Sort, collections.SortKey{Field: sk.Field, Desc: sk.Desc})
	}
	col, records, err := s.Collections.CheckExport(ctx, c.Actor, col.ID, spec)
	if errors.Is(err, collections.ErrForbidden) {
		return exportObjectsOut{}, errors.Join(err, errors.New("Only the admins of a collection export it (space_contacts names them); "+
			"query_objects reads the records a page at a time."))
	}
	if err != nil {
		return exportObjectsOut{}, err
	}
	now := time.Now()
	id, err := s.collExports.put(pendingExport{user: c.Actor.User.ID, collection: col.ID, spec: spec, expires: now.Add(exportLinkTTL)}, now)
	if err != nil {
		return exportObjectsOut{}, err
	}
	url := strings.TrimRight(s.set.BaseURL, "/") + "/export/" + s.exports.issue(c.Actor.User.ID, collectionScope+id, now)
	file := spec.FileName(col, now)
	out := exportObjectsOut{Collection: col.Name, Records: records, Download: downloadInfo{URL: url, File: file,
		ExpiresAt:  now.Add(exportLinkTTL).UTC().Format(time.RFC3339),
		Curl:       `curl --fail -sS -o "` + file + `" "` + url + `"`,
		PowerShell: `Invoke-WebRequest -Uri "` + url + `" -OutFile "` + file + `"`}}
	out.Message = "Give the link to the user, who opens it in a browser; if you can run commands and the user wants the file on this machine, " +
		"download it with the command instead, and do not read the records into the chat unless the user asks. The link works once, for ten minutes; " +
		"do not show it elsewhere: whoever has it can download the records. The file holds the records as they are at the download."
	return out, nil
}

// ---- download --------------------------------------------------------------------------

// serveCollectionExport streams the file of an export_objects link. serveExport has checked the link,
// the account and the rate; the right is checked again here and once more in the snapshot of the
// records.
func (s *Server) serveCollectionExport(w http.ResponseWriter, r *http.Request, claims linkClaims, a docs.Actor, now time.Time) {
	ctx := r.Context()
	id := strings.TrimPrefix(claims.Scope, collectionScope)
	job, ok := s.collExports.get(id, a.User.ID, now)
	if !ok || s.Collections == nil {
		http.Error(w, "this link is not valid or has expired", http.StatusNotFound)
		return
	}
	col, _, err := s.Collections.CheckExport(ctx, a, job.collection, job.spec)
	if err != nil {
		if errors.Is(err, collections.ErrInvalid) {
			http.Error(w, "the collection changed since the link was made; ask for a new one", http.StatusConflict)
			return
		}
		http.Error(w, "this link is not valid or has expired", http.StatusNotFound)
		return
	}
	select {
	case s.exportSlots <- struct{}{}:
		defer func() { <-s.exportSlots }()
	default:
		w.Header().Set("Retry-After", "30")
		http.Error(w, "other exports are running, please try again in a moment", http.StatusServiceUnavailable)
		return
	}
	if !s.exports.consume(claims, now) {
		http.Error(w, "this link is not valid or has expired", http.StatusNotFound)
		return
	}
	s.collExports.drop(id)
	ct := "text/csv; charset=utf-8"
	switch {
	case job.spec.Zip:
		ct = "application/zip"
	case job.spec.Format == collections.FormatJSON:
		ct = "application/json"
	}
	cw := &countingWriter{w: w}
	res, err := s.Collections.Export(ctx, a, job.collection, job.spec, &headerWriter{w: cw, start: func() {
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", job.spec.FileName(col, now)))
	}}, now)
	if err != nil {
		if cw.n == 0 {
			switch {
			case errors.Is(err, collections.ErrNotFound), errors.Is(err, collections.ErrForbidden):
				http.Error(w, "this link is not valid or has expired", http.StatusNotFound)
			case errors.Is(err, collections.ErrInvalid):
				http.Error(w, strings.TrimPrefix(err.Error(), collections.ErrInvalid.Error()+"\n"), http.StatusServiceUnavailable)
			default:
				slog.Error("Export of records failed before it began", "user", a.User.ID, "error", err)
				http.Error(w, "internal error", http.StatusInternalServerError)
			}
			return
		}
		// Part of the file is already sent; cutting the connection makes the download fail instead of
		// leaving a file that looks complete.
		slog.Error("Export of records failed", "user", a.User.ID, "records", res.Records, "error", err)
		panic(http.ErrAbortHandler)
	}
}

// headerWriter sets the headers of a download at its first byte, so that an error before it can still
// be answered with a status.
type headerWriter struct {
	w       *countingWriter
	start   func()
	started bool
}

func (h *headerWriter) Write(p []byte) (int, error) {
	if !h.started {
		h.started = true
		h.start()
	}
	return h.w.Write(p)
}

type countingWriter struct {
	w http.ResponseWriter
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}
