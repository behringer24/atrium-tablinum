package mcpserver

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/behringer24/atrium-tablinum/internal/dbtest"
	"github.com/behringer24/atrium-tablinum/internal/maintenance"
)

// admin_maintenance: the plan reads, a run says first what it does and needs the confirmation, only names of the plan
// are taken, and only an instance admin gets the tool.
func TestAdminMaintenance(t *testing.T) {
	e := setup(t, 0)
	e.srv.Maintenance = maintenance.New(e.srv.Pool, maintenance.Options{OwnerURL: dbtest.OwnerURL(e.srv.Pool)})
	boss, anna := e.session(t, "boss@x.de"), e.session(t, "anna@x.de")

	if res, err := anna.CallTool(e.ctx, &mcp.CallToolParams{Name: "admin_maintenance"}); err == nil && !res.IsError {
		t.Fatal("a user used admin_maintenance")
	}
	if out := e.mustCall(t, boss, "admin_maintenance", nil); !strings.Contains(out["message"].(string), "Nothing") || out["candidates"] != nil {
		t.Fatalf("a clean database: %v", out)
	}
	if out := e.mustCall(t, boss, "admin_maintenance", map[string]any{"action": "status"}); !strings.Contains(out["message"].(string), "No run") {
		t.Fatalf("status: %v", out)
	}

	// Leave an index behind that is far larger than its table (a big import that was deleted again).
	ctx := e.ctx
	conn := func(sql string) {
		t.Helper()
		var err error
		if u := dbtest.OwnerURL(e.srv.Pool); u != "" {
			var c *pgx.Conn
			if c, err = pgx.Connect(ctx, u); err == nil {
				_, err = c.Exec(ctx, sql)
				_ = c.Close(ctx)
			}
		} else {
			_, err = e.srv.Pool.Exec(ctx, sql)
		}
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	conn(`CREATE TABLE maint_bloat (id uuid PRIMARY KEY, pad text)`)
	conn(`INSERT INTO maint_bloat SELECT gen_random_uuid(), 'x' FROM generate_series(1, 700000)`)
	conn(`DELETE FROM maint_bloat`)
	conn(`VACUUM maint_bloat`)

	out := e.mustCall(t, boss, "admin_maintenance", nil)
	cands, _ := out["candidates"].([]any)
	if len(cands) != 1 || cands[0].(map[string]any)["name"] != "maint_bloat_pkey" || out["rewrite_allowed"] != false {
		t.Fatalf("plan: %v", out)
	}
	for name, args := range map[string]map[string]any{
		"unknown name": {"action": "run", "objects": []string{"users"}, "confirm": true},
		"rewrite off":  {"action": "run", "mode": "rewrite", "confirm": true},
		"bad action":   {"action": "vacuum"},
	} {
		if _, msg := e.call(t, boss, "admin_maintenance", args); msg == "" || msg == "internal error" {
			t.Errorf("%s: %q", name, msg)
		}
	}
	// Without the confirmation nothing is queued; the message names what happens.
	if _, msg := e.call(t, boss, "admin_maintenance", map[string]any{"action": "run"}); !strings.Contains(msg, "confirm=true") || !strings.Contains(msg, "REINDEX CONCURRENTLY") {
		t.Fatalf("no confirmation: %q", msg)
	}
	if out := e.mustCall(t, boss, "admin_maintenance", map[string]any{"action": "status"}); !strings.Contains(out["message"].(string), "No run") {
		t.Fatalf("something was queued without the confirmation: %v", out)
	}
	out = e.mustCall(t, boss, "admin_maintenance", map[string]any{"action": "run", "confirm": true})
	if run, _ := out["run"].(map[string]any); run == nil || run["state"] != "queued" {
		t.Fatalf("queued: %v", out)
	}
	if _, msg := e.call(t, boss, "admin_maintenance", map[string]any{"action": "run", "confirm": true}); !strings.Contains(msg, "already queued") {
		t.Errorf("a second run: %q", msg)
	}
	if err := e.srv.Maintenance.RunQueued(ctx); err != nil {
		t.Fatal(err)
	}
	out = e.mustCall(t, boss, "admin_maintenance", map[string]any{"action": "status"})
	run, _ := out["run"].(map[string]any)
	if run == nil || run["state"] != "done" || run["given_back"] == "" || !strings.HasPrefix(out["message"].(string), "Done") {
		t.Fatalf("status after the run: %v", out)
	}
}
