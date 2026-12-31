package mcpserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/behringer24/atrium-tablinum/internal/audit"
	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/collections"
	"github.com/behringer24/atrium-tablinum/internal/docs"
	"github.com/behringer24/atrium-tablinum/internal/export"
	"github.com/behringer24/atrium-tablinum/internal/spaces"
)

// exportLinkTTL is how long a download link works. The link is a credential: whoever has it
// can download once, so it is short-lived.
const exportLinkTTL = 10 * time.Minute

// maxParallelExports bounds the exports that run at the same time, so that a few large ones
// cannot starve the server.
const maxParallelExports = 2

// exportAll in a link means: every team space the user administers at the time of the download.
const exportAll = "*"

var errBadLink = errors.New("link is not valid or expired")

// exportLink is an open download link (table export_links). Only the hash of its token is stored, so a copy of the
// database holds no link that works.
type exportLink struct {
	user  uuid.UUID
	scope string              // a space id, exportAll, or records of a collection (collectionScope)
	spec  *collections.Export // which records, for a link of export_objects
}

func exportTokenHash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// issueExportLink stores a link and returns its token.
func (s *Server) issueExportLink(ctx context.Context, l exportLink) (token string, expires time.Time, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", expires, err
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	var spec []byte
	if l.spec != nil {
		if spec, err = json.Marshal(l.spec); err != nil {
			return "", expires, err
		}
	}
	err = s.Pool.QueryRow(ctx, `INSERT INTO export_links (token_hash, user_id, scope, spec, expires_at)
VALUES ($1, $2, $3, $4, now() + make_interval(secs => $5)) RETURNING expires_at`,
		exportTokenHash(token), l.user, l.scope, spec, exportLinkTTL.Seconds()).Scan(&expires)
	return token, expires, err
}

// exportLinkOf returns the link of a token without using it up.
func (s *Server) exportLinkOf(ctx context.Context, token string) (exportLink, error) {
	var l exportLink
	var spec []byte
	err := s.Pool.QueryRow(ctx, `SELECT user_id, scope, spec FROM export_links WHERE token_hash = $1 AND expires_at > now()`,
		exportTokenHash(token)).Scan(&l.user, &l.scope, &spec)
	if errors.Is(err, pgx.ErrNoRows) {
		return l, errBadLink
	}
	if err == nil && spec != nil {
		l.spec = &collections.Export{}
		err = json.Unmarshal(spec, l.spec)
	}
	return l, err
}

// useExportLink uses a link up; it returns errBadLink if somebody else was faster or it has expired.
func (s *Server) useExportLink(ctx context.Context, token string) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM export_links WHERE token_hash = $1 AND expires_at > now()`, exportTokenHash(token))
	if err == nil && tag.RowsAffected() == 0 {
		return errBadLink
	}
	return err
}

// PurgeExportLinks deletes the links that have expired (periodic task).
func PurgeExportLinks(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, `DELETE FROM export_links WHERE expires_at <= now()`)
	return err
}

// refuseLink answers a link that cannot be used; a fault of the database is not the link's.
func refuseLink(w http.ResponseWriter, err error) {
	if err != nil && !errors.Is(err, errBadLink) {
		slog.Error("Export link could not be read", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	http.Error(w, "this link is not valid or has expired", http.StatusNotFound)
}

// ---- tool ------------------------------------------------------------------------------

type exportIn struct {
	Space string `json:"space,omitempty" jsonschema:"Space to export (slug or name, or 'my personal space'); empty = all team spaces the user administers"`
}

type exportOut struct {
	URL              string   `json:"url"`
	ExpiresInMinutes int      `json:"expires_in_minutes"`
	Spaces           []string `json:"spaces"`
}

// exportSpacesFor resolves what a user may export: the spaces named by ref among those they
// administer, or, without ref, all team spaces they administer. A personal space is exported
// only when named, and only by its owner (nobody else holds a role in it).
func (s *Server) exportSpacesFor(ctx context.Context, a docs.Actor, ref string) ([]spaces.Space, error) {
	admin, err := s.spacesAtLeast(ctx, a, authz.Admin)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(ref) != "" {
		sp, cands := matchSpace(admin, ref)
		switch {
		case sp != nil:
			return []spaces.Space{*sp}, nil
		case len(cands) > 1:
			return nil, userErr(fmt.Sprintf("The space %q is ambiguous: %s.", ref, spaceNames(cands)))
		}
		return nil, userErr("There is no space of that name that you administer. You can export spaces you are admin of, and your own personal space.")
	}
	var team []spaces.Space
	for _, sp := range admin {
		if sp.Type == "team" {
			team = append(team, sp)
		}
	}
	if len(team) == 0 {
		return nil, userErr("You administer no team space. To export your own notes, name your personal space.")
	}
	return team, nil
}

func (s *Server) exportKnowledge(ctx context.Context, c *call, in exportIn) (exportOut, error) {
	list, err := s.exportSpacesFor(ctx, c.Actor, in.Space)
	if err != nil {
		return exportOut{}, err
	}
	scope := exportAll
	if strings.TrimSpace(in.Space) != "" {
		scope = list[0].ID.String()
	}
	token, _, err := s.issueExportLink(ctx, exportLink{user: c.Actor.User.ID, scope: scope})
	if err != nil {
		return exportOut{}, err
	}
	out := exportOut{URL: strings.TrimRight(s.set.BaseURL, "/") + "/export/" + token, ExpiresInMinutes: int(exportLinkTTL / time.Minute)}
	for _, sp := range list {
		out.Spaces = append(out.Spaces, spaceDisplayName(sp))
	}
	return out, nil
}

// ---- download --------------------------------------------------------------------------

// ExportHandler serves GET /export/{token}, the links of export_knowledge and of export_objects
// (export_collections.go). The link replaces the bearer token, because
// the person who downloads uses a browser, not an assistant. Everything is checked again at the
// download: the account must be active and the user must still administer the space.
func (s *Server) ExportHandler() http.Handler {
	return http.HandlerFunc(s.serveExport)
}

func (s *Server) serveExport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	ctx := r.Context()
	now := time.Now()
	token := r.PathValue("token")
	link, err := s.exportLinkOf(ctx, token)
	if err != nil {
		refuseLink(w, err)
		return
	}
	u, err := s.Users.Get(ctx, link.user)
	if err != nil || !u.Active {
		http.Error(w, "this link is not valid or has expired", http.StatusNotFound)
		return
	}
	if !s.reads.allow(u.ID) {
		http.Error(w, "too many requests in a short time, please try again in a minute", http.StatusTooManyRequests)
		return
	}
	roles, err := s.Checker.EffectiveRoles(ctx, u)
	if err != nil {
		slog.Error("Roles could not be determined", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	a := docs.Actor{User: u, Roles: roles, Client: "export"}
	if strings.HasPrefix(link.scope, collectionScope) {
		s.serveCollectionExport(w, r, token, link, a, now)
		return
	}
	list, err := s.exportSpacesForScope(ctx, a, link.scope)
	if err != nil || len(list) == 0 {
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
	if err := s.useExportLink(ctx, token); err != nil {
		refuseLink(w, err)
		return
	}
	name := "atrium-export-" + now.UTC().Format("2006-01-02") + ".zip"
	if link.scope != exportAll && len(list) == 1 {
		name = "atrium-" + list[0].Slug + "-" + now.UTC().Format("2006-01-02") + ".zip"
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	res, err := export.Write(ctx, w, s.Docs, s.Collections, s.Relations, a, list, now)
	if err != nil {
		// Part of the archive is already sent; cutting the connection leaves a ZIP that does
		// not open instead of one that looks complete.
		slog.Error("Export failed", "user", u.ID, "error", err)
		panic(http.ErrAbortHandler)
	}
	uid := u.ID
	for _, sc := range res.Spaces {
		sid := sc.Space.ID
		details := map[string]any{"entries": sc.Entries, "via": "link"}
		if sc.Collections > 0 {
			details["collections"], details["records"] = sc.Collections, sc.Records
		}
		if sc.Relations > 0 {
			details["relations"] = sc.Relations
		}
		if err := audit.Insert(ctx, s.Pool, audit.Event{UserID: &uid, Client: "export", Action: "knowledge_export", SpaceID: &sid,
			Personal: sc.Space.Type == "personal", Details: details}); err != nil {
			slog.Error("Audit entry for an export failed", "error", err)
		}
	}
}

// exportSpacesForScope resolves the scope of a link at download time.
func (s *Server) exportSpacesForScope(ctx context.Context, a docs.Actor, scope string) ([]spaces.Space, error) {
	if scope == exportAll {
		list, err := s.spacesAtLeast(ctx, a, authz.Admin)
		if err != nil {
			return nil, err
		}
		var team []spaces.Space
		for _, sp := range list {
			if sp.Type == "team" {
				team = append(team, sp)
			}
		}
		return team, nil
	}
	id, err := uuid.Parse(scope)
	if err != nil || !a.Roles.Can(id, authz.Admin) {
		return nil, docs.ErrNotFound
	}
	sp, err := s.Spaces.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return []spaces.Space{sp}, nil
}
