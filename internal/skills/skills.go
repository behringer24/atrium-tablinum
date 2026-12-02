// Package skills is the skill registry: versioned packages of text files (an Agent Skills
// style SKILL.md plus references) that an organisation offers to the assistants of its
// users. It is deliberately separate from the knowledge entries in package docs. A
// knowledge entry is untrusted data an assistant must never obey; a skill is an instruction
// the assistant follows when the user asks for it. Mixing the two would either weaken the
// protection against prompt injection or break skills, so they have their own tables, their
// own tools and their own review.
//
// Atrium stores, reviews, versions and serves skills. It never executes anything, and what a
// skill asks for (allowed-tools) is only a request: the client decides what it permits.
package skills

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"gopkg.in/yaml.v3"

	"github.com/behringer24/atrium-tablinum/internal/audit"
	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/docs"
	"github.com/behringer24/atrium-tablinum/internal/guard"
	"github.com/behringer24/atrium-tablinum/internal/ingest"
	"github.com/behringer24/atrium-tablinum/internal/notify"
	"github.com/behringer24/atrium-tablinum/internal/quota"
	"github.com/behringer24/atrium-tablinum/internal/share"
	"github.com/behringer24/atrium-tablinum/internal/spaces"
)

var (
	ErrNotFound  = errors.New("not found")
	ErrForbidden = errors.New("you do not have permission for this in this space")
	ErrInvalid   = errors.New("invalid skill")
	// ErrState is returned when a version is not in the state the action needs.
	ErrState = errors.New("the skill version is not in the right state for this")
	// ErrOwnVersion is returned when an author tries to approve their own version.
	ErrOwnVersion = errors.New("the author of a skill version cannot approve it, another curator has to do that")
	// ErrTampered is returned when the stored files no longer match the digest of the version.
	ErrTampered = errors.New("the stored files do not match the digest of this version")
	// ErrArchived is returned when a change needs an active skill but the skill is archived.
	ErrArchived = errors.New("the skill is archived: restore it first (unarchive_skill)")
	// ErrQuota is returned when a save would exceed a storage limit (see Options).
	ErrQuota = errors.New("skill quota exceeded")
	// ErrNameTaken is returned when a name is held by a skill the caller cannot see (an
	// unreleased draft of somebody else, or an archived skill): it says nothing about which.
	ErrNameTaken = errors.New("that name is not available in this space, please choose another")
	// ErrChanged is returned when a draft is not the one the reviewer read.
	ErrChanged = errors.New("the draft changed since you read it: read it again (get_skill) and review that version")
)

// Statuses of a version.
const (
	StatusDraft     = "draft"
	StatusApproved  = "approved"
	StatusRejected  = "rejected"
	StatusPublished = "published"
	StatusBlocked   = "blocked"
)

// EntryPoint is the file every skill must contain.
const EntryPoint = "SKILL.md"

// Limits of a package. They keep a skill small enough to be read by a model in one go.
const (
	MaxFiles        = 40
	MaxFileBytes    = 64 * 1024
	MaxPackageBytes = 256 * 1024
	maxPathBytes    = 200
	maxNameLen      = 64
	maxDescription  = 1024
	maxNote         = 2000
)

// allowedExt lists the file types a package may contain. Scripts and binaries are not
// among them: this version of the registry only distributes text.
var allowedExt = map[string]bool{".md": true, ".txt": true, ".json": true, ".yaml": true, ".yml": true, ".csv": true}

var nameRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Options configures the store.
type Options struct {
	// AllowSelfApproval lets the author of a version also approve it. Off by default: it is
	// meant for small installations that have only one curator.
	AllowSelfApproval bool
	// Quota resolves the storage limits of a space (skills, skill bytes, versions per skill);
	// nil = no limits.
	Quota *quota.Store
	// Share configures sending a skill to another user's personal space (see package share).
	Share share.Options
	// Notify records events for notifications (see package notify); nil = none.
	Notify notify.Emitter
}

type Store struct {
	pool *pgxpool.Pool
	sp   *spaces.Store
	opt  Options
}

func New(pool *pgxpool.Pool, sp *spaces.Store, opt Options) *Store {
	return &Store{pool: pool, sp: sp, opt: opt}
}

// File is one file of a package as submitted.
type File struct {
	Path    string
	Content string
}

// Resource describes a stored file.
type Resource struct {
	Path   string
	Size   int
	SHA256 string
}

// Version is one release candidate of a skill.
type Version struct {
	SkillID        uuid.UUID
	VersionID      uuid.UUID
	SpaceID        uuid.UUID
	Name           string
	Version        int
	Status         string
	Description    string
	RequestedTools string
	RiskClass      string
	Digest         string
	CreatedBy      *uuid.UUID
	// Author is the e-mail address of CreatedBy, empty if the account is gone.
	Author      string
	CreatedAt   time.Time
	ReviewNote  string
	BlockReason string
	// Archived is a property of the whole skill, repeated on each of its versions.
	Archived bool
	// Tags belong to the skill and are repeated on each of its versions.
	Tags      []string
	Resources []Resource
}

// ---- validation ---------------------------------------------------------------------

type frontmatter struct {
	Name         string `yaml:"name"`
	Description  string `yaml:"description"`
	AllowedTools any    `yaml:"allowed-tools"`
}

// frontmatterBlock returns the YAML between the two --- lines at the top of a SKILL.md.
func frontmatterBlock(text string) (string, error) {
	text = strings.TrimPrefix(text, "\ufeff")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return "", invalid("SKILL.md must start with a front matter block (--- name and description ---)")
	}
	// The block ends at the first line that is exactly "---", as common clients read it. A line
	// like "----" or "--- x" inside the block is no end here and must not be one anywhere else,
	// or Atrium and a client would show different names and descriptions for the same file.
	rest := text[4:]
	offset := 0
	for _, line := range strings.SplitAfter(rest, "\n") {
		if strings.TrimSuffix(line, "\n") == "---" {
			return strings.TrimSuffix(rest[:offset], "\n"), nil
		}
		offset += len(line)
	}
	return "", invalid("the front matter of SKILL.md is not closed with a line that is exactly ---")
}

// Frontmatter returns the front matter of a SKILL.md with every field the author wrote, as
// the MCP skills extension lists it. Keys that are not strings cannot be rendered as JSON
// and make the file invalid.
func Frontmatter(text string) (map[string]any, error) {
	block, err := frontmatterBlock(text)
	if err != nil {
		return nil, err
	}
	var fm map[string]any
	if err := yaml.Unmarshal([]byte(block), &fm); err != nil {
		return nil, invalid("the front matter of SKILL.md is not valid YAML")
	}
	if fm == nil {
		fm = map[string]any{}
	}
	return fm, nil
}

// parseSkillMD reads the front matter of a SKILL.md and returns name, description and the
// requested tools as one space separated string.
func parseSkillMD(text string) (name, description, tools string, err error) {
	block, err := frontmatterBlock(text)
	if err != nil {
		return "", "", "", err
	}
	var fm frontmatter
	if err := yaml.Unmarshal([]byte(block), &fm); err != nil {
		return "", "", "", invalid("the front matter of SKILL.md is not valid YAML")
	}
	switch v := fm.AllowedTools.(type) {
	case nil:
	case string:
		tools = strings.Join(strings.Fields(v), " ")
	case []any:
		var parts []string
		for _, x := range v {
			if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
				parts = append(parts, strings.TrimSpace(s))
			}
		}
		tools = strings.Join(parts, " ")
	default:
		return "", "", "", invalid("allowed-tools must be a string or a list of strings")
	}
	return strings.TrimSpace(fm.Name), strings.TrimSpace(fm.Description), tools, nil
}

func invalid(msg string) error { return fmt.Errorf("%w: %s", ErrInvalid, msg) }

// ValidName reports whether s is a legal skill name (lower case letters, digits, hyphens).
func ValidName(s string) bool { return len(s) <= maxNameLen && nameRe.MatchString(s) }

// validatePath rejects everything that is not a plain relative path of a text file.
func validatePath(p string) error {
	switch {
	case p == "" || len(p) > maxPathBytes:
		return invalid("a file path is empty or too long")
	case strings.ContainsAny(p, "\\\x00") || strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/"):
		return invalid(fmt.Sprintf("the path %q must be relative and use forward slashes", p))
	}
	for _, r := range p {
		if unicode.IsControl(r) {
			return invalid(fmt.Sprintf("the path %q contains control characters", p))
		}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return invalid(fmt.Sprintf("the path %q must not contain empty, hidden or relative segments", p))
		}
	}
	if strings.EqualFold(strings.SplitN(p, "/", 2)[0], "scripts") {
		return invalid("scripts are not supported: this registry only distributes text files")
	}
	if !allowedExt[strings.ToLower(path.Ext(p))] {
		return invalid(fmt.Sprintf("the file %q is not a text file of an allowed type (.md, .txt, .json, .yaml, .yml, .csv)", p))
	}
	return nil
}

type prepared struct {
	description string
	tools       string
	digest      string
	files       []File
	resources   []Resource
}

// prepare validates a submitted package and computes its digest.
func prepare(name string, files []File) (prepared, error) {
	var p prepared
	if !ValidName(name) {
		return p, invalid("the name must consist of lower case letters, digits and single hyphens (at most 64 characters)")
	}
	if len(files) == 0 || len(files) > MaxFiles {
		return p, invalid(fmt.Sprintf("a skill needs between 1 and %d files", MaxFiles))
	}
	seen := map[string]bool{}
	total := 0
	var entry string
	var hasEntry bool
	for _, f := range files {
		if err := validatePath(f.Path); err != nil {
			return p, err
		}
		key := strings.ToLower(f.Path)
		if seen[key] {
			return p, invalid(fmt.Sprintf("the path %q appears twice", f.Path))
		}
		seen[key] = true
		if !utf8.ValidString(f.Content) || strings.ContainsRune(f.Content, 0) {
			return p, invalid(fmt.Sprintf("%s is not valid UTF-8 text", f.Path))
		}
		if len(f.Content) > MaxFileBytes {
			return p, invalid(fmt.Sprintf("%s is larger than %d bytes", f.Path, MaxFileBytes))
		}
		total += len(f.Content)
		if f.Path == EntryPoint {
			entry, hasEntry = f.Content, true
		}
		if err := guard.Check(f.Content); err != nil {
			return p, fmt.Errorf("%s: %w", f.Path, err)
		}
	}
	if total > MaxPackageBytes {
		return p, invalid(fmt.Sprintf("the package is larger than %d bytes", MaxPackageBytes))
	}
	if !hasEntry {
		return p, invalid("the package needs a file named SKILL.md (exact spelling)")
	}
	fmName, desc, tools, err := parseSkillMD(entry)
	if err != nil {
		return p, err
	}
	if fmName != name {
		return p, invalid(fmt.Sprintf("the name in the front matter (%q) must equal the skill name (%q)", fmName, name))
	}
	if desc == "" || utf8.RuneCountInString(desc) > maxDescription {
		return p, invalid(fmt.Sprintf("the description is required and may have at most %d characters", maxDescription))
	}
	p.description, p.tools = desc, tools
	p.files = append([]File(nil), files...)
	sort.Slice(p.files, func(i, j int) bool { return p.files[i].Path < p.files[j].Path })
	for _, f := range p.files {
		p.resources = append(p.resources, Resource{Path: f.Path, Size: len(f.Content), SHA256: sum(f.Content)})
	}
	p.digest = digest(p.resources)
	return p, nil
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// digest identifies the content of a package: the hash over all paths and file hashes in
// path order. It does not say the package is harmless, only that it is the one reviewed.
func digest(res []Resource) string {
	rs := append([]Resource(nil), res...)
	sort.Slice(rs, func(i, j int) bool { return rs[i].Path < rs[j].Path })
	h := sha256.New()
	for _, r := range rs {
		fmt.Fprintf(h, "%s\x00%s\n", r.Path, r.SHA256)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ---- writing ------------------------------------------------------------------------

func record(ctx context.Context, tx pgx.Tx, a docs.Actor, action string, sp spaces.Space, details map[string]any) error {
	uid, sid := a.User.ID, sp.ID
	return audit.Insert(ctx, tx, audit.Event{
		UserID: &uid, Client: a.Client, Action: action, SpaceID: &sid,
		Personal: sp.Type == "personal", Details: details,
	})
}

func (s *Store) space(ctx context.Context, a docs.Actor, id uuid.UUID, min authz.Role) (spaces.Space, authz.Role, error) {
	role := a.Roles.Role(id)
	if role == authz.None {
		return spaces.Space{}, role, ErrNotFound
	}
	sp, err := s.sp.GetByID(ctx, id)
	if err != nil || sp.Archived || sp.IsCollection() { // a collection holds records, never skills
		return spaces.Space{}, role, ErrNotFound
	}
	if role < min {
		return spaces.Space{}, role, ErrForbidden
	}
	return sp, role, nil
}

// Save stores a package as a new version of the skill, or replaces the draft of the same
// author. In a team space the result is a draft that a curator has to review. In a personal
// space only the owner can ever see it, so it is published at once. tags are set when the
// skill is created and ignored for an existing one (SetTags changes them).
func (s *Store) Save(ctx context.Context, a docs.Actor, spaceID uuid.UUID, name string, files []File, tags []string) (Version, error) {
	p, err := prepare(name, files)
	if err != nil {
		return Version{}, err
	}
	norm, err := normalizeTags(tags)
	if err != nil {
		return Version{}, err
	}
	sp, _, err := s.space(ctx, a, spaceID, authz.Author)
	if err != nil {
		return Version{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Version{}, err
	}
	defer tx.Rollback(ctx)

	var skillID uuid.UUID
	var created bool
	err = tx.QueryRow(ctx, `INSERT INTO skills (space_id, name, created_by, tags) VALUES ($1, $2, $3, $4)
		ON CONFLICT (space_id, name) DO UPDATE SET name = EXCLUDED.name RETURNING id, (xmax = 0)`,
		sp.ID, name, a.User.ID, norm).Scan(&skillID, &created)
	if err != nil {
		return Version{}, err
	}
	// Serialise concurrent saves of the same skill.
	var archived bool
	if err := tx.QueryRow(ctx, `SELECT archived_at IS NOT NULL FROM skills WHERE id = $1 FOR UPDATE`, skillID).Scan(&archived); err != nil {
		return Version{}, err
	}
	if !created {
		// A new version may only be added to a skill the caller can see: a released one, one with a
		// version of their own, or any skill of a space they curate. Whatever else holds the name
		// (somebody's unreleased draft, an archived skill) is reported as a taken name, and
		// nothing is attached to it.
		visible, err := s.nameVisible(ctx, tx, a, sp.ID, skillID, archived)
		if err != nil {
			return Version{}, err
		}
		if !visible {
			return Version{}, ErrNameTaken
		}
	}
	if archived {
		return Version{}, ErrArchived
	}

	if err := s.checkQuota(ctx, tx, sp, skillID, a.User.ID, created, p); err != nil {
		return Version{}, err
	}
	var latestID uuid.UUID
	var latest int
	var latestStatus string
	var latestBy *uuid.UUID
	err = tx.QueryRow(ctx, `SELECT id, version, status, created_by FROM skill_versions
		WHERE skill_id = $1 ORDER BY version DESC LIMIT 1`, skillID).Scan(&latestID, &latest, &latestStatus, &latestBy)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Version{}, err
	}

	var versionID uuid.UUID
	version := latest + 1
	revised := err == nil && latestStatus == StatusDraft && latestBy != nil && *latestBy == a.User.ID
	if revised {
		// The author revises their own draft: same version, new content.
		versionID, version = latestID, latest
		if _, err := tx.Exec(ctx, `DELETE FROM skill_resources WHERE version_id = $1`, versionID); err != nil {
			return Version{}, err
		}
		if _, err := tx.Exec(ctx, `UPDATE skill_versions SET description = $2, requested_tools = $3, digest = $4, created_at = now()
			WHERE id = $1`, versionID, p.description, p.tools, p.digest); err != nil {
			return Version{}, err
		}
	} else if err := tx.QueryRow(ctx, `INSERT INTO skill_versions (skill_id, version, description, requested_tools, digest, created_by)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		skillID, version, p.description, p.tools, p.digest, a.User.ID).Scan(&versionID); err != nil {
		return Version{}, err
	}
	for i, f := range p.files {
		if _, err := tx.Exec(ctx, `INSERT INTO skill_resources (version_id, path, content, size, sha256) VALUES ($1, $2, $3, $4, $5)`,
			versionID, f.Path, f.Content, p.resources[i].Size, p.resources[i].SHA256); err != nil {
			return Version{}, err
		}
	}
	action := "skill_save"
	if sp.Type == "personal" {
		if _, err := tx.Exec(ctx, `UPDATE skill_versions SET status = 'published', risk_class = 'A', published_by = $2, published_at = now()
			WHERE id = $1`, versionID, a.User.ID); err != nil {
			return Version{}, err
		}
		action = "skill_publish"
	}
	if err := record(ctx, tx, a, action, sp, map[string]any{"skill": name, "version": version, "digest": p.digest}); err != nil {
		return Version{}, err
	}
	if sp.Type == "team" && !revised { // a new draft waits for a curator
		if err := notify.Emit(ctx, s.opt.Notify, tx, notify.Event{Kind: notify.DraftWaiting, SpaceID: &sp.ID, SubjectID: &skillID,
			SubjectKind: "skill", ActorID: &a.User.ID}); err != nil {
			return Version{}, err
		}
	}
	v, err := loadVersion(ctx, tx, versionID)
	if err != nil {
		return Version{}, err
	}
	return v, tx.Commit(ctx)
}

// Ref names one version: the skill by id and the version number.
type Ref struct {
	SkillID uuid.UUID
	Version int
}

// ReviewParams is the decision of a curator on a draft.
type ReviewParams struct {
	Ref       Ref
	Approve   bool
	Note      string
	RiskClass string // required to approve: A, B or C
	// Digest is the digest of the version the reviewer read (from get_skill). Approving needs it,
	// so that a draft its author rewrote in the meantime cannot be approved unseen.
	Digest string
}

// Review approves or rejects a draft. Only curators of the space may, and not for their own
// version unless the instance allows self-approval. Instance admins always may.
func (s *Store) Review(ctx context.Context, a docs.Actor, p ReviewParams) (Version, error) {
	note := strings.TrimSpace(p.Note)
	if utf8.RuneCountInString(note) > maxNote {
		return Version{}, invalid("the note is too long")
	}
	if !p.Approve && note == "" {
		return Version{}, invalid("a note for the author is required when rejecting")
	}
	risk := strings.ToUpper(strings.TrimSpace(p.RiskClass))
	if p.Approve && strings.TrimSpace(p.Digest) == "" {
		return Version{}, invalid("approving needs the digest of the version you read: pass the digest that get_skill returned")
	}
	if p.Approve && risk != "A" && risk != "B" && risk != "C" {
		return Version{}, invalid("approving needs a risk class: A (instructions only), B (uses tools), C (critical actions)")
	}
	var team bool
	return s.transition(ctx, a, p.Ref, authz.Curator, func(v Version, sp spaces.Space) (string, map[string]any, error) {
		team = sp.Type == "team"
		if v.Archived {
			return "", nil, ErrArchived
		}
		if v.Status != StatusDraft {
			return "", nil, ErrState
		}
		own := v.CreatedBy != nil && *v.CreatedBy == a.User.ID
		// An instance admin carries the responsibility for the whole instance and may release
		// their own skills; the audit log marks it.
		selfApproved := own && p.Approve && a.User.InstanceAdmin
		if own && !s.opt.AllowSelfApproval && !a.User.InstanceAdmin {
			return "", nil, ErrOwnVersion
		}
		if !p.Approve {
			return "skill_reject", map[string]any{"skill": v.Name, "version": v.Version}, nil
		}
		if v.RequestedTools != "" && risk == "A" {
			return "", nil, invalid("the skill asks for tools (" + v.RequestedTools + "), so its risk class cannot be A")
		}
		if d := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(p.Digest)), "sha256:"); d != v.Digest {
			return "", nil, ErrChanged
		}
		details := map[string]any{"skill": v.Name, "version": v.Version, "risk_class": risk, "digest": v.Digest}
		if selfApproved {
			details["self_approved"] = true
		}
		return "skill_approve", details, nil
	}, func(ctx context.Context, tx pgx.Tx, v Version, action string) error {
		kind := notify.DraftApproved
		if action == "skill_reject" {
			kind = notify.DraftReturned
			if _, err := tx.Exec(ctx, `UPDATE skill_versions SET status = 'rejected', reviewed_by = $2, reviewed_at = now(), review_note = $3 WHERE id = $1`,
				v.VersionID, a.User.ID, note); err != nil {
				return err
			}
		} else if _, err := tx.Exec(ctx, `UPDATE skill_versions SET status = 'approved', risk_class = $4, reviewed_by = $2, reviewed_at = now(), review_note = NULLIF($3, '') WHERE id = $1`,
			v.VersionID, a.User.ID, note, risk); err != nil {
			return err
		}
		// The author hears of the decision, except for a draft in a personal space (sent by somebody who has no access to it) or their own.
		if team && v.CreatedBy != nil && *v.CreatedBy != a.User.ID {
			return notify.Emit(ctx, s.opt.Notify, tx, notify.Event{Kind: kind, SpaceID: &v.SpaceID, SubjectID: &v.SkillID,
				SubjectKind: "skill", ActorID: &a.User.ID, RecipientID: v.CreatedBy})
		}
		return nil
	})
}

// Publish makes an approved version available to the readers of the space. The stored
// files are checked against the digest once more. Class C skills need an instance admin.
func (s *Store) Publish(ctx context.Context, a docs.Actor, ref Ref) (Version, error) {
	return s.transition(ctx, a, ref, authz.Curator, func(v Version, sp spaces.Space) (string, map[string]any, error) {
		if v.Archived {
			return "", nil, ErrArchived
		}
		if v.Status != StatusApproved {
			return "", nil, ErrState
		}
		if v.RiskClass == "C" && !a.User.InstanceAdmin {
			return "", nil, fmt.Errorf("%w: a skill of risk class C can only be published by an instance admin", ErrForbidden)
		}
		return "skill_publish", map[string]any{"skill": v.Name, "version": v.Version, "digest": v.Digest}, nil
	}, func(ctx context.Context, tx pgx.Tx, v Version, _ string) error {
		if err := verifyStored(ctx, tx, v); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE skill_versions SET status = 'published', published_by = $2, published_at = now() WHERE id = $1`, v.VersionID, a.User.ID)
		return err
	})
}

// verifyStored recomputes the hashes from the stored text and compares the digest with the
// one recorded when the version was saved.
func verifyStored(ctx context.Context, q querier, v Version) error {
	rows, err := q.Query(ctx, `SELECT path, content FROM skill_resources WHERE version_id = $1`, v.VersionID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var res []Resource
	for rows.Next() {
		var p, c string
		if err := rows.Scan(&p, &c); err != nil {
			return err
		}
		res = append(res, Resource{Path: p, SHA256: sum(c)})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if digest(res) != v.Digest {
		return ErrTampered
	}
	return nil
}

// Block withdraws an approved or published version: new reads are refused. Copies a client
// already fetched are not recalled; that needs the cooperation of the client.
func (s *Store) Block(ctx context.Context, a docs.Actor, ref Ref, reason string) (Version, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" || utf8.RuneCountInString(reason) > maxNote {
		return Version{}, invalid("a reason is required (at most 2000 characters)")
	}
	// Blocking stays possible on an archived skill: withdrawing is always the safe direction.
	return s.transition(ctx, a, ref, authz.Curator, func(v Version, sp spaces.Space) (string, map[string]any, error) {
		if v.Status != StatusApproved && v.Status != StatusPublished {
			return "", nil, ErrState
		}
		return "skill_block", map[string]any{"skill": v.Name, "version": v.Version, "reason": reason}, nil
	}, func(ctx context.Context, tx pgx.Tx, v Version, _ string) error {
		_, err := tx.Exec(ctx, `UPDATE skill_versions SET status = 'blocked', blocked_by = $2, blocked_at = now(), block_reason = $3 WHERE id = $1`,
			v.VersionID, a.User.ID, reason)
		return err
	})
}

// Unblock lifts a block. Only admins of the space (instance admins in every team space) may,
// with a reason for the audit log. The version does not become published again but
// approved: a curator has to release it explicitly, and publishing checks the stored files
// against the digest once more. The block itself stays in the audit log.
func (s *Store) Unblock(ctx context.Context, a docs.Actor, ref Ref, reason string) (Version, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" || utf8.RuneCountInString(reason) > maxNote {
		return Version{}, invalid("a reason is required (at most 2000 characters)")
	}
	return s.transition(ctx, a, ref, authz.Admin, func(v Version, sp spaces.Space) (string, map[string]any, error) {
		if v.Status != StatusBlocked {
			return "", nil, ErrState
		}
		return "skill_unblock", map[string]any{"skill": v.Name, "version": v.Version, "reason": reason, "block_reason": v.BlockReason}, nil
	}, func(ctx context.Context, tx pgx.Tx, v Version, _ string) error {
		_, err := tx.Exec(ctx, `UPDATE skill_versions SET status = 'approved', blocked_by = NULL, blocked_at = NULL, block_reason = NULL
			WHERE id = $1`, v.VersionID)
		return err
	})
}

// Archive hides a whole skill, all its versions, from everyone who cannot restore it. Nothing
// is deleted, and a skill in use stops being offered at once.
func (s *Store) Archive(ctx context.Context, a docs.Actor, skillID uuid.UUID) error {
	return s.skillAction(ctx, a, skillID, "skill_archive", func(archived bool, sp spaces.Space) error {
		if archived {
			return ErrState
		}
		if a.Roles.Role(sp.ID) < authz.Curator {
			return ErrForbidden
		}
		return nil
	}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE skills SET archived_at = now(), archived_by = $2 WHERE id = $1`, skillID, a.User.ID)
		return err
	})
}

// Unarchive brings an archived skill back with its versions in the state they had.
func (s *Store) Unarchive(ctx context.Context, a docs.Actor, skillID uuid.UUID) error {
	return s.skillAction(ctx, a, skillID, "skill_unarchive", func(archived bool, sp spaces.Space) error {
		if !archived {
			return ErrState
		}
		if a.Roles.Role(sp.ID) < authz.Curator {
			return ErrForbidden
		}
		return nil
	}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE skills SET archived_at = NULL, archived_by = NULL WHERE id = $1`, skillID)
		return err
	})
}

// Delete removes a skill with all its versions and files for good. In a team space only an
// instance admin may: skills are instructions that assistants followed, so removing the
// evidence is not a space matter. In a personal space the owner may. Everyone else archives
// or blocks. The audit log keeps name, versions and digests of what was deleted.
func (s *Store) Delete(ctx context.Context, a docs.Actor, skillID uuid.UUID) error {
	return s.skillAction(ctx, a, skillID, "skill_delete", func(_ bool, sp spaces.Space) error {
		if sp.Type == "personal" {
			if a.Roles.Role(sp.ID) < authz.Admin {
				return ErrForbidden
			}
			return nil
		}
		if !a.User.InstanceAdmin {
			return fmt.Errorf("%w: only an instance admin can delete a skill of a team space; archive or block it instead", ErrForbidden)
		}
		return nil
	}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM skills WHERE id = $1`, skillID)
		return err
	})
}

// skillAction applies a change to a whole skill under lock. check decides whether the actor
// may, from the archive state and the space. The audit event carries the name and the
// versions of the skill; for a delete that is all that is left afterwards.
func (s *Store) skillAction(ctx context.Context, a docs.Actor, skillID uuid.UUID, action string,
	check func(archived bool, sp spaces.Space) error, apply func(context.Context, pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var name string
	var spaceID uuid.UUID
	var archived bool
	err = tx.QueryRow(ctx, `SELECT name, space_id, archived_at IS NOT NULL FROM skills WHERE id = $1 FOR UPDATE`, skillID).Scan(&name, &spaceID, &archived)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	// Whoever cannot even see the skill (it is archived and they cannot restore it, or the space
	// is not theirs) gets "not found", not "forbidden".
	sp, _, err := s.space(ctx, a, spaceID, authz.Curator)
	if err != nil {
		return err
	}
	if err := check(archived, sp); err != nil {
		return err
	}
	versions, err := listVersions(ctx, tx, skillID)
	if err != nil {
		return err
	}
	if err := apply(ctx, tx); err != nil {
		return err
	}
	if err := record(ctx, tx, a, action, sp, map[string]any{"skill": name, "versions": versions}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// listVersions summarises the versions of a skill for the audit log.
func listVersions(ctx context.Context, q querier, skillID uuid.UUID) ([]map[string]any, error) {
	rows, err := q.Query(ctx, `SELECT version, status, digest FROM skill_versions WHERE skill_id = $1 ORDER BY version`, skillID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var n int
		var st, dg string
		if err := rows.Scan(&n, &st, &dg); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"version": n, "status": st, "digest": dg})
	}
	return out, rows.Err()
}

// transition loads a version under lock, checks that the actor has at least the role min in
// its space, lets check decide the action and its audit details, applies it and records the
// event.
func (s *Store) transition(ctx context.Context, a docs.Actor, ref Ref, min authz.Role,
	check func(Version, spaces.Space) (string, map[string]any, error),
	apply func(context.Context, pgx.Tx, Version, string) error) (Version, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Version{}, err
	}
	defer tx.Rollback(ctx)
	var versionID, spaceID uuid.UUID
	err = tx.QueryRow(ctx, `SELECT v.id, s.space_id FROM skill_versions v JOIN skills s ON s.id = v.skill_id
		WHERE v.skill_id = $1 AND v.version = $2 FOR UPDATE OF v`, ref.SkillID, ref.Version).Scan(&versionID, &spaceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Version{}, ErrNotFound
	} else if err != nil {
		return Version{}, err
	}
	sp, _, err := s.space(ctx, a, spaceID, min)
	if err != nil {
		return Version{}, err
	}
	v, err := loadVersion(ctx, tx, versionID)
	if err != nil {
		return Version{}, err
	}
	action, details, err := check(v, sp)
	if err != nil {
		return Version{}, err
	}
	if err := apply(ctx, tx, v, action); err != nil {
		return Version{}, err
	}
	if err := record(ctx, tx, a, action, sp, details); err != nil {
		return Version{}, err
	}
	out, err := loadVersion(ctx, tx, versionID)
	if err != nil {
		return Version{}, err
	}
	return out, tx.Commit(ctx)
}

// ---- reading ------------------------------------------------------------------------

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

const versionSelect = `SELECT s.id, v.id, s.space_id, s.name, v.version, v.status, v.description, v.requested_tools,
  COALESCE(v.risk_class, ''), v.digest, v.created_by, v.created_at, COALESCE(v.review_note, ''), COALESCE(v.block_reason, ''),
  s.archived_at IS NOT NULL, s.tags, COALESCE(au.email::text, '')
FROM skill_versions v JOIN skills s ON s.id = v.skill_id LEFT JOIN users au ON au.id = v.created_by `

func scanVersion(row pgx.Row) (Version, error) {
	var v Version
	err := row.Scan(&v.SkillID, &v.VersionID, &v.SpaceID, &v.Name, &v.Version, &v.Status, &v.Description, &v.RequestedTools,
		&v.RiskClass, &v.Digest, &v.CreatedBy, &v.CreatedAt, &v.ReviewNote, &v.BlockReason, &v.Archived, &v.Tags, &v.Author)
	return v, err
}

func loadVersion(ctx context.Context, q querier, id uuid.UUID) (Version, error) {
	v, err := scanVersion(q.QueryRow(ctx, versionSelect+`WHERE v.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Version{}, ErrNotFound
	} else if err != nil {
		return Version{}, err
	}
	rows, err := q.Query(ctx, `SELECT path, size, sha256 FROM skill_resources WHERE version_id = $1 ORDER BY path`, id)
	if err != nil {
		return Version{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var r Resource
		if err := rows.Scan(&r.Path, &r.Size, &r.SHA256); err != nil {
			return Version{}, err
		}
		v.Resources = append(v.Resources, r)
	}
	return v, rows.Err()
}

// visibleSQL is the one predicate that decides which versions a caller may see: published
// versions in spaces they can read, and any other state only for the author and the
// curators of the space (archived skills: only those who may restore them).
// $1 readable spaces, $2 the caller, $3 spaces where they curate.
const visibleSQL = `(s.space_id = ANY($1::uuid[])
  AND (v.status = 'published' OR v.created_by = $2::uuid OR s.space_id = ANY($3::uuid[]))
  AND (s.archived_at IS NULL OR s.space_id = ANY($3::uuid[])))`

func scope(a docs.Actor) (visible []uuid.UUID, curator []uuid.UUID) {
	return a.Roles.Spaces(authz.Reader), a.Roles.Spaces(authz.Curator)
}

// ListFilter narrows List. Zero values mean "any".
type ListFilter struct {
	Name          string
	SpaceID       uuid.UUID
	PublishedOnly bool
	// Tag keeps skills with this tag, Status versions in this state, Query skills whose name,
	// description or tags contain the text (case-insensitive).
	Tag    string
	Status string
	Query  string
	// After continues behind the skill a previous page ended with; NewestOnly returns one version
	// per skill, the newest that matches.
	After      *Cursor
	NewestOnly bool
	// Archive selects by archive state: "" only active skills, ArchiveOnly only archived
	// ones, ArchiveAny both. Archived skills are visible to curators of the space only.
	Archive string
	Limit   int
}

// Values of ListFilter.Archive.
const (
	ArchiveOnly = "only"
	ArchiveAny  = "any"
)

// Cursor marks the last skill of a page; the next page continues after it (name, then space).
type Cursor struct {
	Name    string
	SpaceID uuid.UUID
}

// List returns the versions the caller may see, for at most Limit skills (default and maximum 500),
// ordered by skill name and space, the newest version of each skill first. The limit counts skills,
// not versions, so a skill with many versions cannot push others out. With NewestOnly each skill
// appears once, with its newest matching version. After continues behind a Cursor; Next, if not nil,
// is set to the cursor of the last skill returned when more skills match.
func (s *Store) List(ctx context.Context, a docs.Actor, f ListFilter) ([]Version, error) {
	vs, _, err := s.list(ctx, a, f)
	return vs, err
}

// ListPage is List that also reports whether more skills match behind the returned page.
func (s *Store) ListPage(ctx context.Context, a docs.Actor, f ListFilter) ([]Version, *Cursor, error) {
	return s.list(ctx, a, f)
}

func (s *Store) list(ctx context.Context, a docs.Actor, f ListFilter) ([]Version, *Cursor, error) {
	vis, cur := scope(a)
	tag := strings.ToLower(strings.TrimSpace(f.Tag))
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	afterName, afterSpace := "", uuid.Nil
	if f.After != nil {
		afterName, afterSpace = f.After.Name, f.After.SpaceID
	}
	// One more skill than asked for tells whether there is a next page.
	rows, err := s.pool.Query(ctx, `WITH hits AS (
  SELECT s.id AS skill_id, s.name, s.space_id, v.id AS version_id
  FROM skill_versions v JOIN skills s ON s.id = v.skill_id
  WHERE `+visibleSQL+`
    AND ($4 = '' OR s.name = $4) AND ($5::uuid = '00000000-0000-0000-0000-000000000000'::uuid OR s.space_id = $5)
    AND (NOT $6 OR v.status = 'published')
    AND ($8 = 'any' OR ($8 = 'only') = (s.archived_at IS NOT NULL))
    AND ($9 = '' OR $9 = ANY(s.tags)) AND ($10 = '' OR v.status = $10)
    AND ($11 = '' OR strpos(lower(s.name || ' ' || v.description || ' ' || array_to_string(s.tags, ' ')), lower($11)) > 0)
    AND ($12 = '' OR (s.name, s.space_id) > ($12, $13::uuid))
), picked AS (
  SELECT DISTINCT skill_id, name, space_id FROM hits ORDER BY name, space_id LIMIT $7
)
`+versionSelect+`WHERE v.id IN (SELECT version_id FROM hits WHERE skill_id IN (SELECT skill_id FROM picked))
ORDER BY s.name, s.space_id, v.version DESC`,
		vis, a.User.ID, cur, f.Name, f.SpaceID, f.PublishedOnly, limit+1, f.Archive, tag, f.Status, strings.TrimSpace(f.Query), afterName, afterSpace)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var all []Version
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			return nil, nil, err
		}
		all = append(all, v)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	// Group by skill in the order of the query, keep the first `limit` skills.
	var out []Version
	var next *Cursor
	seen := map[uuid.UUID]bool{}
	skillsKept := 0
	for _, v := range all {
		if !seen[v.SkillID] {
			if skillsKept == limit {
				next = &Cursor{Name: out[len(out)-1].Name, SpaceID: out[len(out)-1].SpaceID}
				break
			}
			seen[v.SkillID] = true
			skillsKept++
		} else if f.NewestOnly {
			continue
		}
		out = append(out, v)
	}
	return out, next, nil
}

// Get loads one version with its file list. Version 0 means the newest published version.
// Whatever the caller may not see is reported as not found.
func (s *Store) Get(ctx context.Context, a docs.Actor, skillID uuid.UUID, version int) (Version, error) {
	vis, cur := scope(a)
	q := versionSelect + `WHERE s.id = $4 AND ` + visibleSQL
	args := []any{vis, a.User.ID, cur, skillID}
	if version > 0 {
		q += ` AND v.version = $5`
		args = append(args, version)
	} else {
		q += ` AND v.status = 'published' ORDER BY v.version DESC LIMIT 1`
	}
	v, err := scanVersion(s.pool.QueryRow(ctx, q, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return Version{}, ErrNotFound
	} else if err != nil {
		return Version{}, err
	}
	return loadVersion(ctx, s.pool, v.VersionID)
}

// Resource returns the content of one file of a version the caller may see, after checking
// it against the hash recorded in the manifest.
func (s *Store) Resource(ctx context.Context, a docs.Actor, v Version, path string) (string, Resource, error) {
	// Get has already applied the visibility rule to v; check again through the same
	// predicate so a direct call cannot skip it.
	if _, err := s.Get(ctx, a, v.SkillID, v.Version); err != nil {
		return "", Resource{}, err
	}
	var r Resource
	var content string
	err := s.pool.QueryRow(ctx, `SELECT path, size, sha256, content FROM skill_resources WHERE version_id = $1 AND path = $2`,
		v.VersionID, path).Scan(&r.Path, &r.Size, &r.SHA256, &content)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", Resource{}, ErrNotFound
	} else if err != nil {
		return "", Resource{}, err
	}
	if sum(content) != r.SHA256 {
		return "", Resource{}, ErrTampered
	}
	return content, r, nil
}

// Audit records that a caller read a skill and by which route: "tool" (get_skill,
// get_skill_resource), "resource" (resources/read), "rpc" (skills/get) or "export". Reads of
// a personal space keep no details.
func (s *Store) Audit(ctx context.Context, a docs.Actor, v Version, action, via string) {
	sp, err := s.sp.GetByID(ctx, v.SpaceID)
	if err != nil {
		return
	}
	uid, sid := a.User.ID, sp.ID
	_ = audit.Insert(ctx, s.pool, audit.Event{
		UserID: &uid, Client: a.Client, Action: action, SpaceID: &sid, Personal: sp.Type == "personal",
		Details: map[string]any{"skill": v.Name, "version": v.Version, "via": via},
	})
}

// AuditList records a skills/list call (the skills offered to the caller, not one skill).
func (s *Store) AuditList(ctx context.Context, a docs.Actor, via string, count int) {
	uid := a.User.ID
	_ = audit.Insert(ctx, s.pool, audit.Event{
		UserID: &uid, Client: a.Client, Action: "skill_list",
		Details: map[string]any{"count": count, "via": via},
	})
}

// ---- tags ---------------------------------------------------------------------------

// normalizeTags applies the rules of knowledge entry tags and reports a violation as ErrInvalid.
func normalizeTags(tags []string) ([]string, error) {
	norm, err := ingest.NormalizeTags(tags)
	if err != nil {
		return nil, invalid(strings.TrimPrefix(err.Error(), ingest.ErrInvalid.Error()+": "))
	}
	if err := guard.Check(strings.Join(norm, ", ")); err != nil {
		return nil, err
	}
	return norm, nil
}

// SetTags replaces the tags of a skill without a new version: tags are no instruction and
// no part of the digest. The creator of the skill, the curators and admins of the space (in
// a personal space the owner) may do it. It returns the normalised tags.
func (s *Store) SetTags(ctx context.Context, a docs.Actor, skillID uuid.UUID, tags []string) ([]string, error) {
	norm, err := normalizeTags(tags)
	if err != nil {
		return nil, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var name string
	var spaceID uuid.UUID
	var createdBy *uuid.UUID
	var archived bool
	err = tx.QueryRow(ctx, `SELECT name, space_id, created_by, archived_at IS NOT NULL FROM skills WHERE id = $1 FOR UPDATE`, skillID).
		Scan(&name, &spaceID, &createdBy, &archived)
	// The tags speak for the skill as it is released: the author of the newest released version
	// owns them, as long as nothing is released the creator does.
	if err == nil {
		var releasedBy *uuid.UUID
		if rerr := tx.QueryRow(ctx, `SELECT created_by FROM skill_versions WHERE skill_id = $1 AND status = 'published'
			ORDER BY version DESC LIMIT 1`, skillID).Scan(&releasedBy); rerr == nil {
			createdBy = releasedBy
		} else if !errors.Is(rerr, pgx.ErrNoRows) {
			err = rerr
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	sp, role, err := s.space(ctx, a, spaceID, authz.Author)
	if err != nil {
		return nil, err
	}
	if archived {
		return nil, ErrArchived
	}
	if role < authz.Curator && (createdBy == nil || *createdBy != a.User.ID) {
		return nil, ErrForbidden
	}
	if _, err := tx.Exec(ctx, `UPDATE skills SET tags = $2 WHERE id = $1`, skillID, norm); err != nil {
		return nil, err
	}
	if err := record(ctx, tx, a, "skill_tag", sp, map[string]any{"skill": name, "tags": norm}); err != nil {
		return nil, err
	}
	return norm, tx.Commit(ctx)
}

// ---- quota --------------------------------------------------------------------------

// checkQuota enforces the limits of the space (see package quota: those of the owner in a personal
// space, the space's own in a team space, each falling back to the runtime and configured
// defaults) inside the saving transaction, after the skill row is locked. A draft the author
// revises does not add a version, so it is not counted twice. The limits are read on every call,
// so a change by an instance admin applies to the next save.
func (s *Store) checkQuota(ctx context.Context, tx pgx.Tx, sp spaces.Space, skillID, by uuid.UUID, created bool, p prepared) error {
	if s.opt.Quota == nil {
		return nil
	}
	lim, err := s.opt.Quota.Resolve(ctx, sp)
	if err != nil {
		return err
	}
	where, raise := "this space", " (an instance admin can raise it)"
	if sp.Type == "personal" {
		where = "your personal space"
	}
	refuse := func(msg string) error { return fmt.Errorf("%w: %s%s", ErrQuota, msg, raise) }
	if max := lim.SkillVersions; max > 0 {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM skill_versions WHERE skill_id = $1`, skillID).Scan(&n); err != nil {
			return err
		}
		if n >= max {
			var ownDraft bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM skill_versions WHERE skill_id = $1 AND status = 'draft' AND created_by = $2
				AND version = (SELECT max(version) FROM skill_versions WHERE skill_id = $1))`, skillID, by).Scan(&ownDraft); err != nil {
				return err
			}
			if !ownDraft {
				return refuse(fmt.Sprintf("this skill has reached the limit of %d versions", max))
			}
		}
	}
	if max := lim.Skills; max > 0 && created {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM skills WHERE space_id = $1`, sp.ID).Scan(&n); err != nil {
			return err
		}
		if n > max {
			return refuse(fmt.Sprintf("%s is limited to %d skills", where, max))
		}
	}
	if max := lim.SkillBytes; max > 0 {
		var used int64
		if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(r.size), 0) FROM skill_resources r
			JOIN skill_versions v ON v.id = r.version_id JOIN skills k ON k.id = v.skill_id WHERE k.space_id = $1`, sp.ID).Scan(&used); err != nil {
			return err
		}
		var add int64
		for _, r := range p.resources {
			add += int64(r.Size)
		}
		if used+add > max {
			return refuse(fmt.Sprintf("%s is limited to %s of skill files", where, humanBytes(max)))
		}
	}
	return nil
}

func humanBytes(n int64) string {
	if n >= 1<<20 && n%(1<<20) == 0 {
		return fmt.Sprintf("%d MB", n>>20)
	}
	if n >= 1<<10 {
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}

// ---- move ---------------------------------------------------------------------------

// Move files the newest released version of a skill in another space. A skill is an
// instruction, and what a space's curators approved is no approval for another space's
// readers, so nothing carries its release over: the target gets a new skill with the same
// files (same digest) as a draft that its own curators have to review, in a personal space
// as the owner's own copy, released at once like every save there. The source skill is
// archived (not deleted: its versions and audit trail stay) unless keepSource is set.
// The caller needs curator rights in the source space and author rights in the target.
func (s *Store) Move(ctx context.Context, a docs.Actor, skillID, targetID uuid.UUID, keepSource bool) (Version, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Version{}, err
	}
	defer tx.Rollback(ctx)
	var name string
	var srcID uuid.UUID
	var tags []string
	var archived bool
	err = tx.QueryRow(ctx, `SELECT name, space_id, tags, archived_at IS NOT NULL FROM skills WHERE id = $1 FOR UPDATE`, skillID).
		Scan(&name, &srcID, &tags, &archived)
	if errors.Is(err, pgx.ErrNoRows) {
		return Version{}, ErrNotFound
	} else if err != nil {
		return Version{}, err
	}
	src, _, err := s.space(ctx, a, srcID, authz.Curator)
	if err != nil {
		return Version{}, err
	}
	if archived {
		return Version{}, ErrArchived
	}
	if targetID == srcID {
		return Version{}, invalid("the skill is already in this space")
	}
	dst, _, err := s.space(ctx, a, targetID, authz.Author)
	if err != nil {
		return Version{}, err
	}

	var srcVersion uuid.UUID
	err = tx.QueryRow(ctx, `SELECT id FROM skill_versions WHERE skill_id = $1 AND status = 'published'
		ORDER BY version DESC LIMIT 1`, skillID).Scan(&srcVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return Version{}, fmt.Errorf("%w: only a skill with a released version can be moved", ErrState)
	} else if err != nil {
		return Version{}, err
	}
	v, err := loadVersion(ctx, tx, srcVersion)
	if err != nil {
		return Version{}, err
	}
	if err := verifyStored(ctx, tx, v); err != nil {
		return Version{}, err
	}

	var newSkill uuid.UUID
	err = tx.QueryRow(ctx, `INSERT INTO skills (space_id, name, created_by, tags) VALUES ($1, $2, $3, $4)
		ON CONFLICT (space_id, name) DO NOTHING RETURNING id`, dst.ID, name, a.User.ID, tags).Scan(&newSkill)
	if errors.Is(err, pgx.ErrNoRows) {
		return Version{}, ErrNameTaken
	} else if err != nil {
		return Version{}, err
	}
	if err := s.checkQuota(ctx, tx, dst, newSkill, a.User.ID, true, prepared{resources: v.Resources}); err != nil {
		return Version{}, err
	}
	var newVersion uuid.UUID
	if err := tx.QueryRow(ctx, `INSERT INTO skill_versions (skill_id, version, description, requested_tools, digest, created_by)
		SELECT $1, 1, description, requested_tools, digest, $3 FROM skill_versions WHERE id = $2 RETURNING id`,
		newSkill, srcVersion, a.User.ID).Scan(&newVersion); err != nil {
		return Version{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO skill_resources (version_id, path, content, size, sha256)
		SELECT $1, path, content, size, sha256 FROM skill_resources WHERE version_id = $2`, newVersion, srcVersion); err != nil {
		return Version{}, err
	}
	if dst.Type == "personal" {
		if _, err := tx.Exec(ctx, `UPDATE skill_versions SET status = 'published', risk_class = 'A', published_by = $2, published_at = now()
			WHERE id = $1`, newVersion, a.User.ID); err != nil {
			return Version{}, err
		}
	}
	if !keepSource {
		if _, err := tx.Exec(ctx, `UPDATE skills SET archived_at = now(), archived_by = $2 WHERE id = $1`, skillID, a.User.ID); err != nil {
			return Version{}, err
		}
	}
	slug := func(sp spaces.Space) string {
		if sp.Type == "personal" {
			return "personal"
		}
		return sp.Slug
	}
	if err := record(ctx, tx, a, "skill_move_out", src, map[string]any{"skill": name, "version": v.Version, "digest": v.Digest,
		"to": slug(dst), "source_kept": keepSource}); err != nil {
		return Version{}, err
	}
	if err := record(ctx, tx, a, "skill_move_in", dst, map[string]any{"skill": name, "version": 1, "digest": v.Digest,
		"from": slug(src), "source_version": v.Version}); err != nil {
		return Version{}, err
	}
	out, err := loadVersion(ctx, tx, newVersion)
	if err != nil {
		return Version{}, err
	}
	return out, tx.Commit(ctx)
}

// ---- transfer of a personal space ------------------------------------------------------

// Blocked names a version BlockReleased withdrew.
type Blocked struct {
	Skill   string
	Version int
}

// BlockReleased withdraws every released or approved version of the skills in a space. It is
// used when a personal space becomes a team space: the owner released those versions alone,
// nobody reviewed them, and the approval of a single person must not turn into an
// organisation's skill. To use one again, a space admin lifts the block (unblock_skill) and a
// curator releases it.
func (s *Store) BlockReleased(ctx context.Context, a docs.Actor, spaceID uuid.UUID, reason string) ([]Blocked, error) {
	rows, err := s.pool.Query(ctx, `UPDATE skill_versions v SET status = 'blocked', blocked_by = $2, blocked_at = now(), block_reason = $3
		FROM skills k WHERE k.id = v.skill_id AND k.space_id = $1 AND v.status IN ('published', 'approved')
		RETURNING k.name, v.version`, spaceID, a.User.ID, reason)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Blocked
	for rows.Next() {
		var b Blocked
		if err := rows.Scan(&b.Skill, &b.Version); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// AuditBlocked writes the skill_block events of BlockReleased once the space is a team space,
// so that the names stay in the log (events of a personal space keep no details).
func (s *Store) AuditBlocked(ctx context.Context, a docs.Actor, sp spaces.Space, blocked []Blocked, reason string) {
	uid, sid := a.User.ID, sp.ID
	for _, b := range blocked {
		_ = audit.Insert(ctx, s.pool, audit.Event{UserID: &uid, Client: a.Client, Action: "skill_block", SpaceID: &sid,
			Details: map[string]any{"skill": b.Skill, "version": b.Version, "reason": reason}})
	}
}

// nameVisible reports whether the caller may see the skill that already holds a name: curators
// (and the owner of a personal space) see every skill of the space, everybody else a skill that
// is not archived and has a released version or a version of their own.
func (s *Store) nameVisible(ctx context.Context, tx pgx.Tx, a docs.Actor, spaceID, skillID uuid.UUID, archived bool) (bool, error) {
	if a.Roles.Role(spaceID) >= authz.Curator {
		return true, nil
	}
	if archived {
		return false, nil
	}
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM skill_versions WHERE skill_id = $1 AND (status = 'published' OR created_by = $2))`,
		skillID, a.User.ID).Scan(&ok)
	return ok, err
}
