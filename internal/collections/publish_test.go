package collections_test

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/collections"
	"github.com/behringer24/atrium-tablinum/internal/docs"
	"github.com/behringer24/atrium-tablinum/internal/quota"
)

func batches(list ...[]collections.Item) iter.Seq2[[]collections.Item, error] {
	return func(yield func([]collections.Item, error) bool) {
		for _, b := range list {
			if !yield(b, nil) {
				return
			}
		}
	}
}

func partner(id, name string) map[string]any {
	return map[string]any{"partner_id": id, "company_name": name}
}

func (e *env) published(t *testing.T, id uuid.UUID) map[string]string {
	t.Helper()
	rows, err := e.pool.Query(e.ctx, `SELECT key, data->>'company_name' FROM collection_objects WHERE collection_id = $1`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, n string
		if err := rows.Scan(&k, &n); err != nil {
			t.Fatal(err)
		}
		out[k] = n
	}
	return out
}

func (e *env) state(t *testing.T, id uuid.UUID) collections.State {
	t.Helper()
	st, err := collections.StateOf(e.ctx, e.pool, id)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func publishEnv(t *testing.T) (*env, docs.Actor, collections.Collection) {
	t.Helper()
	e := setup(t, collections.Options{UndoDays: 7})
	sp := e.team(t, "ops", false, map[string]authz.Role{"admin@x.de": authz.Admin, "reader@x.de": authz.Reader})
	a := e.actor(t, "admin@x.de")
	sc := partners()
	sc.Fields = append(sc.Fields, collections.Field{Name: "present", Type: collections.TypeBoolean})
	c, err := e.store.Create(e.ctx, a, collections.CreateParams{ParentID: sp.ID, Name: "Partners", Schema: sc})
	if err != nil {
		t.Fatal(err)
	}
	return e, e.actor(t, "admin@x.de"), c
}

func TestPublish(t *testing.T) {
	e, a, c := publishEnv(t)
	source, asOf := "the shop", time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	res, err := e.store.Publish(e.ctx, a, c.ID, collections.PublishParams{Source: &source, AsOf: &asOf, Missing: collections.MissingDelete, MaxMissing: 40,
		Batches: batches(items(partner("P-1", "Alpha"), partner("P-2", "Beta")), nil, items(partner("P-3", "Gamma")))})
	if err != nil || !res.Written || res.Created != 3 || res.Records != 3 || res.Total != 3 || res.State != e.state(t, c.ID) {
		t.Fatalf("first: %+v %v", res, err)
	}
	if c, _ = e.store.Get(e.ctx, a, c.ID); c.Source != source || c.AsOf == nil || !c.AsOf.Equal(asOf) {
		t.Fatalf("source %q as of %v", c.Source, c.AsOf)
	}
	var id2 uuid.UUID
	if err := e.pool.QueryRow(e.ctx, `SELECT id FROM collection_objects WHERE key LIKE 'p%2'`).Scan(&id2); err != nil {
		t.Fatal(err)
	}

	// A record that stays keeps its id, one that did not come goes, an unchanged one is not written.
	res, err = e.store.Publish(e.ctx, a, c.ID, collections.PublishParams{Missing: collections.MissingDelete, MaxMissing: 40,
		Batches: batches(items(partner("P-1", "Alpha"), partner("P-2", "Beta & Co")))})
	if err != nil || res.Updated != 1 || res.Unchanged != 1 || res.Deleted != 1 || res.Missing != 1 {
		t.Fatalf("second: %+v %v", res, err)
	}
	var again uuid.UUID
	var revision int
	if err := e.pool.QueryRow(e.ctx, `SELECT id, revision FROM collection_objects WHERE data->>'company_name' = 'Beta & Co'`).Scan(&again, &revision); err != nil || again != id2 || revision != 2 {
		t.Fatalf("the record changed its id: %v %v %d %v", id2, again, revision, err)
	}

	// The same state once more changes nothing, not even the change count.
	before := e.state(t, c.ID)
	res, err = e.store.Publish(e.ctx, a, c.ID, collections.PublishParams{Missing: collections.MissingDelete,
		Batches: batches(items(partner("P-1", "Alpha"), partner("P-2", "Beta & Co")))})
	if err != nil || res.Unchanged != 2 || res.State != before || e.state(t, c.ID) != before {
		t.Fatalf("unchanged: %+v %v, state %v before %v", res, err, e.state(t, c.ID), before)
	}

	// Too many missing records, or none at all, hold the whole write: the new records do not appear either.
	for name, list := range map[string]iter.Seq2[[]collections.Item, error]{
		"one of three": batches(items(partner("P-9", "New"))), "nothing came": batches()} {
		res, err = e.store.Publish(e.ctx, a, c.ID, collections.PublishParams{Missing: collections.MissingDelete, MaxMissing: 40, Batches: list, Source: &source})
		if err != nil || !res.Held || res.Written || res.Missing != 2 || len(e.published(t, c.ID)) != 2 || e.state(t, c.ID) != before {
			t.Fatalf("%s: %+v %v %v", name, res, err, e.published(t, c.ID))
		}
	}
	res, err = e.store.Publish(e.ctx, a, c.ID, collections.PublishParams{Missing: collections.MissingDelete, AllowMissing: true, DryRun: true,
		Batches: batches(items(partner("P-9", "New")))})
	if err != nil || res.Written || res.Created != 1 || res.Deleted != 2 || len(e.published(t, c.ID)) != 2 {
		t.Fatalf("dry run: %+v %v", res, err)
	}
	res, err = e.store.Publish(e.ctx, a, c.ID, collections.PublishParams{Missing: collections.MissingDelete, AllowMissing: true,
		Batches: batches(items(partner("P-9", "New")))})
	if err != nil || !res.Written || res.Deleted != 2 || len(e.published(t, c.ID)) != 1 {
		t.Fatalf("allowed: %+v %v", res, err)
	}
	if n := e.auditCount(t, "publish_objects"); n != 4 {
		t.Fatalf("%d audit records, want 4 (the writes that were made)", n)
	}
	tr := e.truth(t, c.ID, nil)
	var objects int
	if err := e.pool.QueryRow(e.ctx, `SELECT (SELECT sum(objects) FROM collection_counts WHERE collection_id = $1)
+ (SELECT coalesce(sum(objects), 0) FROM collection_count_changes WHERE collection_id = $1)`, c.ID).Scan(&objects); err != nil || objects != tr.objects {
		t.Fatalf("counted %d, there are %d: %v", objects, tr.objects, err)
	}
}

func (e *env) auditCount(t *testing.T, action string) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM audit_log WHERE action = $1`, action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPublishMarksMissing(t *testing.T) {
	e, a, c := publishEnv(t)
	mark := func(list ...map[string]any) collections.PublishResult {
		t.Helper()
		for _, d := range list {
			d["present"] = true
		}
		res, err := e.store.Publish(e.ctx, a, c.ID, collections.PublishParams{Missing: collections.MissingMark, MarkField: "present", MaxMissing: 60, Batches: batches(items(list...))})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	mark(partner("P-1", "Alpha"), partner("P-2", "Beta"))
	if res := mark(partner("P-1", "Alpha")); res.Marked != 1 || res.Updated != 0 || res.Missing != 1 {
		t.Fatalf("marked: %+v", res)
	}
	if res := mark(partner("P-1", "Alpha")); res.Marked != 0 || res.Missing != 0 {
		t.Fatalf("a marked record is marked again: %+v", res)
	}
	if res := mark(partner("P-1", "Alpha"), partner("P-2", "Beta")); res.Updated != 1 {
		t.Fatalf("a record that came back: %+v", res)
	}
	for _, field := range []string{"", "company_name", "nothing"} {
		if _, err := e.store.Publish(e.ctx, a, c.ID, collections.PublishParams{Missing: collections.MissingMark, MarkField: field, Batches: batches()}); !errors.Is(err, collections.ErrInvalid) {
			t.Fatalf("mark field %q: %v", field, err)
		}
	}
}

// Whatever goes wrong, at whatever step, the collection stays as it was.
func TestPublishIsAllOrNothing(t *testing.T) {
	e, a, c := publishEnv(t)
	if _, err := e.store.Publish(e.ctx, a, c.ID, collections.PublishParams{Batches: batches(items(partner("P-1", "Alpha")))}); err != nil {
		t.Fatal(err)
	}
	before := e.state(t, c.ID)
	same := func(what string) {
		t.Helper()
		if got := e.published(t, c.ID); len(got) != 1 || e.state(t, c.ID) != before {
			t.Fatalf("%s left %v (%v, before %v)", what, got, e.state(t, c.ID), before)
		}
		cur, err := e.store.Get(e.ctx, a, c.ID)
		if err != nil || cur.Source != "" || cur.AsOf != nil {
			t.Fatalf("%s left the source %q as of %v: %v", what, cur.Source, cur.AsOf, err)
		}
	}
	boom := errors.New("boom")
	source, now := "s", time.Now()
	good := items(partner("P-2", "Beta"))
	broken := func(yield func([]collections.Item, error) bool) {
		if yield(good, nil) {
			yield(nil, boom)
		}
	}
	if _, err := e.store.Publish(e.ctx, a, c.ID, collections.PublishParams{Batches: broken}); !errors.Is(err, boom) {
		t.Fatalf("reading failed: %v", err)
	}
	same("a source that broke off")
	if _, err := e.store.Publish(e.ctx, a, c.ID, collections.PublishParams{Batches: batches(good), Source: &source, AsOf: &now,
		Commit: func(context.Context, pgx.Tx, collections.PublishResult) error { return boom }}); !errors.Is(err, boom) {
		t.Fatalf("the last step failed: %v", err)
	}
	same("a last step that failed")
	res, err := e.store.Publish(e.ctx, a, c.ID, collections.PublishParams{Batches: batches(good, items(map[string]any{"partner_id": "P-3"}))})
	if err != nil || res.Written || res.Refused != 1 {
		t.Fatalf("refused: %+v %v", res, err)
	}
	same("a refused record")
	ctx, cancel := context.WithCancel(e.ctx)
	if _, err := e.store.Publish(ctx, a, c.ID, collections.PublishParams{Batches: batches(good, items(partner("P-3", "Gamma"))),
		Progress: func(int) { cancel() }}); err == nil {
		t.Fatal("a stopped write was made")
	}
	same("a stop")
	for name, list := range map[string]iter.Seq2[[]collections.Item, error]{"in two batches": batches(good, good), "in one": batches(items(partner("P-1", "Alpha"), partner("p 1", "Alpha")))} {
		res, err := e.store.Publish(e.ctx, a, c.ID, collections.PublishParams{Batches: list, UniqueKeys: true})
		if err != nil || res.Written || res.Repeated != 1 || len(res.RepeatedKeys) != 1 {
			t.Fatalf("a key twice %s: %+v %v", name, res, err)
		}
		same("a key that came twice " + name)
	}
	late := time.Now().Add(48 * time.Hour)
	if _, err := e.store.Publish(e.ctx, a, c.ID, collections.PublishParams{Batches: batches(good), AsOf: &late}); !errors.Is(err, collections.ErrInvalid) {
		t.Fatalf("as_of in the future: %v", err)
	}
	reader := e.actor(t, "reader@x.de")
	if _, err := e.store.Publish(e.ctx, reader, c.ID, collections.PublishParams{Batches: batches(good)}); !errors.Is(err, collections.ErrForbidden) {
		t.Fatalf("a reader published: %v", err)
	}
	// what is written in the last step and the records appear together
	var seen int
	if _, err := e.store.Publish(e.ctx, a, c.ID, collections.PublishParams{Batches: batches(good), Commit: func(ctx context.Context, tx pgx.Tx, res collections.PublishResult) error {
		if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM collection_objects WHERE collection_id = $1`, c.ID).Scan(&seen); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO meta (key, value) VALUES ('t', $1)`, fmt.Sprint(res.Created))
		return err
	}}); err != nil {
		t.Fatal(err)
	}
	if seen != 1 {
		t.Fatalf("a reader saw %d records before the commit", seen)
	}
	if got := e.published(t, c.ID); len(got) != 2 {
		t.Fatalf("after the commit: %v", got)
	}
}

func TestPublishSkipsInvalid(t *testing.T) {
	e, a, c := publishEnv(t)
	if _, err := e.store.Publish(e.ctx, a, c.ID, collections.PublishParams{Batches: batches(items(partner("P-1", "Alpha"), partner("P-2", "Beta")))}); err != nil {
		t.Fatal(err)
	}
	// P-1 is refused but known to the source: it is not missing. A later batch wins over an earlier one.
	res, err := e.store.Publish(e.ctx, a, c.ID, collections.PublishParams{SkipInvalid: true, Missing: collections.MissingDelete, MaxMissing: 100,
		Batches: batches(items(map[string]any{"partner_id": "P-1", "company_name": nil}, partner("P-3", "old")), items(partner("P-3", "new")))})
	got := e.published(t, c.ID)
	if err != nil || !res.Written || res.Refused != 1 || res.Deleted != 1 || len(got) != 2 || !strings.Contains(fmt.Sprint(got), "new") {
		t.Fatalf("%+v %v %v", res, err, got)
	}
	// With a record whose key cannot be read, nothing counts as missing.
	res, err = e.store.Publish(e.ctx, a, c.ID, collections.PublishParams{SkipInvalid: true, Missing: collections.MissingDelete, MaxMissing: 100,
		Batches: batches(items(partner("P-3", "new"), map[string]any{"company_name": "no key"}))})
	if err != nil || res.Keyless != 1 || res.Deleted != 0 || len(e.published(t, c.ID)) != 2 {
		t.Fatalf("keyless: %+v %v", res, err)
	}
}

func TestPublishKeepsLimits(t *testing.T) {
	e, a, c := publishEnv(t)
	e.quota = quota.New(e.pool, quota.Defaults{Team: quota.Limits{Objects: 2}})
	e.store = collections.New(e.pool, e.spaces, e.docs, e.quota, collections.Options{})
	_, err := e.store.Publish(e.ctx, a, c.ID, collections.PublishParams{Batches: batches(items(partner("P-1", "A"), partner("P-2", "B")), items(partner("P-3", "C")))})
	if err == nil || len(e.published(t, c.ID)) != 0 {
		t.Fatalf("beyond the limit: %v, %v", err, e.published(t, c.ID))
	}
}

// Every way to change records changes the state, and one that changes nothing does not.
func TestStateFollowsEveryChange(t *testing.T) {
	e, a, c := publishEnv(t)
	last := e.state(t, c.ID)
	step := func(what string, want bool, do func() error) {
		t.Helper()
		if err := do(); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		now := e.state(t, c.ID)
		if (now != last) != want {
			t.Fatalf("%s: state %v, before %v, want a change: %v", what, now, last, want)
		}
		last = now
	}
	write := func(it ...collections.Item) func() error {
		return func() error {
			res, err := e.store.Write(e.ctx, a, c.ID, collections.WriteParams{Items: it})
			if err == nil && !res.Written {
				err = fmt.Errorf("not written: %+v", res)
			}
			return err
		}
	}
	step("insert", true, write(items(partner("P-1", "Alpha"))...))
	step("an update of the same size", true, write(items(partner("P-1", "Alphb"))...))
	step("an update without a change", false, write(items(partner("P-1", "Alphb"))...))
	step("a second record", true, write(items(partner("P-2", "Beta"))...))
	step("delete", true, write(collections.Item{Data: map[string]any{"partner_id": "P-2"}, Delete: true}))
	step("a dry run", false, func() error {
		_, err := e.store.Write(e.ctx, a, c.ID, collections.WriteParams{Items: items(partner("P-5", "x")), DryRun: true})
		return err
	})

	// A write that commits late is counted although a later one committed first.
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(e.ctx)
	if _, err := tx.Exec(e.ctx, `UPDATE collection_objects SET data = jsonb_set(data, '{company_name}', '"Alphc"') WHERE collection_id = $1`, c.ID); err != nil {
		t.Fatal(err)
	}
	step("a write beside an open one", true, write(items(partner("P-6", "Zeta"))...))
	step("the late commit", true, func() error { return tx.Commit(e.ctx) })
}
