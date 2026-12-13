package notify_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/docs"
	"github.com/behringer24/atrium-tablinum/internal/notify"
	"github.com/behringer24/atrium-tablinum/internal/spaces"
)

// A review date that has come is announced once for each date: to the responsible person, or to the
// curators and admins of the space when nobody is named.
func TestReviewDateThatHasComeIsToldOncePerDate(t *testing.T) {
	f := newFlow(t)
	sp, err := f.spaces.CreateTeam(f.ctx, spaces.CreateParams{Slug: "ops", Name: "Operations", DefaultRole: authz.Reader})
	if err != nil {
		t.Fatal(err)
	}
	f.actor("boss@x.de")
	curator := f.member(sp, f.actor("cora@x.de"), authz.Curator)
	f.member(sp, f.actor("adam@x.de"), authz.Admin)
	author := f.member(sp, f.actor("anna@x.de"), authz.Author)
	f.choose("auto", true, "", "review_due")
	f.choose("mail", true, "", "review_due")

	store := func(title string, owner *uuid.UUID) uuid.UUID {
		res, err := f.docs.Store(f.ctx, curator, docs.StoreParams{SpaceID: sp.ID, Title: title, Content: "text " + title, Force: true, OwnerID: owner})
		if err != nil || res.Document == nil || res.Document.Status != "approved" {
			t.Fatalf("Store: %v %+v", err, res)
		}
		return res.Document.ID
	}
	owned := store("Owned entry", &author.User.ID)
	unowned := store("Unowned entry", nil)
	future := store("Not yet due", nil)
	due := func(id uuid.UUID, interval string) {
		if _, err := f.pool.Exec(f.ctx, `UPDATE documents SET review_due_at = now() + $2::interval WHERE id = $1`, id, interval); err != nil {
			t.Fatal(err)
		}
	}
	due(owned, "-2 days")
	due(unowned, "-1 day")
	due(future, "30 days")

	f.run()
	mails := f.mailTo()
	if len(mails) != 3 || mails["anna@x.de"] == "" || mails["cora@x.de"] == "" || mails["adam@x.de"] == "" {
		t.Fatalf("the owner is told of theirs, the curator and the admin of the unowned one, the instance admin of none: %v", keys(mails))
	}
	if !strings.Contains(mails["anna@x.de"], "Owned entry") || strings.Contains(mails["anna@x.de"], "Unowned entry") {
		t.Errorf("the owner is told of their entry only: %s", mails["anna@x.de"])
	}
	for _, who := range []string{"cora@x.de", "adam@x.de"} {
		m := mails[who]
		if !strings.Contains(m, "Unowned entry") || strings.Contains(m, "Owned entry\r\n") || strings.Contains(m, "Not yet due") || !strings.Contains(m, "reached the review date") {
			t.Errorf("%s is told of the unowned entry: %s", who, m)
		}
	}
	if len(f.hooks) != 1 || f.hooks[0]["type"] != "review_due" || f.hooks[0]["count"] != float64(2) {
		t.Errorf("the web hook points to what is due and names no title: %v", f.hooks)
	}

	// A second run announces nothing again.
	f.mails, f.hooks = nil, nil
	f.run()
	if len(f.mails) != 0 || len(f.hooks) != 0 {
		t.Fatalf("each date is announced once: %d mails, %d hooks", len(f.mails), len(f.hooks))
	}

	// A new date that has come is announced again; an entry that is due in the future is not.
	due(owned, "-1 hour")
	f.run()
	if m := f.mailTo(); len(m) != 1 || m["anna@x.de"] == "" {
		t.Fatalf("a new review date is announced: %v", keys(m))
	}

	// A responsible person who has left leaves the notice to the curators.
	f.mails = nil
	if _, err := f.pool.Exec(f.ctx, `UPDATE users SET status = 'disabled' WHERE email = 'anna@x.de'`); err != nil {
		t.Fatal(err)
	}
	due(owned, "-3 hours")
	f.run()
	if m := f.mailTo(); m["anna@x.de"] != "" || m["cora@x.de"] == "" {
		t.Fatalf("without an active owner the curators are told: %v", keys(m))
	}
}

// What a person switched off for the kind is respected.
func TestReviewNoticeCanBeSwitchedOffByThePerson(t *testing.T) {
	f := newFlow(t)
	sp, err := f.spaces.CreateTeam(f.ctx, spaces.CreateParams{Slug: "ops", Name: "Operations", DefaultRole: authz.Reader})
	if err != nil {
		t.Fatal(err)
	}
	f.actor("boss@x.de")
	cora := f.member(sp, f.actor("cora@x.de"), authz.Admin)
	f.choose("mail", true, "", "review_due")
	res, err := f.docs.Store(f.ctx, cora, docs.StoreParams{SpaceID: sp.ID, Title: "Old", Content: "text", Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE documents SET review_due_at = now() - interval '1 day' WHERE id = $1`, res.Document.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.SetChoice(f.ctx, cora.User.ID, notify.Choice{Kind: "review_due"}); err != nil {
		t.Fatal(err)
	}
	f.run()
	// The only admin of the space switched the notice off, so it counts as a space without an admin of its own
	// and the instance admin is told, as for a waiting draft.
	if m := f.mailTo(); m["cora@x.de"] != "" || m["boss@x.de"] == "" {
		t.Fatalf("a person who switched review notices off is not told: %v", keys(m))
	}
}
