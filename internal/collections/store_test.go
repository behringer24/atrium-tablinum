package collections_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/chunk"
	"github.com/behringer24/atrium-tablinum/internal/collections"
	"github.com/behringer24/atrium-tablinum/internal/dbtest"
	"github.com/behringer24/atrium-tablinum/internal/docs"
	"github.com/behringer24/atrium-tablinum/internal/ingest"
	"github.com/behringer24/atrium-tablinum/internal/quota"
	"github.com/behringer24/atrium-tablinum/internal/spaces"
	"github.com/behringer24/atrium-tablinum/internal/users"
)

type fakeEmbedder struct{}

func (fakeEmbedder) Model() string              { return "test" }
func (fakeEmbedder) Dimensions() int            { return dbtest.Dimensions }
func (fakeEmbedder) Ping(context.Context) error { return nil }
func (fakeEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{0, 0, 1, 0}
	}
	return out, nil
}

type env struct {
	ctx     context.Context
	pool    *pgxpool.Pool
	users   *users.Store
	spaces  *spaces.Store
	checker *authz.Checker
	quota   *quota.Store
	docs    *docs.Store
	store   *collections.Store
}

func setup(t *testing.T, opt collections.Options) *env {
	t.Helper()
	pool := dbtest.NewPool(t)
	e := &env{ctx: context.Background(), pool: pool}
	e.users = users.New(pool, users.Options{BootstrapAdmins: []string{"boss@x.de"}, PersonalEnabled: true})
	e.spaces = spaces.New(pool)
	e.checker = authz.NewChecker(pool, time.Minute)
	e.users.OnChange = e.checker.InvalidateAll
	e.spaces.OnChange = e.checker.InvalidateAll
	ing, err := ingest.New(ingest.Config{MaxDocumentBytes: 50000, Chunk: chunk.Options{TargetTokens: 100, MaxTokens: 150}, FTSLanguages: []string{"simple"}}, fakeEmbedder{})
	if err != nil {
		t.Fatal(err)
	}
	e.quota = quota.New(pool, quota.Defaults{})
	e.docs = docs.New(pool, e.spaces, ing, docs.Options{Quota: e.quota})
	e.store = collections.New(pool, e.spaces, e.docs, e.quota, opt)
	return e
}

func (e *env) user(t *testing.T, email string) users.User {
	t.Helper()
	u, err := e.users.Provision(e.ctx, users.Identity{EmailVerified: true, IDP: "t", Subject: email, Email: email})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func (e *env) actor(t *testing.T, email string) docs.Actor {
	t.Helper()
	u := e.user(t, email)
	e.checker.InvalidateAll()
	roles, err := e.checker.EffectiveRoles(e.ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	return docs.Actor{User: u, Roles: roles, Client: "test"}
}

func (e *env) team(t *testing.T, slug string, approval bool, members map[string]authz.Role) spaces.Space {
	t.Helper()
	sp, err := e.spaces.CreateTeam(e.ctx, spaces.CreateParams{Slug: slug, Name: slug, RequireApproval: approval})
	if err != nil {
		t.Fatal(err)
	}
	for email, role := range members {
		u := e.user(t, email)
		if err := e.spaces.SetMember(e.ctx, sp.ID, spaces.PrincipalUser, u.ID, role, u.ID); err != nil {
			t.Fatal(err)
		}
	}
	return sp
}

func partners() collections.Schema {
	return collections.Schema{
		Fields: []collections.Field{
			{Name: "partner_id", Type: collections.TypeText, Required: true, Normalize: []string{collections.NormTrim, collections.NormCase, collections.NormSeparators}},
			{Name: "company_name", Type: collections.TypeText, Required: true, Aliases: []string{"Firma"}},
			{Name: "country", Type: collections.TypeText},
			{Name: "status", Type: collections.TypeChoice, Choices: []string{"active", "inactive", "prospect"}},
			{Name: "annual_revenue", Type: collections.TypeNumber, Unit: "EUR", DecimalComma: true},
			{Name: "currency", Type: collections.TypeText},
			{Name: "contract_end", Type: collections.TypeDate, DateFormats: []string{"DD.MM.YYYY", "YYYY-MM-DD"}},
			{Name: "products", Type: collections.TypeList},
		},
		Key: []string{"partner_id"},
	}
}

func items(data ...map[string]any) []collections.Item {
	out := make([]collections.Item, len(data))
	for i, d := range data {
		out[i] = collections.Item{Data: d}
	}
	return out
}

func TestCollectionLifecycleRightsAndQueries(t *testing.T) {
	e := setup(t, collections.Options{})
	sales := e.team(t, "sales", false, map[string]authz.Role{"lead@x.de": authz.Admin, "rep@x.de": authz.Author, "viewer@x.de": authz.Reader})
	lead := e.actor(t, "lead@x.de")
	c, err := e.store.Create(e.ctx, lead, collections.CreateParams{ParentID: sales.ID, Name: "Business partners", Description: "One record per partner.", Schema: partners()})
	if err != nil {
		t.Fatal(err)
	}
	if c.Slug != "business-partners" || c.AdminsOnly || c.Version != 1 || c.DocumentID == nil {
		t.Fatalf("created %+v", c)
	}
	// An author of the space cannot create a collection; a stranger does not see the space.
	if _, err := e.store.Create(e.ctx, e.actor(t, "rep@x.de"), collections.CreateParams{ParentID: sales.ID, Name: "X", Schema: partners()}); !errors.Is(err, collections.ErrForbidden) {
		t.Fatalf("author created a collection: %v", err)
	}
	stranger := e.actor(t, "stranger@x.de")
	if _, err := e.store.Get(e.ctx, stranger, c.ID); !errors.Is(err, collections.ErrNotFound) {
		t.Fatalf("stranger sees the collection: %v", err)
	}
	if vis, _ := e.store.Visible(e.ctx, stranger, false); len(vis) != 0 {
		t.Fatalf("stranger lists %d collections", len(vis))
	}
	// The collection inherits the roles of its space.
	rep, viewer := e.actor(t, "rep@x.de"), e.actor(t, "viewer@x.de")
	if rep.Roles.Role(c.ID) != authz.Author || viewer.Roles.Role(c.ID) != authz.Reader || lead.Roles.Role(c.ID) != authz.None {
		// lead's roles were computed before the collection existed
	}
	lead = e.actor(t, "lead@x.de")
	if lead.Roles.Role(c.ID) != authz.Admin || rep.Roles.Role(c.ID) != authz.Author || viewer.Roles.Role(c.ID) != authz.Reader {
		t.Fatalf("roles lead %v rep %v viewer %v", lead.Roles.Role(c.ID), rep.Roles.Role(c.ID), viewer.Roles.Role(c.ID))
	}

	// Writing: the reader may not, the author may.
	if _, err := e.store.Write(e.ctx, viewer, c.ID, collections.WriteParams{Items: items(map[string]any{"partner_id": "P-1", "company_name": "A"})}); !errors.Is(err, collections.ErrForbidden) {
		t.Fatalf("reader wrote: %v", err)
	}
	res, err := e.store.Write(e.ctx, rep, c.ID, collections.WriteParams{Items: items(
		map[string]any{"partner_id": "P-10042", "company_name": "Muster GmbH", "country": "DE", "status": "active", "annual_revenue": "245000.10", "currency": "EUR", "contract_end": "2027-03-31", "products": []any{"Payment", "Affiliate"}},
		map[string]any{"partner_id": "P-10043", "company_name": "Exemple SARL", "country": "FR", "status": "active", "annual_revenue": 120000.2, "currency": "EUR"},
		map[string]any{"partner_id": "P-10044", "company_name": "Sample Ltd", "country": "GB", "status": "inactive", "annual_revenue": 99000, "currency": "GBP"},
		map[string]any{"partner_id": "P-10045", "company_name": "Beispiel AG", "country": "DE", "status": "prospect"},
	)})
	if err != nil || !res.Written || res.Created != 4 {
		t.Fatalf("write: %+v %v", res, err)
	}
	// Strict mode refuses the whole call when one record is wrong.
	res, err = e.store.Write(e.ctx, rep, c.ID, collections.WriteParams{Items: items(
		map[string]any{"partner_id": "P-2", "company_name": "B"},
		map[string]any{"partner_id": "P-3", "company_name": "C", "status": "Active"},
	)})
	if err != nil || res.Written || res.Refused != 1 || res.Created != 1 {
		t.Fatalf("strict refusal: %+v %v", res, err)
	}
	// Upsert by a key written differently changes the existing record.
	res, err = e.store.Write(e.ctx, rep, c.ID, collections.WriteParams{Items: items(map[string]any{"partner_id": " p 10042", "status": "inactive"})})
	if err != nil || !res.Written || res.Updated != 1 || res.Items[0].Revision != 2 {
		t.Fatalf("upsert: %+v %v", res, err)
	}
	// Insert mode refuses an existing key.
	res, _ = e.store.Write(e.ctx, rep, c.ID, collections.WriteParams{Mode: collections.ModeInsert, Items: items(map[string]any{"partner_id": "P10042", "company_name": "Dup"})})
	if res.Written || res.Refused != 1 {
		t.Fatalf("insert of an existing key: %+v", res)
	}
	// Lenient mode parks what does not fit.
	res, err = e.store.Write(e.ctx, rep, c.ID, collections.WriteParams{Lenient: true, Items: items(map[string]any{"partner_id": "P-10046", "company_name": "Parked", "annual_revenue": "viel", "branche": "Retail"})})
	if err != nil || !res.Written || res.Created != 1 || res.Parked != 2 {
		t.Fatalf("lenient: %+v %v", res, err)
	}

	// Exact queries.
	q, err := e.store.Query(e.ctx, viewer, c.ID, collections.Query{
		Filter: map[string]any{"country": map[string]any{"eq": "DE"}, "annual_revenue": map[string]any{"gte": 100000}},
		Select: []string{"company_name", "annual_revenue"}, Count: true})
	if err != nil || q.Total == nil || *q.Total != 1 || len(q.Objects) != 1 || q.Objects[0].Data["company_name"] != "Muster GmbH" {
		t.Fatalf("query: %+v %v", q, err)
	}
	if q.Missing["annual_revenue"] != 2 || q.Parked["annual_revenue"] != 1 {
		t.Fatalf("missing values: %+v %+v", q.Missing, q.Parked)
	}
	q, err = e.store.Query(e.ctx, viewer, c.ID, collections.Query{
		Filter: map[string]any{"or": []any{map[string]any{"country": map[string]any{"in": []any{"FR", "GB"}}}, map[string]any{"products": map[string]any{"contains": "Payment"}}}},
		Sort:   []collections.SortKey{{Field: "annual_revenue", Desc: true}}, Limit: 2})
	if err != nil || len(q.Objects) != 2 || q.NextCursor == "" || q.Objects[0].Data["company_name"] != "Muster GmbH" {
		t.Fatalf("or/in/contains/sort: %+v %v", q, err)
	}
	next, err := e.store.Query(e.ctx, viewer, c.ID, collections.Query{
		Filter: map[string]any{"or": []any{map[string]any{"country": map[string]any{"in": []any{"FR", "GB"}}}, map[string]any{"products": map[string]any{"contains": "Payment"}}}},
		Sort:   []collections.SortKey{{Field: "annual_revenue", Desc: true}}, Limit: 2, Cursor: q.NextCursor})
	if err != nil || len(next.Objects) != 1 || next.NextCursor != "" || next.Objects[0].Data["company_name"] != "Sample Ltd" {
		t.Fatalf("second page: %+v %v", next, err)
	}
	if _, err := e.store.Query(e.ctx, viewer, c.ID, collections.Query{Filter: map[string]any{"country": map[string]any{"eq": "DE"}}, Cursor: q.NextCursor}); err == nil {
		t.Fatal("cursor of another query accepted")
	}
	q, _ = e.store.Query(e.ctx, viewer, c.ID, collections.Query{Filter: map[string]any{"not": map[string]any{"country": map[string]any{"eq": "DE"}}}, Count: true})
	if *q.Total != 3 { // FR, GB and the parked record without a country
		t.Fatalf("not: %d", *q.Total)
	}
	q, _ = e.store.Query(e.ctx, viewer, c.ID, collections.Query{Filter: map[string]any{"contract_end": map[string]any{"lt": "today+2000"}}, Count: true})
	if *q.Total != 1 {
		t.Fatalf("date relative to today: %d", *q.Total)
	}
	if _, err := e.store.Query(e.ctx, viewer, c.ID, collections.Query{Filter: map[string]any{"nope": map[string]any{"eq": 1}}}); err == nil {
		t.Fatal("unknown field accepted in a filter")
	}

	// Exact aggregation: 0.1 + 0.2 stays 0.3.
	if _, err := e.store.Write(e.ctx, rep, c.ID, collections.WriteParams{Items: items(
		map[string]any{"partner_id": "D1", "company_name": "d1", "country": "NL", "annual_revenue": 0.1, "currency": "EUR"},
		map[string]any{"partner_id": "D2", "company_name": "d2", "country": "NL", "annual_revenue": 0.2, "currency": "EUR"},
	)}); err != nil {
		t.Fatal(err)
	}
	agg, err := e.store.Aggregate(e.ctx, viewer, c.ID, collections.Aggregation{
		GroupBy: []string{"country", "currency"},
		Metrics: []collections.Metric{{Op: "sum", Field: "annual_revenue"}, {Op: "count_distinct", Field: "status"}},
		SortBy:  "sum_annual_revenue", Desc: true})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, g := range agg.Groups {
		if g.Key["country"] == "NL" {
			found = true
			if g.Count != 2 || g.Metrics["sum_annual_revenue"] != "0.3" {
				t.Fatalf("exact sum: %+v", g)
			}
		}
	}
	if !found || agg.Groups[0].Key["country"] != "DE" {
		t.Fatalf("groups: %+v", agg.Groups)
	}

	// Update by id needs the revision; deleting by key works.
	q, _ = e.store.Query(e.ctx, viewer, c.ID, collections.Query{Filter: map[string]any{"partner_id": map[string]any{"eq": "P-10043"}}})
	oid := uuid.MustParse(q.Objects[0].ID)
	res, _ = e.store.Write(e.ctx, rep, c.ID, collections.WriteParams{Items: []collections.Item{{ID: &oid, Data: map[string]any{"country": "BE"}}}})
	if res.Written || res.Refused != 1 {
		t.Fatalf("update without revision: %+v", res)
	}
	res, err = e.store.Write(e.ctx, rep, c.ID, collections.WriteParams{Items: []collections.Item{{ID: &oid, Revision: q.Objects[0].Revision, Data: map[string]any{"country": nil}}}})
	if err != nil || res.Updated != 1 {
		t.Fatalf("update removing a field: %+v %v", res, err)
	}
	res, err = e.store.Write(e.ctx, rep, c.ID, collections.WriteParams{Items: []collections.Item{{Delete: true, Data: map[string]any{"partner_id": "D2"}}}})
	if err != nil || res.Deleted != 1 {
		t.Fatalf("delete by key: %+v %v", res, err)
	}

	// Search finds the description, readers only.
	st, err := e.store.Stats(e.ctx, viewer, c.ID)
	if err != nil || st.Objects != 6 || st.WithExtra != 1 || st.ExtraFields["branche"] != 1 {
		t.Fatalf("stats: %+v %v", st, err)
	}
}

func TestApprovalSpacePersonalAndQuota(t *testing.T) {
	e := setup(t, collections.Options{})
	finance := e.team(t, "finance", true, map[string]authz.Role{"fa@x.de": authz.Admin, "fc@x.de": authz.Curator})
	fa := e.actor(t, "fa@x.de")
	c, err := e.store.Create(e.ctx, fa, collections.CreateParams{ParentID: finance.ID, Name: "Contracts", Schema: partners()})
	if err != nil || !c.AdminsOnly {
		t.Fatalf("approval space: %+v %v", c, err)
	}
	fc := e.actor(t, "fc@x.de")
	if _, err := e.store.Write(e.ctx, fc, c.ID, collections.WriteParams{Items: items(map[string]any{"partner_id": "x", "company_name": "y"})}); !errors.Is(err, collections.ErrForbidden) {
		t.Fatalf("curator wrote in an admins-only collection: %v", err)
	}
	fa = e.actor(t, "fa@x.de")
	if _, err := e.store.Write(e.ctx, fa, c.ID, collections.WriteParams{Items: items(map[string]any{"partner_id": "x", "company_name": "y"})}); err != nil {
		t.Fatalf("admin: %v", err)
	}
	// Admins can open writing to authors.
	open := false
	if _, err := e.store.Update(e.ctx, fa, c.ID, collections.UpdateParams{AdminsOnly: &open}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.Write(e.ctx, e.actor(t, "fc@x.de"), c.ID, collections.WriteParams{Items: items(map[string]any{"partner_id": "z", "company_name": "y"})}); err != nil {
		t.Fatalf("curator after opening: %v", err)
	}

	// A personal collection belongs to the owner alone, instance admins included.
	owner := e.actor(t, "owner@x.de")
	if owner.User.PersonalSpaceID == nil {
		t.Fatal("no personal space")
	}
	pc, err := e.store.Create(e.ctx, owner, collections.CreateParams{ParentID: *owner.User.PersonalSpaceID, Name: "My contacts", Slug: "ignored",
		Schema: collections.Schema{Fields: []collections.Field{{Name: "name", Type: collections.TypeText, Required: true}}}})
	if err != nil || !pc.Personal || !strings.HasPrefix(pc.Slug, "personal-c-") {
		t.Fatalf("personal: %+v %v", pc, err)
	}
	owner = e.actor(t, "owner@x.de")
	if owner.Roles.Role(pc.ID) != authz.Admin {
		t.Fatalf("owner role %v", owner.Roles.Role(pc.ID))
	}
	boss := e.actor(t, "boss@x.de")
	if boss.Roles.Role(pc.ID) != authz.None {
		t.Fatal("instance admin has a role in a personal collection")
	}
	if _, err := e.store.Get(e.ctx, boss, pc.ID); !errors.Is(err, collections.ErrNotFound) {
		t.Fatalf("instance admin reads a personal collection: %v", err)
	}
	if boss.Roles.Role(c.ID) != authz.Admin {
		t.Fatal("instance admin is no admin of a team collection")
	}
	// Archiving: hidden from readers, back for those who manage it.
	if _, err := e.store.SetArchived(e.ctx, owner, pc.ID, true); err != nil {
		t.Fatal(err)
	}
	owner = e.actor(t, "owner@x.de")
	if vis, _ := e.store.Visible(e.ctx, owner, false); len(vis) != 0 {
		t.Fatalf("archived collection listed: %d", len(vis))
	}
	if vis, _ := e.store.Visible(e.ctx, owner, true); len(vis) != 1 {
		t.Fatalf("archived collection not listed for its manager: %d", len(vis))
	}
	if _, err := e.store.SetArchived(e.ctx, owner, pc.ID, false); err != nil {
		t.Fatal(err)
	}

	// Limits per space.
	one := int64(1)
	two := int64(2)
	if _, _, err := e.quota.Set(e.ctx, quota.Space, finance.ID, quota.Patch{Collections: &one, Objects: &two}, uuid.Nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.Create(e.ctx, fa, collections.CreateParams{ParentID: finance.ID, Name: "Second", Schema: partners()}); !errors.Is(err, collections.ErrQuota) {
		t.Fatalf("collection quota: %v", err)
	}
	if _, err := e.store.Write(e.ctx, fa, c.ID, collections.WriteParams{Items: items(map[string]any{"partner_id": "q", "company_name": "y"})}); !errors.Is(err, collections.ErrQuota) {
		t.Fatalf("record quota: %v", err)
	}
	// Deleting the collection removes the records.
	n, err := e.store.Delete(e.ctx, fa, c.ID)
	if err != nil || n != 2 {
		t.Fatalf("delete: %d %v", n, err)
	}
	if _, err := e.store.Get(e.ctx, e.actor(t, "fa@x.de"), c.ID); !errors.Is(err, collections.ErrNotFound) {
		t.Fatal("deleted collection still there")
	}
}

func TestSchemaChangesMigrationAndUndo(t *testing.T) {
	e := setup(t, collections.Options{UndoDays: 7})
	sp := e.team(t, "ops", false, map[string]authz.Role{"admin@x.de": authz.Admin})
	a := e.actor(t, "admin@x.de")
	sc := collections.Schema{Fields: []collections.Field{
		{Name: "asset", Type: collections.TypeText, Required: true},
		{Name: "price", Type: collections.TypeText},
		{Name: "state", Type: collections.TypeText},
	}}
	c, err := e.store.Create(e.ctx, a, collections.CreateParams{ParentID: sp.ID, Name: "Inventory", Schema: sc})
	if err != nil {
		t.Fatal(err)
	}
	a = e.actor(t, "admin@x.de")
	if _, err := e.store.Write(e.ctx, a, c.ID, collections.WriteParams{Lenient: true, Items: items(
		map[string]any{"asset": "Laptop 1", "price": "1.200,50", "state": "Aktiv", "Standort": "Berlin"},
		map[string]any{"asset": "Laptop 2", "price": "unknown", "state": "Defekt", "Standort": "Köln"},
		map[string]any{"asset": "Laptop 3", "price": "800", "state": "aktiv"},
	)}); err != nil {
		t.Fatal(err)
	}
	// Widening: a new optional field applies at once.
	wide := sc
	wide.Fields = append(append([]collections.Field{}, sc.Fields...), collections.Field{Name: "note", Type: collections.TypeText})
	rep, err := e.store.ChangeSchema(e.ctx, a, c.ID, collections.Change{Schema: wide}, 1, false)
	if err != nil || !rep.Applied || !rep.Widening || rep.Version != 2 {
		t.Fatalf("widening: %+v %v", rep, err)
	}
	if _, err := e.store.ChangeSchema(e.ctx, a, c.ID, collections.Change{Schema: wide}, 1, false); !errors.Is(err, collections.ErrConflict) {
		t.Fatalf("outdated version accepted: %v", err)
	}
	// Restructuring: price becomes a number, state a choice with a value map, location comes from extra,
	// asset_id becomes the key.
	next := collections.Schema{Fields: []collections.Field{
		{Name: "asset", Type: collections.TypeText, Required: true, Normalize: []string{collections.NormCase}},
		{Name: "price", Type: collections.TypeNumber, DecimalComma: true},
		{Name: "state", Type: collections.TypeChoice, Choices: []string{"active", "broken"}, Required: true},
		{Name: "location", Type: collections.TypeText},
		{Name: "note", Type: collections.TypeText},
	}, Key: []string{"asset"}}
	ch := collections.Change{Schema: next,
		ValueMaps: map[string]map[string]any{"state": {"Aktiv": "active", "aktiv": "active", "Defekt": "broken"}},
		FromExtra: map[string]string{"location": "Standort"}}
	rep, err = e.store.ChangeSchema(e.ctx, a, c.ID, ch, 2, true)
	if err != nil || rep.Applied || rep.Widening || rep.BlockingCount != 0 || rep.Objects != 3 {
		t.Fatalf("dry run: %+v %v", rep, err)
	}
	if rep.ToExtra["price"] != 1 || rep.FromExtra["location"] != 2 {
		t.Fatalf("dry run counts: %+v", rep)
	}
	// A required field without values blocks the change.
	blocked := next
	blocked.Fields = append(append([]collections.Field{}, next.Fields...), collections.Field{Name: "owner", Type: collections.TypeText, Required: true})
	rep, err = e.store.ChangeSchema(e.ctx, a, c.ID, collections.Change{Schema: blocked, ValueMaps: ch.ValueMaps, FromExtra: ch.FromExtra}, 2, false)
	if err != nil || rep.Applied || rep.BlockingCount != 3 {
		t.Fatalf("blocked change: %+v %v", rep, err)
	}
	rep, err = e.store.ChangeSchema(e.ctx, a, c.ID, ch, 2, false)
	if err != nil || !rep.Applied || rep.Version != 3 || rep.UndoUntil == "" {
		t.Fatalf("migration: %+v %v", rep, err)
	}
	q, err := e.store.Query(e.ctx, a, c.ID, collections.Query{Filter: map[string]any{"state": map[string]any{"eq": "active"}}, Sort: []collections.SortKey{{Field: "price"}}, Extra: true})
	if err != nil || len(q.Objects) != 2 {
		t.Fatalf("after migration: %+v %v", q, err)
	}
	if q.Objects[0].Data["price"] != collections.Number("800") || q.Objects[1].Data["price"] != collections.Number("1200.5") || q.Objects[1].Data["location"] != "Berlin" {
		t.Fatalf("migrated values: %+v", q.Objects)
	}
	got, err := e.store.GetObjects(e.ctx, a, c.ID, nil, []map[string]any{{"asset": "LAPTOP 2"}})
	if err != nil || len(got) != 1 || got[0].Extra["price"].Value != "unknown" {
		t.Fatalf("get by key: %+v %v", got, err)
	}
	// Undo restores the records and the old schema.
	rep, err = e.store.Undo(e.ctx, a, c.ID)
	if err != nil || !rep.Applied || rep.Version != 4 {
		t.Fatalf("undo: %+v %v", rep, err)
	}
	cur, _ := e.store.Get(e.ctx, a, c.ID)
	if f, _ := cur.Schema.Field("price"); f.Type != collections.TypeText || len(cur.Schema.Key) != 0 {
		t.Fatalf("schema after undo: %+v", cur.Schema)
	}
	q, _ = e.store.Query(e.ctx, a, c.ID, collections.Query{Filter: map[string]any{"price": map[string]any{"eq": "1.200,50"}}, Extra: true})
	if len(q.Objects) != 1 || q.Objects[0].Extra["Standort"].Value != "Berlin" {
		t.Fatalf("records after undo: %+v", q.Objects)
	}
	if _, err := e.store.Undo(e.ctx, a, c.ID); err == nil {
		t.Fatal("second undo accepted")
	}
}

func TestImportFromChatAndUpload(t *testing.T) {
	e := setup(t, collections.Options{})
	sp := e.team(t, "sales", false, map[string]authz.Role{"rep@x.de": authz.Author})
	boss := e.actor(t, "boss@x.de")
	c, err := e.store.Create(e.ctx, boss, collections.CreateParams{ParentID: sp.ID, Name: "Partners", Schema: partners()})
	if err != nil {
		t.Fatal(err)
	}
	rep := e.actor(t, "rep@x.de")
	im, err := e.store.StartImport(e.ctx, rep, c.ID, "", false)
	if err != nil || im.Mode != collections.ModeUpsert {
		t.Fatalf("start: %+v %v", im, err)
	}
	part1 := "Partner ID;Firma;Country;Status;Annual revenue;Contract end;Branche\n" +
		"P-1;Alpha GmbH;DE;Active;1.234,50;31.12.2026;Retail\n" +
		"P-2;Beta AG;DE;active;99,90;;Retail\n"
	part2 := "Partner ID;Firma;Country;Status;Annual revenue;Contract end;Branche\n" +
		"P-3;Gamma SA;FR;unknown;10;01.01.2027;Finance\n" +
		"p 1;Alpha duplicate;DE;active;1;;Retail\n" +
		";;;;;;\n"
	if _, err := e.store.AddPart(e.ctx, rep, im.ID, part1); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.AddPart(e.ctx, rep, im.ID, "Other;Header\nx;y\n"); err == nil {
		t.Fatal("part with another header accepted")
	}
	im, err = e.store.AddPart(e.ctx, rep, im.ID, part2)
	if err != nil || im.Rows != 4 {
		t.Fatalf("parts: %+v %v", im, err)
	}
	if _, err := e.store.CheckImport(e.ctx, e.actor(t, "boss@x.de"), im.ID, collections.ImportOptions{}); !errors.Is(err, collections.ErrNotFound) {
		t.Fatalf("someone else's import: %v", err)
	}
	report, err := e.store.CheckImport(e.ctx, rep, im.ID, collections.ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// P-1 appears twice (p 1), so both are refused; P-3 parks its status; Branche goes to extra.
	if report.Committed || report.Result.Created != 2 || report.Result.Refused != 2 || report.Result.Parked < 3 {
		t.Fatalf("check: %+v", report.Result)
	}
	if len(report.Proposals) != 1 || report.Proposals[0].Name != "branche" || report.Proposals[0].Type != collections.TypeChoice {
		t.Fatalf("proposals: %+v", report.Proposals)
	}
	report, err = e.store.CommitImport(e.ctx, rep, im.ID, collections.ImportOptions{})
	if err != nil || report.Committed {
		t.Fatalf("commit without accepting skipped rows: %+v %v", report, err)
	}
	report, err = e.store.CommitImport(e.ctx, rep, im.ID, collections.ImportOptions{AcceptSkipped: true})
	if err != nil || !report.Committed || report.Result.Created != 2 {
		t.Fatalf("commit: %+v %v", report, err)
	}
	if _, err := e.store.CheckImport(e.ctx, rep, im.ID, collections.ImportOptions{}); !errors.Is(err, collections.ErrNotFound) {
		t.Fatal("import still there after the commit")
	}
	q, _ := e.store.Query(e.ctx, rep, c.ID, collections.Query{Filter: map[string]any{"annual_revenue": map[string]any{"eq": "99.9"}}, Extra: true})
	if len(q.Objects) != 1 || q.Objects[0].Data["status"] != "active" || q.Objects[0].Extra["Branche"].Value != "Retail" {
		t.Fatalf("imported: %+v", q.Objects)
	}
	q, _ = e.store.Query(e.ctx, rep, c.ID, collections.Query{Filter: map[string]any{"partner_id": map[string]any{"eq": "P-3"}}, Extra: true})
	if len(q.Objects) != 1 || q.Objects[0].Data["contract_end"] != "2027-01-01" || q.Objects[0].Extra["status"].Value != "unknown" {
		t.Fatalf("imported with a parked value: %+v", q.Objects)
	}
	q, _ = e.store.Query(e.ctx, rep, c.ID, collections.Query{Filter: map[string]any{"partner_id": map[string]any{"eq": "P-1"}}, Count: true})
	if *q.Total != 0 {
		t.Fatal("a key that appears twice in the file was imported")
	}

	// The upload link works once.
	up, err := e.store.StartImport(e.ctx, rep, c.ID, collections.ModeUpsert, true)
	if err != nil || up.UploadToken == "" {
		t.Fatalf("upload start: %+v %v", up, err)
	}
	csv := "partner_id,company_name,country\nP-2,Beta AG renamed,AT\nP-9,Neu GmbH,CH\n"
	if _, err := e.store.Upload(e.ctx, up.UploadToken, strings.NewReader(csv)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.Upload(e.ctx, up.UploadToken, strings.NewReader(csv)); !errors.Is(err, collections.ErrUploadGone) {
		t.Fatalf("second upload: %v", err)
	}
	report, err = e.store.CommitImport(e.ctx, rep, up.ID, collections.ImportOptions{})
	if err != nil || !report.Committed || report.Result.Created != 1 || report.Result.Updated != 1 {
		t.Fatalf("upload commit: %+v %v", report, err)
	}
	if n, err := e.store.PurgeImports(e.ctx); err != nil || n != 0 {
		t.Fatalf("purge: %d %v", n, err)
	}
}

// A collection with rights of its own: an edition gives it members and can close it to the members of its
// space (here the entries are written directly). The computed role decides who reads, writes and manages it,
// also when it is archived. A personal space handed to a successor takes its collections along.
func TestRightsOfTheirOwnArchiveAndMerge(t *testing.T) {
	e := setup(t, collections.Options{})
	hr := e.team(t, "hr", false, map[string]authz.Role{"lead@x.de": authz.Admin, "staff@x.de": authz.Reader})
	lead := e.actor(t, "lead@x.de")
	nameOnly := collections.Schema{Fields: []collections.Field{{Name: "name", Type: collections.TypeText, Required: true}}}
	c, err := e.store.Create(e.ctx, lead, collections.CreateParams{ParentID: hr.ID, Name: "Salaries", Schema: nameOnly})
	if err != nil {
		t.Fatal(err)
	}
	set := func(email string, role authz.Role) {
		t.Helper()
		u := e.user(t, email)
		if err := e.spaces.SetMember(e.ctx, c.ID, spaces.PrincipalUser, u.ID, role, u.ID); err != nil {
			t.Fatal(err)
		}
	}
	set("staff@x.de", authz.Author)
	set("keeper@x.de", authz.Admin)

	// An entry of its own counts instead of the role from the space.
	staff := e.actor(t, "staff@x.de")
	if staff.Roles.Role(c.ID) != authz.Author || staff.Roles.Role(hr.ID) != authz.Reader {
		t.Fatalf("staff: %v in the collection, %v in the space", staff.Roles.Role(c.ID), staff.Roles.Role(hr.ID))
	}
	if _, err := e.store.Write(e.ctx, staff, c.ID, collections.WriteParams{Items: items(map[string]any{"name": "A"})}); err != nil {
		t.Fatalf("author by an entry of the collection: %v", err)
	}

	// Closed to the space: its admins neither read nor manage it; the collection's own admin does.
	if _, err := e.pool.Exec(e.ctx, `UPDATE spaces SET inherit_members = false WHERE id = $1`, c.ID); err != nil {
		t.Fatal(err)
	}
	e.checker.InvalidateAll()
	lead = e.actor(t, "lead@x.de")
	if _, err := e.store.Get(e.ctx, lead, c.ID); !errors.Is(err, collections.ErrNotFound) {
		t.Fatalf("the admin of the space reads a closed collection: %v", err)
	}
	if _, err := e.store.SetArchived(e.ctx, lead, c.ID, true); err == nil {
		t.Fatal("the admin of the space archived a closed collection")
	}
	keeper := e.actor(t, "keeper@x.de")
	got, err := e.store.Get(e.ctx, keeper, c.ID)
	if err != nil || got.Inherits || !collections.CanManage(keeper, got) {
		t.Fatalf("own admin: %+v %v", got, err)
	}

	// Archived, it keeps its admins: the keeper restores it, the others lose it.
	if _, err := e.store.SetArchived(e.ctx, keeper, c.ID, true); err != nil {
		t.Fatal(err)
	}
	keeper = e.actor(t, "keeper@x.de")
	if vis, _ := e.store.Visible(e.ctx, keeper, true); len(vis) != 1 {
		t.Fatalf("the own admin does not see the archived collection: %d", len(vis))
	}
	for _, email := range []string{"lead@x.de", "staff@x.de"} {
		if vis, _ := e.store.Visible(e.ctx, e.actor(t, email), true); len(vis) != 0 {
			t.Fatalf("%s sees the archived collection", email)
		}
	}
	if _, err := e.store.SetArchived(e.ctx, keeper, c.ID, false); err != nil {
		t.Fatalf("restore by the own admin: %v", err)
	}

	// Open again and archived: the admins of the space restore it, as before.
	if _, err := e.pool.Exec(e.ctx, `UPDATE spaces SET inherit_members = true WHERE id = $1`, c.ID); err != nil {
		t.Fatal(err)
	}
	e.checker.InvalidateAll()
	if _, err := e.store.SetArchived(e.ctx, e.actor(t, "lead@x.de"), c.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.SetArchived(e.ctx, e.actor(t, "lead@x.de"), c.ID, false); err != nil {
		t.Fatalf("restore by the admin of the space: %v", err)
	}

	// Merging a personal space moves its collections into the receiver's, within the receiver's limits.
	anna := e.actor(t, "anna@x.de")
	pc, err := e.store.Create(e.ctx, anna, collections.CreateParams{ParentID: *anna.User.PersonalSpaceID, Name: "Contacts", Schema: nameOnly})
	if err != nil {
		t.Fatal(err)
	}
	anna = e.actor(t, "anna@x.de")
	if _, err := e.store.Write(e.ctx, anna, pc.ID, collections.WriteParams{Items: items(map[string]any{"name": "Max"})}); err != nil {
		t.Fatal(err)
	}
	ben := e.actor(t, "ben@x.de")
	if _, err := e.store.Create(e.ctx, ben, collections.CreateParams{ParentID: *ben.User.PersonalSpaceID, Name: "Own", Schema: nameOnly}); err != nil {
		t.Fatal(err)
	}
	one, inherit := int64(1), int64(-1)
	if _, _, err := e.quota.Set(e.ctx, quota.User, ben.User.ID, quota.Patch{Collections: &one}, uuid.Nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.docs.MergePersonal(e.ctx, *anna.User.PersonalSpaceID, ben.User, ben.User.ID); !errors.Is(err, docs.ErrQuota) {
		t.Fatalf("merge beyond the receiver's collection limit: %v", err)
	}
	if got, err := e.store.Get(e.ctx, e.actor(t, "anna@x.de"), pc.ID); err != nil || got.Parent.ID != *anna.User.PersonalSpaceID {
		t.Fatalf("a refused merge moved the collection: %+v %v", got, err)
	}
	if _, _, err := e.quota.Set(e.ctx, quota.User, ben.User.ID, quota.Patch{Collections: &inherit}, uuid.Nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.docs.MergePersonal(e.ctx, *anna.User.PersonalSpaceID, ben.User, ben.User.ID); err != nil {
		t.Fatal(err)
	}
	ben = e.actor(t, "ben@x.de")
	got, err = e.store.Get(e.ctx, ben, pc.ID)
	if err != nil || got.Parent.ID != *ben.User.PersonalSpaceID || !got.Personal {
		t.Fatalf("the receiver does not own the collection: %+v %v", got, err)
	}
	if res, err := e.store.Query(e.ctx, ben, pc.ID, collections.Query{Count: true}); err != nil || res.Total == nil || *res.Total != 1 {
		t.Fatalf("records after the merge: %+v %v", res, err)
	}
	if _, err := e.store.Get(e.ctx, e.actor(t, "anna@x.de"), pc.ID); !errors.Is(err, collections.ErrNotFound) {
		t.Fatalf("the former owner still reads the collection: %v", err)
	}
}
