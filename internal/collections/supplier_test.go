package collections_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/collections"
	"github.com/behringer24/atrium-tablinum/internal/docs"
	"github.com/behringer24/atrium-tablinum/internal/spaces"
)

// serviceActor makes a service account with the given role in the space and returns it as an actor.
func (e *env) serviceActor(t *testing.T, name string, sp spaces.Space, role authz.Role) docs.Actor {
	t.Helper()
	var id uuid.UUID
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO users (email, idp, idp_subject, kind) VALUES ($1, 'service', $2, 'service') RETURNING id`,
		name+"@service.invalid", name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := e.spaces.SetMember(e.ctx, sp.ID, spaces.PrincipalUser, id, role, id); err != nil {
		t.Fatal(err)
	}
	return e.refresh(t, id)
}

func (e *env) refresh(t *testing.T, id uuid.UUID) docs.Actor {
	t.Helper()
	u, err := e.users.Get(e.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	e.checker.InvalidateAll()
	roles, err := e.checker.EffectiveRoles(e.ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	return docs.Actor{User: u, Roles: roles, Client: "test"}
}

// A supplied collection is written by its supplier alone, admins included; the schema stays with those who
// manage it, and detaching the supplier gives the records back to the people.
func TestSuppliedCollection(t *testing.T) {
	e := setup(t, collections.Options{})
	sp := e.team(t, "sales", true, map[string]authz.Role{"lead@x.de": authz.Admin, "rep@x.de": authz.Author})
	lead := e.actor(t, "lead@x.de")
	c, err := e.store.Create(e.ctx, lead, collections.CreateParams{ParentID: sp.ID, Name: "Partners", Schema: partners()})
	if err != nil {
		t.Fatal(err)
	}
	if !c.AdminsOnly {
		t.Fatal("a collection in a space with approval is written by admins by default")
	}
	feed := e.serviceActor(t, "feed", sp, authz.Author)
	other := e.serviceActor(t, "other", sp, authz.Author)
	lead, rep := e.actor(t, "lead@x.de"), e.actor(t, "rep@x.de")
	row := items(map[string]any{"partner_id": "P-1", "company_name": "Alpha"})

	// Only those who manage the collection name a supplier, and only a service account.
	if _, err := e.store.SetSupplier(e.ctx, rep, c.ID, &feed.User.ID); !errors.Is(err, collections.ErrForbidden) {
		t.Fatalf("an author named a supplier: %v", err)
	}
	if _, err := e.store.SetSupplier(e.ctx, lead, c.ID, &rep.User.ID); !errors.Is(err, collections.ErrInvalid) {
		t.Fatalf("a person was named supplier: %v", err)
	}
	c, err = e.store.SetSupplier(e.ctx, lead, c.ID, &feed.User.ID)
	if err != nil || !c.Supplied() || c.SupplierEmail != "feed@service.invalid" {
		t.Fatalf("supplier: %+v %v", c, err)
	}

	// The supplier writes although the collection is admins_only; nobody else does, the admin included.
	if res, err := e.store.Write(e.ctx, feed, c.ID, collections.WriteParams{Items: row}); err != nil || res.Created != 1 {
		t.Fatalf("supplier wrote: %+v %v", res, err)
	}
	for name, a := range map[string]docs.Actor{"admin": lead, "author": rep, "another service account": other} {
		_, err := e.store.Write(e.ctx, a, c.ID, collections.WriteParams{Items: items(map[string]any{"partner_id": "P-2", "company_name": "Beta"})})
		if !errors.Is(err, collections.ErrForbidden) || !strings.Contains(err.Error(), "change them at the source") {
			t.Fatalf("%s wrote into a supplied collection: %v", name, err)
		}
		if _, err := e.store.StartImport(e.ctx, a, c.ID, "", false); !errors.Is(err, collections.ErrForbidden) {
			t.Fatalf("%s started an import: %v", name, err)
		}
	}
	// A supplier without the role of an author does not write either.
	if err := e.spaces.SetMember(e.ctx, sp.ID, spaces.PrincipalUser, feed.User.ID, authz.Reader, lead.User.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.Write(e.ctx, e.refresh(t, feed.User.ID), c.ID, collections.WriteParams{Items: row}); !errors.Is(err, collections.ErrForbidden) {
		t.Fatalf("a supplier with the role of a reader wrote: %v", err)
	}
	if err := e.spaces.SetMember(e.ctx, sp.ID, spaces.PrincipalUser, feed.User.ID, authz.Author, lead.User.ID); err != nil {
		t.Fatal(err)
	}
	feed = e.refresh(t, feed.User.ID)

	// Source and date: the supplier sets them, nobody else while it supplies.
	asOf := time.Date(2026, 12, 20, 6, 0, 0, 0, time.UTC)
	src := "CRM export, nightly"
	if _, err := e.store.SetSource(e.ctx, lead, c.ID, collections.SourceParams{Source: &src}); !errors.Is(err, collections.ErrForbidden) {
		t.Fatalf("an admin set the source of a supplied collection: %v", err)
	}
	if c, err = e.store.SetSource(e.ctx, feed, c.ID, collections.SourceParams{Source: &src, AsOf: &asOf}); err != nil || c.Source != src || !c.AsOf.Equal(asOf) {
		t.Fatalf("source: %+v %v", c, err)
	}
	future := time.Now().Add(48 * time.Hour)
	if _, err := e.store.SetSource(e.ctx, feed, c.ID, collections.SourceParams{AsOf: &future}); !errors.Is(err, collections.ErrInvalid) {
		t.Fatalf("as_of in the future: %v", err)
	}
	if got, _ := e.store.Get(e.ctx, rep, c.ID); got.Source != src || got.AsOf == nil || !got.AsOf.Equal(asOf) || got.SupplierEmail != "feed@service.invalid" {
		t.Fatalf("read back: %+v", got)
	}

	// The schema stays with the admin.
	sc := partners()
	sc.Fields = append(sc.Fields, collections.Field{Name: "segment", Type: collections.TypeText})
	if rep, err := e.store.ChangeSchema(e.ctx, lead, c.ID, collections.Change{Schema: sc}, c.Version, false); err != nil || !rep.Applied {
		t.Fatalf("schema change by the admin: %+v %v", rep, err)
	}

	// Detaching gives the records back to the admins (admins_only); the source stays and is theirs now.
	if _, err := e.store.SetSupplier(e.ctx, rep, c.ID, nil); !errors.Is(err, collections.ErrForbidden) {
		t.Fatalf("an author detached the supplier: %v", err)
	}
	if c, err = e.store.SetSupplier(e.ctx, lead, c.ID, nil); err != nil || c.Supplied() {
		t.Fatalf("detach: %+v %v", c, err)
	}
	if _, err := e.store.Write(e.ctx, feed, c.ID, collections.WriteParams{Items: row}); !errors.Is(err, collections.ErrForbidden) {
		t.Fatalf("the former supplier wrote: %v", err)
	}
	if res, err := e.store.Write(e.ctx, lead, c.ID, collections.WriteParams{Items: items(map[string]any{"partner_id": "P-2", "company_name": "Beta"})}); err != nil || res.Created != 1 {
		t.Fatalf("the admin wrote after detaching: %+v %v", res, err)
	}
	empty := ""
	if c, err = e.store.SetSource(e.ctx, lead, c.ID, collections.SourceParams{Source: &empty, ClearAsOf: true}); err != nil || c.Source != "" || c.AsOf != nil {
		t.Fatalf("clear source: %+v %v", c, err)
	}

	// Every change of the supplier is in the audit log.
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM audit_log WHERE action IN ('collection_supplier', 'collection_supplier_detach', 'collection_source')`).Scan(&n); err != nil || n != 4 {
		t.Fatalf("audit events %d %v", n, err)
	}
	// A deleted service account leaves the collection unsupplied.
	if _, err := e.store.SetSupplier(e.ctx, lead, c.ID, &other.User.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, `DELETE FROM space_members WHERE principal_id = $1 OR created_by = $1`, other.User.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, `DELETE FROM users WHERE id = $1`, other.User.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := e.store.Get(e.ctx, lead, c.ID); err != nil || got.Supplied() {
		t.Fatalf("after the account was deleted: %+v %v", got, err)
	}
}
