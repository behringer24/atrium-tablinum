package notify_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/notify"
	"github.com/behringer24/atrium-tablinum/internal/spaces"
)

// A failed task in the background is told to the instance admins, where the edition has such tasks.
func TestTaskFailedIsToldToInstanceAdmins(t *testing.T) {
	f := newFlow(t)
	f.actor("boss@x.de")
	f.actor("anna@x.de")
	ev := func(detail string) notify.Event {
		return notify.Event{Kind: notify.TaskFailed, SubjectKind: "task", Detail: detail}
	}
	events := []string{"task_failed"}
	yes := true
	if _, _, err := f.svc.SetSetting(f.ctx, "mail", notify.Patch{Enabled: &yes, Events: &events}, uuid.New()); err == nil {
		t.Fatal("an event that cannot happen in this edition was chosen")
	}
	if len(f.svc.Kinds()) != len(notify.Kinds) {
		t.Fatal("the event is listed although the edition has no such tasks")
	}
	// Nobody chose the event: a process beside the server leaves nothing behind.
	if told, err := notify.EmitWanted(f.ctx, f.pool, ev("sales failed")); err != nil || told {
		t.Fatal(err)
	}
	var n int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM notification_events`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d events nobody wants: %v", n, err)
	}

	f.mu.Lock()
	f.tasks = true
	f.mu.Unlock()
	f.choose("mail", true, "", "task_failed")
	f.choose("auto", true, "", "task_failed")
	for detail, want := range map[string]string{
		"sales failed: its worker stopped": "The background task sales failed: its worker stopped.",
		"sales held: too much":             "The background task sales is held and waits for a decision: too much.",
		"sales failed":                     "The background task sales failed.",
		"sales ok":                         "The background task sales works again.",
	} {
		f.mails, f.hooks = nil, nil
		if told, err := notify.EmitWanted(f.ctx, f.pool, ev(detail)); err != nil || !told {
			t.Fatal(err)
		}
		f.run()
		if len(f.mails) != 1 || f.mails[0].to != "boss@x.de" || !strings.Contains(strings.Join(strings.Fields(decoded(t, f.mails[0].body)), " "), want) {
			t.Fatalf("%s: %d mails %v", detail, len(f.mails), f.mails)
		}
		if len(f.hooks) != 1 || !strings.Contains(strings.ToLower(toText(f.hooks[0])), strings.ToLower(want)) {
			t.Fatalf("%s: web hook %v", detail, f.hooks)
		}
	}
}

// A task that names the space it works for is told to the admins of that space too, not to its other members.
func TestTaskFailedIsToldToTheAdminsOfItsSpace(t *testing.T) {
	f := newFlow(t)
	f.actor("boss@x.de")
	team := func(slug string) spaces.Space {
		sp, err := f.spaces.CreateTeam(f.ctx, spaces.CreateParams{Slug: slug, Name: slug})
		if err != nil {
			t.Fatal(err)
		}
		return sp
	}
	sp := team("sales")
	f.member(sp, f.actor("lead@x.de"), authz.Admin)
	f.member(sp, f.actor("cora@x.de"), authz.Curator)
	f.member(team("hr"), f.actor("mia@x.de"), authz.Admin)
	f.mu.Lock()
	f.tasks = true
	f.mu.Unlock()
	f.choose("mail", true, "", "task_failed")
	if told, err := notify.EmitWanted(f.ctx, f.pool, notify.Event{Kind: notify.TaskFailed, SpaceID: &sp.ID, SubjectKind: "task", Detail: "orders failed"}); err != nil || !told {
		t.Fatal(told, err)
	}
	f.run()
	var to []string
	for _, m := range f.mails {
		to = append(to, m.to)
	}
	slices.Sort(to)
	if !slices.Equal(to, []string{"boss@x.de", "lead@x.de"}) {
		t.Fatalf("told: %v", to)
	}
}

func toText(m map[string]any) string {
	b, _ := json.Marshal(m)
	return string(b)
}
