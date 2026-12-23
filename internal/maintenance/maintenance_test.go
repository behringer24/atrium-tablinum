package maintenance_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/behringer24/atrium-tablinum/internal/dbtest"
	"github.com/behringer24/atrium-tablinum/internal/maintenance"
)

// owner runs statements as the account that owns the schema: with the restricted server account of the hardened setup
// (ATRIUM_TEST_RESTRICTED) that is another account, otherwise the pool itself.
type owner struct {
	t    *testing.T
	pool *pgxpool.Pool
	url  string
}

func newOwner(t *testing.T, pool *pgxpool.Pool) owner { return owner{t, pool, dbtest.OwnerURL(pool)} }

func (o owner) exec(sql string, args ...any) error {
	o.t.Helper()
	ctx := context.Background()
	if o.url == "" {
		_, err := o.pool.Exec(ctx, sql, args...)
		return err
	}
	conn, err := pgx.Connect(ctx, o.url)
	if err != nil {
		o.t.Fatal(err)
	}
	defer conn.Close(ctx)
	_, err = conn.Exec(ctx, sql, args...)
	return err
}

func (o owner) must(sql string, args ...any) {
	o.t.Helper()
	if err := o.exec(sql, args...); err != nil {
		o.t.Fatalf("%s: %v", sql, err)
	}
}

// bloatIndex leaves an index of some 20 MB behind on a table that is empty again: the case this package exists for
// (a big import that was deleted). Vacuum cuts the empty end of the table, but never an index.
func (o owner) bloatIndex() {
	o.must(`CREATE TABLE maint_bloat (id uuid PRIMARY KEY, pad text)`)
	o.must(`INSERT INTO maint_bloat SELECT gen_random_uuid(), 'x' FROM generate_series(1, 700000)`)
	o.must(`DELETE FROM maint_bloat`)
	o.vacuumEmpty("maint_bloat")
}

// vacuumEmpty vacuums a table whose rows were all deleted until vacuum has cut it to nothing. A vacuum that meets
// an older snapshot or a lock on the table (autovacuum, for example) leaves it as it is, and the plan would then not
// list its index; that happened now and then on a busy test runner.
func (o owner) vacuumEmpty(table string) {
	o.t.Helper()
	ctx := context.Background()
	var heap int64
	for i := 0; i < 20; i++ {
		o.must(`VACUUM ` + table)
		if err := o.pool.QueryRow(ctx, `SELECT pg_relation_size($1::regclass)`, table).Scan(&heap); err != nil {
			o.t.Fatal(err)
		}
		if heap == 0 {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	var others string
	_ = o.pool.QueryRow(ctx, `SELECT COALESCE(string_agg(format('%s %s xmin=%s', pid, backend_type, backend_xmin), '; '), 'none')
		FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()`).Scan(&others)
	o.t.Fatalf("vacuum did not cut %s: still %d bytes; other sessions of the database: %s", table, heap, others)
}

// bloatTable leaves a table of some 30 MB with two live rows: one at each end, so that vacuum cannot cut it.
func (o owner) bloatTable() {
	o.must(`CREATE TABLE maint_wide (id int PRIMARY KEY, pad text)`)
	o.must(`INSERT INTO maint_wide SELECT g, repeat('x', 200) FROM generate_series(1, 150000) g`)
	o.must(`DELETE FROM maint_wide WHERE id NOT IN (1, 150000)`)
	o.must(`VACUUM maint_wide`)
}

func user(t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := pool.QueryRow(context.Background(), `INSERT INTO users (email, idp, idp_subject) VALUES ('boss@x.de', 'test', 'boss') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func size(t *testing.T, pool *pgxpool.Pool, rel string) int64 {
	t.Helper()
	var n int64
	if err := pool.QueryRow(context.Background(), `SELECT pg_total_relation_size($1::regclass)`, rel).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func service(t *testing.T, pool *pgxpool.Pool, rewrite bool) *maintenance.Service {
	t.Helper()
	return maintenance.New(pool, maintenance.Options{OwnerURL: dbtest.OwnerURL(pool), AllowRewrite: rewrite})
}

func refusal(t *testing.T, err error, part string) {
	t.Helper()
	var r *maintenance.Refusal
	if !errors.As(err, &r) || !strings.Contains(r.Msg, part) {
		t.Fatalf("want a refusal with %q, got %v", part, err)
	}
}

func find(p maintenance.Plan, name string) *maintenance.Candidate {
	for i := range p.Candidates {
		if p.Candidates[i].Name == name {
			return &p.Candidates[i]
		}
	}
	return nil
}

func TestPlanFindsABloatedIndexAndNothingElse(t *testing.T) {
	pool := dbtest.NewPool(t)
	ctx := context.Background()
	svc := service(t, pool, false)
	p, err := svc.Plan(ctx)
	if err != nil || len(p.Candidates) != 0 || len(p.Invalid) != 0 {
		t.Fatalf("a fresh database: %v %+v", err, p)
	}
	if h, err := svc.Hint(ctx); err != nil || h != nil {
		t.Fatalf("hint on a fresh database: %v %v", err, h)
	}
	newOwner(t, pool).bloatIndex()
	p, err = svc.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c := find(p, "maint_bloat_pkey")
	if c == nil || c.Kind != "index" || c.Mode != maintenance.ModeReindex || c.Table != "maint_bloat" || c.Bytes < 8<<20 || c.Gain <= 0 {
		t.Fatalf("plan: %+v", p.Candidates)
	}
	if h, err := svc.Hint(ctx); err != nil || h == nil || h.Objects != 1 || h.Gain <= 0 {
		t.Fatalf("hint: %v %+v", err, h)
	}
}

func TestPrepareRefusesWhatIsNotInThePlan(t *testing.T) {
	pool := dbtest.NewPool(t)
	ctx := context.Background()
	newOwner(t, pool).bloatIndex()
	svc := service(t, pool, false)
	_, err := svc.Prepare(ctx, "", []string{"documents"})
	refusal(t, err, "not in the plan")
	_, err = svc.Prepare(ctx, "", []string{`maint_bloat_pkey"; DROP TABLE users; --`})
	refusal(t, err, "not in the plan")
	_, err = svc.Prepare(ctx, "rewrite", nil)
	refusal(t, err, "switched off")
	_, err = svc.Prepare(ctx, "vacuum", nil)
	refusal(t, err, "mode must be")
	// An index is rebuilt with reindex, not rewritten.
	_, err = service(t, pool, true).Prepare(ctx, "rewrite", []string{"maint_bloat_pkey"})
	refusal(t, err, "mode=reindex")
	sel, err := svc.Prepare(ctx, "", nil)
	if err != nil || len(sel.Objects) != 1 || sel.Objects[0].Name != "maint_bloat_pkey" {
		t.Fatalf("%v %+v", err, sel)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM maintenance_runs`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("preparing queued something: %d %v", n, err)
	}
}

func TestARunRebuildsTheIndexAndGivesTheRoomBack(t *testing.T) {
	pool := dbtest.NewPool(t)
	ctx := context.Background()
	newOwner(t, pool).bloatIndex()
	svc := service(t, pool, false)
	by := user(t, pool)
	before := size(t, pool, "maint_bloat")
	sel, err := svc.Prepare(ctx, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	run, err := svc.Queue(ctx, by, sel)
	if err != nil || run.State != maintenance.StateQueued {
		t.Fatalf("%v %+v", err, run)
	}
	// Only one run at a time.
	_, err = svc.Queue(ctx, by, sel)
	refusal(t, err, "already queued")
	if err := svc.RunQueued(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Latest(ctx)
	if err != nil || got == nil || got.State != maintenance.StateDone {
		t.Fatalf("%v %+v", err, got)
	}
	if len(got.Objects) != 1 || got.Objects[0].State != maintenance.StateDone || got.After >= got.Before/10 {
		t.Fatalf("sizes: %+v", got)
	}
	if after := size(t, pool, "maint_bloat"); after >= before/10 {
		t.Errorf("the table with its indexes is still %d bytes (was %d)", after, before)
	}
	// Nothing left to do, and the next run may be queued.
	if p, _ := svc.Plan(ctx); find(p, "maint_bloat_pkey") != nil {
		t.Errorf("still a candidate: %+v", p.Candidates)
	}
	var run1, done int
	_ = pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE action = 'maintenance_run'), count(*) FILTER (WHERE action = 'maintenance_done') FROM audit_log`).Scan(&run1, &done)
	if run1 != 1 || done != 1 {
		t.Errorf("audit entries: run %d, done %d", run1, done)
	}
	var details string
	_ = pool.QueryRow(ctx, `SELECT details::text FROM audit_log WHERE action = 'maintenance_done'`).Scan(&details)
	if !strings.Contains(details, "bytes_after") || strings.Contains(details, "boss@x.de") {
		t.Errorf("audit details: %s", details)
	}
}

func TestATableIsRewrittenOnlyWhenAllowed(t *testing.T) {
	pool := dbtest.NewPool(t)
	ctx := context.Background()
	newOwner(t, pool).bloatTable()
	by := user(t, pool)
	p, err := service(t, pool, false).Plan(ctx)
	c := find(p, "maint_wide")
	if err != nil || c == nil || c.Kind != "table" || c.Mode != maintenance.ModeRewrite {
		t.Fatalf("%v %+v", err, p.Candidates)
	}
	_, err = service(t, pool, false).Prepare(ctx, "rewrite", []string{"maint_wide"})
	refusal(t, err, "switched off")
	svc := service(t, pool, true)
	before := size(t, pool, "maint_wide")
	sel, err := svc.Prepare(ctx, "rewrite", []string{"maint_wide"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Queue(ctx, by, sel); err != nil {
		t.Fatal(err)
	}
	if err := svc.RunQueued(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ := svc.Latest(ctx)
	if got == nil || got.State != maintenance.StateDone || size(t, pool, "maint_wide") >= before/10 {
		t.Fatalf("%+v, size %d (was %d)", got, size(t, pool, "maint_wide"), before)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM maint_wide`).Scan(&n); err != nil || n != 2 {
		t.Errorf("the rows are not the same: %d %v", n, err)
	}
}

func TestARunThatWasUnderWayWhenTheServerStoppedDoesNotBlockTheNext(t *testing.T) {
	pool := dbtest.NewPool(t)
	ctx := context.Background()
	newOwner(t, pool).bloatIndex()
	by := user(t, pool)
	if _, err := pool.Exec(ctx, `INSERT INTO maintenance_runs (started_by, mode, state, objects, started_at) VALUES ($1, 'reindex', 'running', '[]', now() - interval '1 hour')`, by); err != nil {
		t.Fatal(err)
	}
	svc := service(t, pool, false)
	sel, err := svc.Prepare(ctx, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Queue(ctx, by, sel); err != nil {
		t.Fatalf("a stale run blocks the next: %v", err)
	}
	var state, msg string
	if err := pool.QueryRow(ctx, `SELECT state, error FROM maintenance_runs WHERE started_at IS NOT NULL`).Scan(&state, &msg); err != nil || state != "failed" || !strings.Contains(msg, "restart") {
		t.Errorf("%q %q %v", state, msg, err)
	}
}

func TestAnInterruptedCopyIsNamedAndRemoved(t *testing.T) {
	pool := dbtest.NewPool(t)
	ctx := context.Background()
	o := newOwner(t, pool)
	o.bloatIndex()
	o.must(`CREATE INDEX maint_bloat_pad_ccnew ON maint_bloat (pad)`)
	if err := o.exec(`UPDATE pg_index SET indisvalid = false WHERE indexrelid = 'maint_bloat_pad_ccnew'::regclass`); err != nil {
		t.Skip("the account may not edit the catalogue: ", err)
	}
	svc := service(t, pool, false)
	p, err := svc.Plan(ctx)
	if err != nil || len(p.Invalid) != 1 || p.Invalid[0] != "maint_bloat_pad_ccnew" {
		t.Fatalf("%v %+v", err, p.Invalid)
	}
	by := user(t, pool)
	sel, _ := svc.Prepare(ctx, "", nil)
	if _, err := svc.Queue(ctx, by, sel); err != nil {
		t.Fatal(err)
	}
	if err := svc.RunQueued(ctx); err != nil {
		t.Fatal(err)
	}
	if p, _ := svc.Plan(ctx); len(p.Invalid) != 0 {
		t.Errorf("left over: %v", p.Invalid)
	}
}

func TestAnObjectThatStaysLockedIsSkippedNotWaitedFor(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the lock timeout")
	}
	pool := dbtest.NewPool(t)
	ctx := context.Background()
	o := newOwner(t, pool)
	o.bloatIndex()
	by := user(t, pool)
	svc := service(t, pool, false)
	sel, err := svc.Prepare(ctx, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Queue(ctx, by, sel); err != nil {
		t.Fatal(err)
	}
	// Another transaction holds a lock that a rebuild has to wait for.
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `LOCK TABLE maint_bloat IN SHARE UPDATE EXCLUSIVE MODE`); err != nil {
		t.Skip("the account may not lock the table: ", err)
	}
	start := time.Now()
	if err := svc.RunQueued(ctx); err != nil {
		t.Fatal(err)
	}
	_ = tx.Rollback(ctx)
	conn.Release()
	got, _ := svc.Latest(ctx)
	if got == nil || got.State != maintenance.StateFailed || got.Objects[0].State != maintenance.StateSkipped || time.Since(start) > 30*time.Second {
		t.Fatalf("%+v after %s", got, time.Since(start))
	}
}
