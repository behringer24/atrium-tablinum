package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/notify"
)

func TestAdminNotificationsIsOffUntilConfigured(t *testing.T) {
	e := setup(t, 0)
	e.team(t, "support", "Support", false, map[string]authz.Role{"author@x.de": authz.Author})
	boss := e.session(t, "boss@x.de")
	out := e.mustCall(t, boss, "admin_notifications", map[string]any{"action": "get"})
	if msg, _ := out["message"].(string); !strings.Contains(msg, "Notifications are off") || len(out["connections"].([]any)) != 0 {
		t.Errorf("off: %v", out)
	}
	if toolNames(t, e, e.session(t, "author@x.de"))["admin_notifications"] {
		t.Errorf("a regular user must not see admin_notifications")
	}
	// The tool is not even known to a regular user's session.
	res, err := e.session(t, "author@x.de").CallTool(e.ctx, &mcp.CallToolParams{Name: "admin_notifications", Arguments: map[string]any{"action": "get"}})
	if err == nil && !res.IsError {
		t.Errorf("a regular user must be refused")
	}
}

func TestAdminNotificationsChoosesAndTests(t *testing.T) {
	e := setup(t, 0)
	var mu sync.Mutex
	var posts []string
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		posts = append(posts, string(b))
		mu.Unlock()
	}))
	defer hook.Close()
	var mails []string
	e.srv.Notify = notify.New(e.srv.Pool, e.srv.Users, e.srv.Checker, e.srv.Spaces, notify.Options{
		Enabled: true, Instance: "Atrium", AllowPrivateNetworks: true, MaxWebhooks: 1, MaxMail: 1,
		Connections: []notify.Connection{
			{Name: "chat", Type: "slack", URL: hook.URL + "/services/SECRETPART"},
			{Name: "chat2", Type: "slack", URL: hook.URL + "/services/other"},
			{Name: "mail", Type: "smtp", Host: "mail.test", Port: 587, TLS: "starttls", From: "atrium@x.de"},
		},
		Mailer: func(_ context.Context, _ notify.Connection, to string, msg []byte) error {
			mails = append(mails, to)
			return nil
		},
	})
	boss := e.session(t, "boss@x.de")

	out := e.mustCall(t, boss, "admin_notifications", map[string]any{"action": "get"})
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), "SECRETPART") || strings.Contains(string(raw), hook.URL) {
		t.Fatalf("an address must never be shown: %s", raw)
	}
	conns := out["connections"].([]any)
	if len(conns) != 2 || conns[0].(map[string]any)["state"] != "off" {
		t.Errorf("connections: %v", conns)
	}
	if nu, _ := out["not_used"].([]any); len(nu) != 1 || nu[0] != "chat2" {
		t.Errorf("not_used: %v", out["not_used"])
	}
	if msg, _ := out["message"].(string); !strings.Contains(msg, "chat2") {
		t.Errorf("the message must say which connections are not used: %q", msg)
	}

	// Changing needs the user's confirmation, an event and a known connection.
	set := map[string]any{"action": "set", "connection": "chat", "events": []string{"draft_waiting", "health_changed"}, "enabled": true}
	if _, msg := e.call(t, boss, "admin_notifications", set); !strings.Contains(msg, "confirm") {
		t.Errorf("without confirm: %q", msg)
	}
	set["confirm"] = true
	set["events"] = []string{"everything"}
	if _, msg := e.call(t, boss, "admin_notifications", set); !strings.Contains(msg, "unknown event") {
		t.Errorf("unknown event: %q", msg)
	}
	set["events"] = []string{"draft_waiting", "health_changed"}
	set["connection"] = "chat2"
	if _, msg := e.call(t, boss, "admin_notifications", set); !strings.Contains(msg, "no such connection") {
		t.Errorf("a connection that is not used: %q", msg)
	}
	set["connection"] = "chat"
	out = e.mustCall(t, boss, "admin_notifications", set)
	first := out["connections"].([]any)[0].(map[string]any)
	if first["state"] != "on" || len(first["events"].([]any)) != 2 {
		t.Errorf("after set: %v", first)
	}
	var audited int
	if err := e.srv.Pool.QueryRow(e.ctx, `SELECT count(*) FROM audit_log WHERE action = 'admin_notifications_set'`).Scan(&audited); err != nil || audited != 1 {
		t.Errorf("the change must be audited once: %d %v", audited, err)
	}

	// A test needs confirmation too; a mail goes to the caller's own address.
	if _, msg := e.call(t, boss, "admin_notifications", map[string]any{"action": "test", "connection": "chat"}); !strings.Contains(msg, "confirm") {
		t.Errorf("test without confirm: %q", msg)
	}
	e.mustCall(t, boss, "admin_notifications", map[string]any{"action": "test", "connection": "chat", "confirm": true})
	e.mustCall(t, boss, "admin_notifications", map[string]any{"action": "test", "connection": "mail", "confirm": true})
	mu.Lock()
	defer mu.Unlock()
	if len(posts) != 1 || !strings.Contains(posts[0], "test notice") {
		t.Errorf("web hook posts: %v", posts)
	}
	if len(mails) != 1 || mails[0] != "boss@x.de" {
		t.Errorf("mails: %v", mails)
	}
}

func TestRightsToolsTellThePersonWhoseRoleChanged(t *testing.T) {
	e := setup(t, 0)
	e.team(t, "support", "Support", false, map[string]authz.Role{"sa@x.de": authz.Admin})
	var mu sync.Mutex
	got := map[string][]string{}
	e.srv.Notify = notify.New(e.srv.Pool, e.srv.Users, e.srv.Checker, e.srv.Spaces, notify.Options{
		Enabled: true, Instance: "Atrium", MaxMail: 1,
		Connections: []notify.Connection{{Name: "mail", Type: "smtp", Host: "mail.test", Port: 587, TLS: "starttls", From: "atrium@x.de"}},
		Mailer: func(_ context.Context, _ notify.Connection, to string, msg []byte) error {
			mu.Lock()
			defer mu.Unlock()
			got[to] = append(got[to], string(msg))
			return nil
		},
	})
	on, events := true, []string{"member_changed", "instance_admin_changed"}
	if _, _, err := e.srv.Notify.SetSetting(e.ctx, "mail", notify.Patch{Enabled: &on, Events: &events}, uuid.New()); err != nil {
		t.Fatal(err)
	}
	boss := e.session(t, "boss@x.de")
	sa := e.session(t, "sa@x.de")
	_ = e.session(t, "newbie@x.de")
	run := func() {
		t.Helper()
		if err := e.srv.Notify.Run(e.ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := e.srv.Pool.Exec(e.ctx, `UPDATE notification_deliveries SET send_after = now() WHERE status = 'pending'`); err != nil {
			t.Fatal(err)
		}
		if err := e.srv.Notify.Run(e.ctx); err != nil {
			t.Fatal(err)
		}
	}

	// Added, then the same role again (nothing changed, nothing is said), then a new role, then removed.
	e.mustCall(t, sa, "space_add_member", map[string]any{"space": "support", "user_email": "newbie@x.de", "role": "reader"})
	e.mustCall(t, sa, "space_add_member", map[string]any{"space": "support", "user_email": "newbie@x.de", "role": "reader"})
	run()
	if n := len(got["newbie@x.de"]); n != 1 || !strings.Contains(got["newbie@x.de"][0], "Access change") {
		t.Fatalf("one mail about being added, none for the repeat: %v", got)
	}
	got = map[string][]string{}
	e.mustCall(t, sa, "space_add_member", map[string]any{"space": "support", "user_email": "newbie@x.de", "role": "curator"})
	e.mustCall(t, sa, "space_remove_member", map[string]any{"space": "support", "user_email": "newbie@x.de", "confirm": true})
	run()
	if len(got) != 1 || len(got["newbie@x.de"]) != 1 {
		t.Fatalf("only the person is told, in one mail: %v", got)
	}
	got = map[string][]string{}

	// The instance admin right: the person is told; the admin who did it is not.
	e.mustCall(t, boss, "admin_instance_admins", map[string]any{"action": "grant", "user_email": "newbie@x.de", "confirm": true})
	run()
	if len(got) != 1 || len(got["newbie@x.de"]) != 1 || !strings.Contains(got["newbie@x.de"][0], "Admin rights") {
		t.Fatalf("the new instance admin is told, the one who acted is not: %v", got)
	}
}

func TestAdminNotificationsChoosesTheDailyReport(t *testing.T) {
	e := setup(t, 0)
	var mu sync.Mutex
	var mails []string
	e.srv.Notify = notify.New(e.srv.Pool, e.srv.Users, e.srv.Checker, e.srv.Spaces, notify.Options{
		Enabled: true, Instance: "Atrium", AllowPrivateNetworks: true, MaxWebhooks: 1, MaxMail: 1,
		Connections: []notify.Connection{
			{Name: "chat", Type: "slack", URL: "https://hooks.example.org/services/x"},
			{Name: "mail", Type: "smtp", Host: "mail.test", Port: 587, TLS: "starttls", From: "atrium@x.de"},
		},
		Mailer: func(_ context.Context, _ notify.Connection, to string, msg []byte) error {
			mu.Lock()
			defer mu.Unlock()
			mails = append(mails, to+"|"+string(msg))
			return nil
		},
	})
	boss := e.session(t, "boss@x.de")

	// The report is chosen apart from the events: it needs none, and it is for mail only.
	set := map[string]any{"action": "set", "connection": "mail", "report": true, "report_at": "06:30", "confirm": true}
	out := e.mustCall(t, boss, "admin_notifications", set)
	var found map[string]any
	for _, c := range out["connections"].([]any) {
		if cm := c.(map[string]any); cm["name"] == "mail" {
			found = cm
		}
	}
	if found["daily_report"] != true || found["daily_report_at"] != "06:30" || found["state"] != "off" {
		t.Errorf("the report is on, at 06:30, and independent of the events: %v", found)
	}
	set["connection"] = "chat"
	if res, err := boss.CallTool(e.ctx, &mcp.CallToolParams{Name: "admin_notifications", Arguments: set}); err == nil && !res.IsError {
		t.Errorf("a web hook cannot send the report")
	}
	set = map[string]any{"action": "set", "connection": "mail", "report_at": "25:99", "confirm": true}
	if res, err := boss.CallTool(e.ctx, &mcp.CallToolParams{Name: "admin_notifications", Arguments: set}); err == nil && !res.IsError {
		t.Errorf("the time is checked")
	}

	// Sending it at once needs a confirmation and goes to the user's own address, also when there is nothing in it.
	if res, err := boss.CallTool(e.ctx, &mcp.CallToolParams{Name: "admin_notifications", Arguments: map[string]any{"action": "report", "connection": "mail"}}); err == nil && !res.IsError {
		t.Errorf("the report needs the confirmation of the user")
	}
	e.mustCall(t, boss, "admin_notifications", map[string]any{"action": "report", "connection": "mail", "confirm": true})
	mu.Lock()
	defer mu.Unlock()
	if len(mails) != 1 || !strings.HasPrefix(mails[0], "boss@x.de|") {
		t.Fatalf("one mail to the instance admin: %v", len(mails))
	}
	log := e.mustCall(t, boss, "admin_audit_log", map[string]any{"action": "admin_notifications_*"})
	if raw, _ := json.Marshal(log); !strings.Contains(string(raw), "admin_notifications_report") || !strings.Contains(string(raw), "admin_notifications_set") {
		t.Errorf("the change and the report are audited: %s", raw)
	}
}
