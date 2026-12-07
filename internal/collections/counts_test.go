package collections_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/collections"
	"github.com/behringer24/atrium-tablinum/internal/quota"
)

// truth counts a collection the slow way, by reading every record.
type truth struct {
	objects, withExtra int
	bytes              int64
	missing, parked    map[string]int
	extra              map[string]int
}

func (e *env) truth(t *testing.T, id uuid.UUID, fields []string) truth {
	t.Helper()
	tr := truth{missing: map[string]int{}, parked: map[string]int{}, extra: map[string]int{}}
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*), count(*) FILTER (WHERE extra <> '{}'),
  COALESCE(sum(octet_length(data::text) + octet_length(extra::text)), 0) FROM collection_objects WHERE collection_id = $1`, id).
		Scan(&tr.objects, &tr.withExtra, &tr.bytes); err != nil {
		t.Fatal(err)
	}
	for _, f := range fields {
		var m, p int
		if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FILTER (WHERE NOT data ? $2), count(*) FILTER (WHERE extra ? $2)
FROM collection_objects WHERE collection_id = $1`, id, f).Scan(&m, &p); err != nil {
			t.Fatal(err)
		}
		if m > 0 {
			tr.missing[f] = m
		}
		if p > 0 {
			tr.parked[f] = p
		}
	}
	rows, err := e.pool.Query(e.ctx, `SELECT k, count(*) FROM collection_objects, jsonb_object_keys(extra) k WHERE collection_id = $1 GROUP BY k`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			k string
			n int
		)
		if err := rows.Scan(&k, &n); err != nil {
			t.Fatal(err)
		}
		tr.extra[k] = n
	}
	return tr
}

func sameCounts(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// The counts the database keeps must equal a count of the records after every kind of change, and
// writes must not wait for each other because of them.
func TestCountsFollowEveryChange(t *testing.T) {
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

	check := func(label string) {
		t.Helper()
		cur, err := e.store.Get(e.ctx, a, c.ID)
		if err != nil {
			t.Fatal(err)
		}
		var fields []string
		var metrics []collections.Metric
		for _, f := range cur.Schema.Fields {
			fields = append(fields, f.Name)
			metrics = append(metrics, collections.Metric{Op: "count", Field: f.Name})
		}
		tr := e.truth(t, c.ID, fields)
		st, err := e.store.Stats(e.ctx, a, c.ID)
		if err != nil {
			t.Fatal(err)
		}
		if st.Objects != tr.objects || st.WithExtra != tr.withExtra || !sameCounts(st.ExtraFields, tr.extra) {
			t.Fatalf("%s: stats %+v, records say %d/%d %v", label, st, tr.objects, tr.withExtra, tr.extra)
		}
		if tr.objects > 0 && st.LastChange == nil {
			t.Fatalf("%s: no last change", label)
		}
		n, err := e.store.Counts(e.ctx, []uuid.UUID{c.ID})
		if err != nil || n[c.ID] != tr.objects {
			t.Fatalf("%s: list count %v %v, records %d", label, n, err, tr.objects)
		}
		_, objects, bytes, err := quota.CollectionUsage(e.ctx, e.pool, sp.ID)
		if err != nil || objects != tr.objects || bytes != tr.bytes {
			t.Fatalf("%s: usage %d records %d bytes (%v), records say %d and %d", label, objects, bytes, err, tr.objects, tr.bytes)
		}
		agg, err := e.store.Aggregate(e.ctx, a, c.ID, collections.Aggregation{Metrics: metrics})
		if err != nil {
			t.Fatal(err)
		}
		if !sameCounts(agg.Missing, tr.missing) || !sameCounts(agg.Parked, tr.parked) {
			t.Fatalf("%s: missing %v parked %v, records say %v %v", label, agg.Missing, agg.Parked, tr.missing, tr.parked)
		}
	}
	check("empty")

	if _, err := e.store.Write(e.ctx, a, c.ID, collections.WriteParams{Lenient: true, Items: items(
		map[string]any{"asset": "Laptop 1", "price": "1.200,50", "state": "Aktiv", "Standort": "Berlin"},
		map[string]any{"asset": "Laptop 2", "price": "unknown", "state": "Defekt", "Standort": "Köln"},
		map[string]any{"asset": "Laptop 3", "price": "800", "state": "aktiv"},
	)}); err != nil {
		t.Fatal(err)
	}
	check("write")

	wide := sc
	wide.Fields = append(append([]collections.Field{}, sc.Fields...), collections.Field{Name: "note", Type: collections.TypeText})
	if rep, err := e.store.ChangeSchema(e.ctx, a, c.ID, collections.Change{Schema: wide}, 1, false); err != nil || !rep.Applied {
		t.Fatalf("widening: %+v %v", rep, err)
	}
	check("widening")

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
	if rep, err := e.store.ChangeSchema(e.ctx, a, c.ID, ch, 2, false); err != nil || !rep.Applied {
		t.Fatalf("migration: %+v %v", rep, err)
	}
	check("migration")

	if rep, err := e.store.Undo(e.ctx, a, c.ID); err != nil || !rep.Applied {
		t.Fatalf("undo: %+v %v", rep, err)
	}
	check("undo")

	if rep, err := e.store.ChangeSchema(e.ctx, a, c.ID, ch, 4, false); err != nil || !rep.Applied {
		t.Fatalf("migration again: %+v %v", rep, err)
	}
	check("migration again")

	// in compares numbers as numbers and finds them through the index on data.
	q, err := e.store.Query(e.ctx, a, c.ID, collections.Query{Filter: map[string]any{"price": map[string]any{"in": []any{"1200.50", 800}}}})
	if err != nil || len(q.Objects) != 2 {
		t.Fatalf("in on numbers: %+v %v", q, err)
	}

	if _, err := e.store.Write(e.ctx, a, c.ID, collections.WriteParams{Items: []collections.Item{
		{Data: map[string]any{"asset": "laptop 1", "note": "new battery", "location": nil}},
		{Data: map[string]any{"asset": "Laptop 3"}, Delete: true},
	}}); err != nil {
		t.Fatal(err)
	}
	check("upsert and delete")

	// A change that only touches extra.
	if res, err := e.store.Write(e.ctx, a, c.ID, collections.WriteParams{Lenient: true, Items: items(map[string]any{"asset": "laptop 1", "colour": "grey"})}); err != nil || res.Updated != 1 {
		t.Fatalf("extra only: %+v %v", res, err)
	}
	check("extra only")

	im, err := e.store.StartImport(e.ctx, a, c.ID, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.AddPart(e.ctx, a, im.ID, "Asset;Price;State;Room\nDesk 1;150,00;active;2.14\nDesk 2;;broken;\nlaptop 2;99;active;3.01\n"); err != nil {
		t.Fatal(err)
	}
	if rep, err := e.store.CommitImport(e.ctx, a, im.ID, collections.ImportOptions{}); err != nil || !rep.Committed {
		t.Fatalf("import: %+v %v", rep, err)
	}
	check("import")

	// A write does not wait for another one that holds the counts of the collection: it leaves its
	// differences for later instead of folding them.
	other, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Rollback(e.ctx)
	if _, err := other.Exec(e.ctx, `SELECT 1 FROM collection_counts WHERE collection_id = $1 FOR UPDATE`, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Exec(e.ctx, `INSERT INTO collection_objects (collection_id, data, key) VALUES ($1, '{"asset": "Chair", "state": "active"}', 'chair')`, c.ID); err != nil {
		t.Fatal(err)
	}
	wctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
	_, err = e.store.Write(wctx, a, c.ID, collections.WriteParams{Items: items(map[string]any{"asset": "Lamp", "state": "active", "price": 30})})
	cancel()
	if err != nil {
		t.Fatalf("write next to another one: %v", err)
	}
	check("parallel write, the other one open")
	if err := other.Commit(e.ctx); err != nil {
		t.Fatal(err)
	}
	check("parallel write, both committed")
	if _, err := e.store.Write(e.ctx, a, c.ID, collections.WriteParams{Items: items(map[string]any{"asset": "Lamp", "note": "LED"})}); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM collection_count_changes WHERE collection_id = $1`, c.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("differences left after a write: %d %v", left, err)
	}
	check("folded")

	// The counts that the migration computes for existing collections are the same.
	mig, err := os.ReadFile("../db/migrations/00024_collection_counts.sql")
	if err != nil {
		t.Fatal(err)
	}
	from := strings.Index(string(mig), "INSERT INTO collection_counts")
	to := strings.Index(string(mig), "-- +goose Down")
	if from < 0 || to < from {
		t.Fatal("backfill not found in the migration")
	}
	if _, err := e.pool.Exec(e.ctx, `DELETE FROM collection_count_changes; DELETE FROM collection_counts`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, string(mig[from:to])); err != nil {
		t.Fatal(err)
	}
	check("backfill")

	// Deleting a collection removes its counts and records no differences for it.
	gone, err := e.store.Create(e.ctx, a, collections.CreateParams{ParentID: sp.ID, Name: "Scratch", Schema: sc})
	if err != nil {
		t.Fatal(err)
	}
	a = e.actor(t, "admin@x.de")
	if _, err := e.store.Write(e.ctx, a, gone.ID, collections.WriteParams{Items: items(map[string]any{"asset": "X"}, map[string]any{"asset": "Y"})}); err != nil {
		t.Fatal(err)
	}
	if n, err := e.store.Delete(e.ctx, a, gone.ID); err != nil || n != 2 {
		t.Fatalf("delete: %d %v", n, err)
	}
	var rest int
	if err := e.pool.QueryRow(e.ctx, `SELECT (SELECT count(*) FROM collection_counts WHERE collection_id = $1) +
  (SELECT count(*) FROM collection_count_changes WHERE collection_id = $1)`, gone.ID).Scan(&rest); err != nil || rest != 0 {
		t.Fatalf("counts of a deleted collection: %d %v", rest, err)
	}
	check("after deleting another collection")
}
