package collections

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/behringer24/atrium-tablinum/internal/audit"
	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/docs"
	"github.com/behringer24/atrium-tablinum/internal/quota"
	"github.com/behringer24/atrium-tablinum/internal/spaces"
)

// The errors of this package reuse those of package docs, so that the MCP layer reports them alike:
// a collection the caller may not see is "not found", whether it exists or not.
var (
	ErrNotFound  = docs.ErrNotFound
	ErrForbidden = docs.ErrForbidden
	ErrQuota     = docs.ErrQuota
	ErrConflict  = docs.ErrConflict
	ErrSlugTaken = spaces.ErrSlugTaken
)

// Options are the limits from config.yaml (collections).
type Options struct {
	AllowIBANFields bool
	MaxUploadBytes  int64
	MaxPartBytes    int
	MaxImportRows   int
	UploadLinkTTL   time.Duration
	ImportTTL       time.Duration
	MaxPageSize     int
	MaxGroups       int
	QueryTimeout    time.Duration
	// ExportTimeout limits one export (export.go): it reads all its records in one statement.
	ExportTimeout time.Duration
	UndoDays      int
	// MaxFieldIndexes is the most indexes on fields a collection may have (0 = admins cannot set any);
	// MaxFieldIndexesTotal those of all collections together (0 = no limit).
	MaxFieldIndexes      int
	MaxFieldIndexesTotal int
	// OwnerURL is the account that owns the schema (database.migration_url): indexes on fields are built
	// and dropped with it, because the server's account may not change the schema. Empty = a connection
	// of the pool (an installation with one account).
	OwnerURL string
	// SlowQuery, HintRecords and HintQueries decide when a hint says that an index would pay off: a
	// query slower than SlowQuery (or one that hit QueryTimeout) that sorts by a field without an index,
	// or picks out few records by one (indexes.go, selective), is counted, and the hint comes once the
	// collection holds HintRecords records and HintQueries such queries were counted in 14 days.
	// Defaults 1s, 10000 and 5.
	SlowQuery   time.Duration
	HintRecords int
	HintQueries int
}

func (o *Options) defaults() {
	if o.MaxUploadBytes <= 0 {
		o.MaxUploadBytes = 100 << 20
	}
	if o.MaxPartBytes <= 0 {
		o.MaxPartBytes = 1 << 20
	}
	if o.MaxImportRows <= 0 {
		o.MaxImportRows = 500000
	}
	if o.UploadLinkTTL <= 0 {
		o.UploadLinkTTL = 15 * time.Minute
	}
	if o.ImportTTL <= 0 {
		o.ImportTTL = 24 * time.Hour
	}
	if o.MaxPageSize <= 0 {
		o.MaxPageSize = 1000
	}
	if o.MaxGroups <= 0 {
		o.MaxGroups = 10000
	}
	if o.QueryTimeout <= 0 {
		o.QueryTimeout = 15 * time.Second
	}
	if o.ExportTimeout <= 0 {
		o.ExportTimeout = 30 * time.Minute
	}
	if o.SlowQuery <= 0 {
		o.SlowQuery = time.Second
	}
	if o.HintRecords <= 0 {
		o.HintRecords = 10000
	}
	if o.HintQueries <= 0 {
		o.HintQueries = 5
	}
}

// Store manages collections. Every method checks the caller's role itself, independent of the MCP layer.
type Store struct {
	pool   *pgxpool.Pool
	spaces *spaces.Store
	docs   *docs.Store
	quota  *quota.Store
	opt    Options
	// cursorKey signs the cursors of query results.
	cursorKey []byte
}

func New(pool *pgxpool.Pool, sp *spaces.Store, ds *docs.Store, q *quota.Store, opt Options) *Store {
	opt.defaults()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		panic("no randomness: " + err.Error())
	}
	return &Store{pool: pool, spaces: sp, docs: ds, quota: q, opt: opt, cursorKey: key}
}

// Options returns the limits in effect.
func (s *Store) Options() Options { return s.opt }

// Collection is one collection with its schema.
type Collection struct {
	ID          uuid.UUID // the id of its node in the space tree
	Slug        string
	Name        string
	Description string
	Parent      spaces.Space
	// Personal is set for a collection in a personal space: it belongs to the owner alone.
	Personal bool
	Archived bool
	// Inherits says that the collection takes over the members of its space (inherit_members), which is
	// the default; an edition can close a collection to them.
	Inherits bool
	// AdminsOnly: only admins write records (the default in spaces with mandatory approval);
	// otherwise authors do.
	AdminsOnly bool
	Schema     Schema
	Version    int
	DocumentID *uuid.UUID
	MigratedAt *time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
	// Supplier is the service account that supplies the records (a supplied collection): its records come
	// from a source outside Atrium, and nobody but this account writes, imports or deletes them, admins
	// included. Nil: people write them, as WriteRole says. SupplierEmail is its address.
	Supplier      *uuid.UUID
	SupplierEmail string
	// Source says where the records come from and AsOf how current they are; shown with the collection and
	// with every query. Set by the supplier, or by those who manage a collection that has none.
	Source string
	AsOf   *time.Time
}

// Supplied says whether the records come from a supplier.
func (c Collection) Supplied() bool { return c.Supplier != nil }

// WriteRole is the least role that writes records.
func (c Collection) WriteRole() authz.Role {
	if c.AdminsOnly {
		return authz.Admin
	}
	return authz.Author
}

// auditSpace is the space an audit event of the collection is recorded for: the personal space itself
// for a collection in one, so that its name never shows in the audit log.
func (c Collection) auditSpace() uuid.UUID {
	if c.Personal {
		return c.Parent.ID
	}
	return c.ID
}

const collectionSelect = `
SELECT s.id, s.slug, s.name, s.description, s.status = 'archived', s.inherit_members, s.require_approval, s.parent_id,
       c.schema_version, c.fields, c.key_fields, c.compare_fields, c.document_id, c.migrated_at, c.created_at, c.updated_at,
       c.supplier_id, coalesce((SELECT u.email FROM users u WHERE u.id = c.supplier_id), ''), c.source, c.as_of
FROM spaces s JOIN collections c ON c.space_id = s.id `

type rowScanner interface{ Scan(dest ...any) error }

func scanCollection(r rowScanner) (Collection, uuid.UUID, error) {
	var (
		c      Collection
		parent *uuid.UUID
		fields []byte
	)
	err := r.Scan(&c.ID, &c.Slug, &c.Name, &c.Description, &c.Archived, &c.Inherits, &c.AdminsOnly, &parent,
		&c.Version, &fields, &c.Schema.Key, &c.Schema.Compare, &c.DocumentID, &c.MigratedAt, &c.CreatedAt, &c.UpdatedAt,
		&c.Supplier, &c.SupplierEmail, &c.Source, &c.AsOf)
	if errors.Is(err, pgx.ErrNoRows) {
		return Collection{}, uuid.Nil, ErrNotFound
	}
	if err != nil {
		return Collection{}, uuid.Nil, err
	}
	if err := json.Unmarshal(fields, &c.Schema.Fields); err != nil {
		return Collection{}, uuid.Nil, err
	}
	if parent == nil {
		return Collection{}, uuid.Nil, fmt.Errorf("collection %s has no parent", c.ID)
	}
	return c, *parent, nil
}

func (s *Store) load(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id uuid.UUID, lock string) (Collection, error) {
	c, parent, err := scanCollection(q.QueryRow(ctx, collectionSelect+`WHERE s.id = $1 AND s.type = 'collection'`+lock, id))
	if err != nil {
		return Collection{}, err
	}
	p, err := s.spaces.GetByID(ctx, parent)
	if err != nil {
		return Collection{}, err
	}
	c.Parent = p
	c.Personal = p.Type == spaces.TypePersonal
	c.Archived = c.Archived || p.Archived
	return c, nil
}

// CanManage says whether the caller manages the collection (change, schema, archive, delete, members): its
// admins do, computed like every role (internal/authz). While it takes over the members of its space these
// are the admins of the space, unless an entry of the caller's own in the collection says otherwise; a
// collection closed to its space (an edition can do that) is managed by its own admins. An archived
// collection keeps its admins and nobody else.
func CanManage(a docs.Actor, c Collection) bool {
	return a.Roles.Role(c.ID) == authz.Admin
}

// Get returns a collection the caller may read; an archived one only to those who manage it.
func (s *Store) Get(ctx context.Context, a docs.Actor, id uuid.UUID) (Collection, error) {
	c, err := s.load(ctx, s.pool, id, "")
	if err != nil {
		return Collection{}, err
	}
	if c.Archived {
		if !CanManage(a, c) {
			return Collection{}, ErrNotFound
		}
		return c, nil
	}
	if !a.Roles.Can(c.ID, authz.Reader) {
		return Collection{}, ErrNotFound
	}
	return c, nil
}

// Visible lists the collections the caller may read, ordered by name; with archived also the archived
// ones they manage.
func (s *Store) Visible(ctx context.Context, a docs.Actor, archived bool) ([]Collection, error) {
	// An archived collection keeps its admins (internal/authz), so the readable ones include the archived
	// ones the caller manages.
	ids := a.Roles.Spaces(authz.Reader)
	rows, err := s.pool.Query(ctx, collectionSelect+`
WHERE s.type = 'collection' AND s.id = ANY($1::uuid[])
ORDER BY s.name, s.id`, nonNil(ids))
	if err != nil {
		return nil, err
	}
	type item struct {
		c      Collection
		parent uuid.UUID
	}
	var items []item
	for rows.Next() {
		c, parent, err := scanCollection(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, item{c, parent})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	parents := map[uuid.UUID]spaces.Space{}
	var out []Collection
	for _, it := range items {
		p, ok := parents[it.parent]
		if !ok {
			if p, err = s.spaces.GetByID(ctx, it.parent); err != nil {
				return nil, err
			}
			parents[it.parent] = p
		}
		it.c.Parent = p
		it.c.Personal = p.Type == spaces.TypePersonal
		it.c.Archived = it.c.Archived || p.Archived
		if it.c.Archived && !(archived && CanManage(a, it.c)) {
			continue
		}
		if !it.c.Archived && !a.Roles.Can(it.c.ID, authz.Reader) {
			continue
		}
		out = append(out, it.c)
	}
	return out, nil
}

// ManagedIn lists the collections of a space (directly below it) that the caller manages, archived ones
// included, ordered by name: those an export of the space takes along. A collection of the space that the
// caller does not manage is left out without a trace, as it is for every other list.
func (s *Store) ManagedIn(ctx context.Context, a docs.Actor, spaceID uuid.UUID) ([]Collection, error) {
	rows, err := s.pool.Query(ctx, collectionSelect+`
WHERE s.type = 'collection' AND s.parent_id = $1
ORDER BY s.name, s.id`, spaceID)
	if err != nil {
		return nil, err
	}
	var list []Collection
	for rows.Next() {
		c, _, err := scanCollection(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, nil
	}
	p, err := s.spaces.GetByID(ctx, spaceID)
	if err != nil {
		return nil, err
	}
	var out []Collection
	for _, c := range list {
		c.Parent = p
		c.Personal = p.Type == spaces.TypePersonal
		c.Archived = c.Archived || p.Archived
		if CanManage(a, c) {
			out = append(out, c)
		}
	}
	return out, nil
}

func nonNil(ids []uuid.UUID) []uuid.UUID {
	if ids == nil {
		return []uuid.UUID{}
	}
	return ids
}

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)

// CreateParams describe a new collection.
type CreateParams struct {
	// ParentID is the team or personal space the collection belongs to.
	ParentID    uuid.UUID
	Slug        string // team spaces only; empty = derived from the name
	Name        string
	Description string
	Schema      Schema
	// AdminsOnly: only admins write records; nil = as the space (admins only where approval is mandatory).
	AdminsOnly *bool
}

func checkTexts(name, description string) (string, string, error) {
	name, description = strings.TrimSpace(name), strings.TrimSpace(description)
	if name == "" || utf8.RuneCountInString(name) > 200 {
		return "", "", invalid("the name needs 1 to 200 characters")
	}
	if utf8.RuneCountInString(description) > 10000 {
		return "", "", invalid("the description has at most 10000 characters")
	}
	return name, description, nil
}

// slugFrom derives a slug from a name.
func slugFrom(name string) string {
	s := strings.ReplaceAll(ColumnName(name), "_", "-")
	if len(s) > 63 {
		s = strings.TrimRight(s[:63], "-")
	}
	if len(s) < 2 {
		s = "collection-" + s
	}
	return s
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("no randomness: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// Create adds a collection below a team space (its admins) or a personal space (its owner).
func (s *Store) Create(ctx context.Context, a docs.Actor, p CreateParams) (Collection, error) {
	parent, err := s.spaces.GetByID(ctx, p.ParentID)
	if err != nil || a.Roles.Role(p.ParentID) == authz.None {
		return Collection{}, ErrNotFound
	}
	if parent.Archived || parent.Type == spaces.TypeCollection {
		return Collection{}, ErrNotFound
	}
	if a.Roles.Role(p.ParentID) != authz.Admin {
		return Collection{}, ErrForbidden
	}
	name, description, err := checkTexts(p.Name, p.Description)
	if err != nil {
		return Collection{}, err
	}
	if err := p.Schema.Validate(s.opt.AllowIBANFields); err != nil {
		return Collection{}, err
	}
	slug := strings.ToLower(strings.TrimSpace(p.Slug))
	if parent.Type == spaces.TypePersonal {
		// The slug of a collection in a personal space must not tell anybody else that it exists, so
		// it is random; the owner refers to it by its name.
		slug = "personal-c-" + randomHex(5)
	} else {
		if slug == "" {
			slug = slugFrom(name)
		}
		if !slugRe.MatchString(slug) || strings.HasPrefix(slug, "personal-") {
			return Collection{}, invalid("slug: 2-63 characters from a-z, 0-9, '-'; prefix 'personal-' is reserved")
		}
	}
	adminsOnly := parent.RequireApproval
	if p.AdminsOnly != nil {
		adminsOnly = *p.AdminsOnly
	}
	if err := s.checkCollectionQuota(ctx, parent); err != nil {
		return Collection{}, err
	}
	c := Collection{Slug: slug, Name: name, Description: description, Parent: parent, Personal: parent.Type == spaces.TypePersonal,
		AdminsOnly: adminsOnly, Schema: p.Schema, Version: 1}
	text, err := s.docs.PrepareCollectionText(ctx, c.Name, describeText(c))
	if err != nil {
		return Collection{}, err
	}
	fields, err := json.Marshal(c.Schema.Fields)
	if err != nil {
		return Collection{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Collection{}, err
	}
	defer tx.Rollback(ctx)
	if err := tx.QueryRow(ctx, `
INSERT INTO spaces (slug, name, description, type, require_approval, parent_id)
VALUES ($1, $2, $3, 'collection', $4, $5) RETURNING id`, slug, name, description, adminsOnly, parent.ID).Scan(&c.ID); err != nil {
		if isUnique(err) {
			return Collection{}, ErrSlugTaken
		}
		return Collection{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO collections (space_id, fields, key_fields, compare_fields, created_by, updated_by)
VALUES ($1, $2, $3, $4, $5, $5)`, c.ID, fields, nonNilStr(c.Schema.Key), nonNilStr(c.Schema.Compare), a.User.ID); err != nil {
		return Collection{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO collection_counts (collection_id) VALUES ($1)`, c.ID); err != nil {
		return Collection{}, err
	}
	if err := writeSchemaVersion(ctx, tx, c.ID, 1, c.Schema, a.User.ID); err != nil {
		return Collection{}, err
	}
	docID, err := s.docs.PutCollectionDoc(ctx, tx, a, c.ID, nil, text)
	if err != nil {
		return Collection{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE collections SET document_id = $2 WHERE space_id = $1`, c.ID, docID); err != nil {
		return Collection{}, err
	}
	c.DocumentID = &docID
	if err := s.record(ctx, tx, a, c, "collection_create", map[string]any{"collection": c.Slug, "fields": len(c.Schema.Fields)}); err != nil {
		return Collection{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Collection{}, err
	}
	s.spaces.Changed()
	return s.load(ctx, s.pool, c.ID, "")
}

func nonNilStr(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func writeSchemaVersion(ctx context.Context, tx pgx.Tx, id uuid.UUID, version int, sc Schema, by uuid.UUID) error {
	fields, err := json.Marshal(sc.Fields)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO collection_schemas (collection_id, version, fields, key_fields, compare_fields, created_by)
VALUES ($1, $2, $3, $4, $5, $6)`, id, version, fields, nonNilStr(sc.Key), nonNilStr(sc.Compare), by)
	return err
}

func isUnique(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

// checkCollectionQuota refuses one more collection when the space has reached its limit.
func (s *Store) checkCollectionQuota(ctx context.Context, parent spaces.Space) error {
	if s.quota == nil {
		return nil
	}
	lim, err := s.quota.Resolve(ctx, parent)
	if err != nil {
		return err
	}
	if lim.Collections <= 0 {
		return nil
	}
	n, _, _, err := quota.CollectionUsage(ctx, s.pool, parent.ID)
	if err != nil {
		return err
	}
	if n+1 > lim.Collections {
		return errors.Join(ErrQuota, fmt.Errorf("too many collections: the limit of this space is %d (an instance admin can raise it)", lim.Collections))
	}
	return nil
}

// checkObjectQuota refuses growth beyond the limits of the space the collection belongs to.
func (s *Store) checkObjectQuota(ctx context.Context, q quota.Querier, c Collection, addObjects int, addBytes int64) error {
	if s.quota == nil || (addObjects <= 0 && addBytes <= 0) {
		return nil
	}
	lim, err := s.quota.Resolve(ctx, c.Parent)
	if err != nil {
		return err
	}
	if lim.Objects <= 0 && lim.ObjectBytes <= 0 {
		return nil
	}
	_, n, bytes, err := quota.CollectionUsage(ctx, q, c.Parent.ID)
	if err != nil {
		return err
	}
	if lim.Objects > 0 && addObjects > 0 && n+addObjects > lim.Objects {
		return errors.Join(ErrQuota, fmt.Errorf("too many records: the collections of this space may hold %d (an instance admin can raise it)", lim.Objects))
	}
	if lim.ObjectBytes > 0 && addBytes > 0 && bytes+addBytes > lim.ObjectBytes {
		return errors.Join(ErrQuota, fmt.Errorf("storage limit reached: the records of this space may take %d KB (an instance admin can raise it)", lim.ObjectBytes>>10))
	}
	return nil
}

// UpdateParams change the name, the description or who writes records.
type UpdateParams struct {
	Name        *string
	Description *string
	AdminsOnly  *bool
}

// Update changes the settings of a collection (its admins and those of its space).
func (s *Store) Update(ctx context.Context, a docs.Actor, id uuid.UUID, p UpdateParams) (Collection, error) {
	c, err := s.Get(ctx, a, id)
	if err != nil {
		return Collection{}, err
	}
	if !CanManage(a, c) {
		return Collection{}, ErrForbidden
	}
	if c.Archived {
		return Collection{}, invalid("the collection is archived; restore it first")
	}
	name, description := c.Name, c.Description
	if p.Name != nil {
		name = *p.Name
	}
	if p.Description != nil {
		description = *p.Description
	}
	if name, description, err = checkTexts(name, description); err != nil {
		return Collection{}, err
	}
	c.Name, c.Description = name, description
	if p.AdminsOnly != nil {
		c.AdminsOnly = *p.AdminsOnly
	}
	text, err := s.docs.PrepareCollectionText(ctx, c.Name, describeText(c))
	if err != nil {
		return Collection{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Collection{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE spaces SET name = $2, description = $3, require_approval = $4 WHERE id = $1 AND type = 'collection'`,
		c.ID, c.Name, c.Description, c.AdminsOnly); err != nil {
		return Collection{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE collections SET updated_by = $2, updated_at = now() WHERE space_id = $1`, c.ID, a.User.ID); err != nil {
		return Collection{}, err
	}
	if err := s.putDoc(ctx, tx, a, &c, text); err != nil {
		return Collection{}, err
	}
	if err := s.record(ctx, tx, a, c, "collection_update", map[string]any{"collection": c.Slug, "admins_only": c.AdminsOnly}); err != nil {
		return Collection{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Collection{}, err
	}
	s.spaces.Changed()
	return s.load(ctx, s.pool, c.ID, "")
}

// putDoc writes the description document and keeps its id.
func (s *Store) putDoc(ctx context.Context, tx pgx.Tx, a docs.Actor, c *Collection, text docs.CollectionText) error {
	docID, err := s.docs.PutCollectionDoc(ctx, tx, a, c.ID, c.DocumentID, text)
	if errors.Is(err, pgx.ErrNoRows) { // the document is gone: write a new one
		docID, err = s.docs.PutCollectionDoc(ctx, tx, a, c.ID, nil, text)
	}
	if err != nil {
		return err
	}
	c.DocumentID = &docID
	_, err = tx.Exec(ctx, `UPDATE collections SET document_id = $2 WHERE space_id = $1`, c.ID, docID)
	return err
}

// SetArchived archives or restores a collection. An archived collection is seen only by those who
// manage it; its records stay.
func (s *Store) SetArchived(ctx context.Context, a docs.Actor, id uuid.UUID, archived bool) (Collection, error) {
	c, err := s.Get(ctx, a, id)
	if err != nil {
		return Collection{}, err
	}
	if !CanManage(a, c) {
		return Collection{}, ErrForbidden
	}
	if c.Parent.Archived {
		return Collection{}, invalid("the space of the collection is archived")
	}
	status := "active"
	action := "collection_unarchive"
	if archived {
		status, action = "archived", "collection_archive"
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Collection{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE spaces SET status = $2 WHERE id = $1 AND type = 'collection'`, c.ID, status); err != nil {
		return Collection{}, err
	}
	if err := s.record(ctx, tx, a, c, action, map[string]any{"collection": c.Slug}); err != nil {
		return Collection{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Collection{}, err
	}
	s.spaces.Changed()
	return s.load(ctx, s.pool, c.ID, "")
}

// Delete removes a collection with all its records, schema versions, imports and its description, for
// good. It returns the number of records deleted.
func (s *Store) Delete(ctx context.Context, a docs.Actor, id uuid.UUID) (int, error) {
	c, err := s.Get(ctx, a, id)
	if err != nil {
		return 0, err
	}
	if !CanManage(a, c) {
		return 0, ErrForbidden
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM collection_objects WHERE collection_id = $1`, c.ID).Scan(&n); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM spaces WHERE id = $1 AND type = 'collection'`, c.ID); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM quotas WHERE scope = 'space' AND scope_id = $1`, c.ID); err != nil {
		return 0, err
	}
	ev := audit.Event{UserID: &a.User.ID, Client: client(a), Action: "collection_delete", Personal: c.Personal,
		Details: map[string]any{"collection": c.Slug, "records": n}}
	sid := c.Parent.ID // the node is gone; the event belongs to the space it was in
	ev.SpaceID = &sid
	if err := audit.Insert(ctx, tx, ev); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	s.spaces.Changed()
	return n, nil
}

func client(a docs.Actor) string {
	c := strings.ToLower(strings.TrimSpace(a.Client))
	if c == "" {
		return "api"
	}
	if len(c) > 40 {
		c = c[:40]
	}
	return c
}

// record writes an audit event of the collection; in a personal space it keeps no details.
func (s *Store) record(ctx context.Context, q audit.Execer, a docs.Actor, c Collection, action string, details map[string]any) error {
	sid := c.auditSpace()
	uid := a.User.ID
	return audit.Insert(ctx, q, audit.Event{UserID: &uid, Client: client(a), Action: action, SpaceID: &sid, Personal: c.Personal, Details: details})
}

// describeText is the text of the description document: what the collection is and which fields it
// has, never its records.
func describeText(c Collection) string {
	var b strings.Builder
	where := "the space " + c.Parent.Name
	if c.Personal {
		where = "a personal space"
	}
	fmt.Fprintf(&b, "Collection %q (%s) in %s: structured records that query_objects filters, counts and sums exactly; describe_collection shows the schema.\n\n", c.Name, c.Slug, where)
	if c.Description != "" {
		b.WriteString(c.Description)
		b.WriteString("\n\n")
	}
	b.WriteString("Fields:\n")
	for _, f := range c.Schema.Fields {
		fmt.Fprintf(&b, "- %s (%s", f.Name, fieldSummary(f, c.Schema))
		b.WriteString(")")
		if f.Description != "" {
			b.WriteString(": " + f.Description)
		}
		if len(f.Aliases) > 0 {
			b.WriteString(" Also called: " + strings.Join(f.Aliases, ", ") + ".")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// fieldSummary is the short description of a field's type and properties.
func fieldSummary(f Field, sc Schema) string {
	parts := []string{f.Type}
	if f.Type == TypeChoice {
		parts[0] = "choice: " + strings.Join(f.Choices, ", ")
	}
	if f.Unit != "" {
		parts = append(parts, f.Unit)
	}
	if f.Required {
		parts = append(parts, "required")
	}
	if sc.isKey(f.Name) {
		parts = append(parts, "key")
	}
	return strings.Join(parts, ", ")
}

// Counts returns the number of records of the given collections, from the counts the database keeps.
func (s *Store) Counts(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]int, error) {
	rows, err := s.pool.Query(ctx, `
SELECT collection_id, sum(objects)::bigint FROM (
    SELECT collection_id, objects FROM collection_counts WHERE collection_id = ANY($1::uuid[])
    UNION ALL
    SELECT collection_id, objects FROM collection_count_changes WHERE collection_id = ANY($1::uuid[])
) u GROUP BY collection_id`, nonNil(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]int{}
	for rows.Next() {
		var (
			id uuid.UUID
			n  int
		)
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// UndoAvailable says whether the last schema change of the collection can still be undone.
func (s *Store) UndoAvailable(ctx context.Context, c Collection) bool {
	if c.MigratedAt == nil {
		return false
	}
	var ok bool
	_ = s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM collection_backups WHERE collection_id = $1 AND schema_version = $2)
  OR NOT EXISTS (SELECT 1 FROM collection_objects WHERE collection_id = $1)`, c.ID, c.Version-1).Scan(&ok)
	return ok
}
