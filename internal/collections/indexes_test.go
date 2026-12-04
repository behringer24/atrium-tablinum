package collections_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/collections"
	"github.com/behringer24/atrium-tablinum/internal/dbtest"
)

func products() collections.Schema {
	return collections.Schema{
		Fields: []collections.Field{
			{Name: "sku", Type: collections.TypeText, Required: true, MaxLength: 40},
			{Name: "name", Type: collections.TypeText},
			{Name: "price", Type: collections.TypeNumber, Required: true},
			{Name: "weight", Type: collections.TypeNumber},
			{Name: "launched", Type: collections.TypeDate},
			{Name: "in_stock", Type: collections.TypeBoolean},
			{Name: "tags", Type: collections.TypeList},
		},
		Key: []string{"sku"},
	}
}

// indexID returns the id of the index on a field that is not being removed.
func (e *env) indexID(t *testing.T, field string) int64 {
	t.Helper()
	var id int64
	if err := e.pool.QueryRow(e.ctx, `SELECT id FROM collection_indexes WHERE field = $1 AND state <> 'removing'`, field).Scan(&id); err != nil {
		t.Fatalf("index on %s: %v", field, err)
	}
	return id
}

// physical says whether the index exists in the database and is complete.
func (e *env) physical(t *testing.T, id int64) bool {
	t.Helper()
	var valid bool
	err := e.pool.QueryRow(e.ctx, `SELECT x.indisvalid FROM pg_index x WHERE x.indexrelid = to_regclass($1)`, fmt.Sprintf("collection_field_%d", id)).Scan(&valid)
	return err == nil && valid
}

func TestFieldIndexes(t *testing.T) {
	e := setup(t, collections.Options{})
	e.store = collections.New(e.pool, e.spaces, e.docs, e.quota, collections.Options{MaxFieldIndexes: 3, OwnerURL: dbtest.OwnerURL(e.pool)})
	shop := e.team(t, "shop", false, map[string]authz.Role{"lead@x.de": authz.Admin, "rep@x.de": authz.Author, "viewer@x.de": authz.Reader})
	lead := e.actor(t, "lead@x.de")
	c, err := e.store.Create(e.ctx, lead, collections.CreateParams{ParentID: shop.ID, Name: "Products", Schema: products()})
	if err != nil {
		t.Fatal(err)
	}
	lead, rep := e.actor(t, "lead@x.de"), e.actor(t, "rep@x.de")
	for batch := range 3 {
		var data []map[string]any
		for i := range 1000 {
			n := batch*1000 + i
			d := map[string]any{"sku": fmt.Sprintf("S-%05d", n), "name": "Item", "price": n, "launched": fmt.Sprintf("20%02d-01-01", n%30)}
			if n%3 != 0 {
				d["weight"] = n % 100
			}
			data = append(data, d)
		}
		if _, err := e.store.Write(e.ctx, rep, c.ID, collections.WriteParams{Items: items(data...)}); err != nil {
			t.Fatal(err)
		}
	}

	// Only admins set indexes, and only on fields that can have one.
	if _, _, err := e.store.SetIndex(e.ctx, rep, c.ID, "price"); !errors.Is(err, collections.ErrForbidden) {
		t.Fatalf("an author set an index: %v", err)
	}
	for field, want := range map[string]string{"in_stock": "two values", "tags": "list field", "name": "max_length", "nope": "not in the schema"} {
		if _, _, err := e.store.SetIndex(e.ctx, lead, c.ID, field); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("index on %s: %v, want %q", field, err, want)
		}
	}
	for _, f := range []string{"price", "launched", "weight"} {
		x, created, err := e.store.SetIndex(e.ctx, lead, c.ID, f)
		if err != nil || !created || x.State != collections.IndexPending {
			t.Fatalf("index on %s: %+v %v %v", f, x, created, err)
		}
	}
	if x, created, err := e.store.SetIndex(e.ctx, lead, c.ID, "price"); err != nil || created || x.Field != "price" {
		t.Fatalf("asking twice: %+v %v %v", x, created, err)
	}
	if _, _, err := e.store.SetIndex(e.ctx, lead, c.ID, "sku"); err == nil || !strings.Contains(err.Error(), "the most it may have") {
		t.Fatalf("limit per collection: %v", err)
	}

	// The background task builds them.
	if err := e.store.MaintainIndexes(e.ctx); err != nil {
		t.Fatal(err)
	}
	list, err := e.store.Indexes(e.ctx, e.actor(t, "viewer@x.de"), c.ID)
	if err != nil || len(list) != 3 {
		t.Fatalf("indexes: %+v %v", list, err)
	}
	for _, x := range list {
		if x.State != collections.IndexReady || x.ReadyAt == nil || x.Bytes == 0 {
			t.Fatalf("index after the build: %+v", x)
		}
	}
	price, launched, weight := e.indexID(t, "price"), e.indexID(t, "launched"), e.indexID(t, "weight")
	if !e.physical(t, price) || !e.physical(t, launched) || !e.physical(t, weight) {
		t.Fatal("the indexes are not in the database")
	}

	// The planner matches the queries to the indexes.
	uses := func(name string, q collections.Query, id int64) {
		t.Helper()
		plan, err := e.store.ExplainQuery(e.ctx, lead, c.ID, q)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(plan, fmt.Sprintf("collection_field_%d", id)) {
			t.Fatalf("%s does not use the index:\n%s", name, plan)
		}
	}
	gte := func(f string, v any) map[string]any { return map[string]any{f: map[string]any{"gte": v}} }
	uses("a range on a number", collections.Query{Filter: gte("price", 2990)}, price)
	uses("a range on a date", collections.Query{Filter: map[string]any{"launched": map[string]any{"lt": "2001-01-01"}}}, launched)
	uses("an ascending sort", collections.Query{Sort: []collections.SortKey{{Field: "price"}}, Limit: 5}, price)
	uses("a descending sort of a required field", collections.Query{Sort: []collections.SortKey{{Field: "price", Desc: true}}, Limit: 5}, price)
	uses("a descending sort of a field the filter names", collections.Query{Filter: gte("weight", 98), Sort: []collections.SortKey{{Field: "weight", Desc: true}}, Limit: 5}, weight)
	uses("a range inside and/or", collections.Query{Filter: map[string]any{"or": []any{gte("price", 2995), map[string]any{"price": map[string]any{"lt": 3}}}}}, price)

	// The results are those without an index: records without a value come last, and "not" includes them.
	var sorted []collections.Object
	for cursor := ""; ; {
		q, err := e.store.Query(e.ctx, lead, c.ID, collections.Query{Sort: []collections.SortKey{{Field: "weight", Desc: true}}, Limit: 1000, Select: []string{"weight"}, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		sorted = append(sorted, q.Objects...)
		if cursor = q.NextCursor; cursor == "" {
			break
		}
	}
	if len(sorted) != 3000 || sorted[0].Data["weight"] == nil || sorted[1999].Data["weight"] == nil || sorted[2000].Data["weight"] != nil {
		t.Fatalf("descending sort with records without a value: %d records", len(sorted))
	}
	q, err := e.store.Query(e.ctx, lead, c.ID, collections.Query{Filter: map[string]any{"not": gte("weight", 1)}, Count: true, Limit: 1})
	if err != nil || q.Total == nil || *q.Total != 1000+20 { // 1000 without weight, 20 with weight 0 (n%100 == 0 and n%3 != 0)
		t.Fatalf("not around a range: %v %v", q.Total, err)
	}
	q, err = e.store.Query(e.ctx, lead, c.ID, collections.Query{Sort: []collections.SortKey{{Field: "price", Desc: true}}, Limit: 2, Select: []string{"price"}})
	if err != nil || fmt.Sprintf("%v %v", q.Objects[0].Data["price"], q.Objects[1].Data["price"]) != "2999 2998" {
		t.Fatalf("descending sort by price: %+v %v", q.Objects, err)
	}

	// A schema change moves an index with a renamed field, builds it again for another type, and
	// refuses longer texts under the name of an index.
	sc := products()
	sc.Fields[3] = collections.Field{Name: "mass", Type: collections.TypeNumber}
	rep2, err := e.store.ChangeSchema(e.ctx, lead, c.ID, collections.Change{Schema: sc, Renames: map[string]string{"weight": "mass"}}, 0, false)
	if err != nil || !rep2.Applied || !strings.Contains(strings.Join(rep2.Changes, "; "), "index on weight moves to mass") {
		t.Fatalf("rename: %+v %v", rep2, err)
	}
	sc.Fields[4] = collections.Field{Name: "launched", Type: collections.TypeText}
	if _, err := e.store.ChangeSchema(e.ctx, lead, c.ID, collections.Change{Schema: sc}, 0, false); err == nil || !strings.Contains(err.Error(), "has an index") {
		t.Fatalf("longer texts under an index: %v", err)
	}
	sc.Fields[4].MaxLength = 10
	rep2, err = e.store.ChangeSchema(e.ctx, lead, c.ID, collections.Change{Schema: sc}, 0, false)
	if err != nil || !rep2.Applied {
		t.Fatalf("date to short text: %+v %v", rep2, err)
	}
	if err := e.store.MaintainIndexes(e.ctx); err != nil {
		t.Fatal(err)
	}
	if e.physical(t, weight) || !e.physical(t, e.indexID(t, "mass")) || !e.physical(t, e.indexID(t, "launched")) {
		t.Fatal("the indexes did not follow the schema change")
	}

	// Removing one drops it; deleting the collection drops the rest.
	if err := e.store.RemoveIndex(e.ctx, rep, c.ID, "price"); !errors.Is(err, collections.ErrForbidden) {
		t.Fatalf("an author removed an index: %v", err)
	}
	if err := e.store.RemoveIndex(e.ctx, lead, c.ID, "price"); err != nil {
		t.Fatal(err)
	}
	if err := e.store.MaintainIndexes(e.ctx); err != nil {
		t.Fatal(err)
	}
	if e.physical(t, price) {
		t.Fatal("the removed index is still there")
	}
	mass := e.indexID(t, "mass")
	if _, err := e.store.Delete(e.ctx, lead, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.store.MaintainIndexes(e.ctx); err != nil {
		t.Fatal(err)
	}
	if e.physical(t, mass) {
		t.Fatal("the index of the deleted collection is still there")
	}
	var stats int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM pg_statistic_ext WHERE stxname ~ '^collection_field_'`).Scan(&stats); err != nil || stats != 0 {
		t.Fatalf("statistics of indexes left behind: %d %v", stats, err)
	}
}

func TestIndexHints(t *testing.T) {
	e := setup(t, collections.Options{})
	e.store = collections.New(e.pool, e.spaces, e.docs, e.quota, collections.Options{MaxFieldIndexes: 5, OwnerURL: dbtest.OwnerURL(e.pool),
		SlowQuery: time.Nanosecond, HintRecords: 50, HintQueries: 2})
	shop := e.team(t, "shop", false, map[string]authz.Role{"lead@x.de": authz.Admin, "viewer@x.de": authz.Reader})
	lead := e.actor(t, "lead@x.de")
	c, err := e.store.Create(e.ctx, lead, collections.CreateParams{ParentID: shop.ID, Name: "Products", Schema: products()})
	if err != nil {
		t.Fatal(err)
	}
	lead, viewer := e.actor(t, "lead@x.de"), e.actor(t, "viewer@x.de")
	var data []map[string]any
	for i := range 60 {
		data = append(data, map[string]any{"sku": fmt.Sprintf("S-%d", i), "price": i, "weight": i, "in_stock": i%2 == 0})
	}
	if _, err := e.store.Write(e.ctx, lead, c.ID, collections.WriteParams{Items: items(data...)}); err != nil {
		t.Fatal(err)
	}
	// weight > 54 picks out 5 of the 60 records, few enough for an index to pay off.
	ranged := collections.Query{Filter: map[string]any{"weight": map[string]any{"gt": 54}, "in_stock": map[string]any{"eq": true}}}
	// The first slow query is counted, the second brings the hint; eq and yes/no fields never do.
	q, err := e.store.Query(e.ctx, viewer, c.ID, ranged)
	if err != nil || q.IndexHint != nil {
		t.Fatalf("hint after one query: %+v %v", q.IndexHint, err)
	}
	q, err = e.store.Query(e.ctx, viewer, c.ID, ranged)
	if err != nil || q.IndexHint == nil || q.IndexHint.Field != "weight" || q.IndexHint.SlowQueries != 2 || q.IndexHint.Records != 60 {
		t.Fatalf("hint after two queries: %+v %v", q.IndexHint, err)
	}
	ag, err := e.store.Aggregate(e.ctx, viewer, c.ID, collections.Aggregation{Filter: map[string]any{"price": map[string]any{"lte": 4}}})
	if err != nil || ag.IndexHint != nil {
		t.Fatalf("aggregate after one query on price: %+v %v", ag.IndexHint, err)
	}
	// A range that almost every record falls into reads them all, with an index or without: such
	// queries are not counted, however slow, so price gets no second count and no hint.
	for range 2 {
		ag, err = e.store.Aggregate(e.ctx, viewer, c.ID, collections.Aggregation{Filter: map[string]any{"price": map[string]any{"gte": 0}},
			Metrics: []collections.Metric{{Op: "sum", Field: "price"}}})
		if err != nil || ag.IndexHint != nil {
			t.Fatalf("aggregate over all records: %+v %v", ag.IndexHint, err)
		}
	}
	sugg, err := e.store.IndexSuggestions(e.ctx, viewer, c.ID)
	if err != nil || len(sugg) != 1 || sugg[0].Field != "weight" || sugg[0].Action != "add" {
		t.Fatalf("suggestions: %+v %v", sugg, err)
	}
	// Once the index is asked for, the field is no longer suggested.
	if _, _, err := e.store.SetIndex(e.ctx, lead, c.ID, "weight"); err != nil {
		t.Fatal(err)
	}
	if sugg, err = e.store.IndexSuggestions(e.ctx, viewer, c.ID); err != nil || len(sugg) != 0 {
		t.Fatalf("suggestions with the index: %+v %v", sugg, err)
	}
	if q, err = e.store.Query(e.ctx, viewer, c.ID, ranged); err != nil || q.IndexHint != nil {
		t.Fatalf("hint with the index: %+v %v", q.IndexHint, err)
	}
	// Sorting by a field counts without a filter: an index gives the first page in order. With the
	// count from the aggregate above, this one brings the hint on price.
	q, err = e.store.Query(e.ctx, viewer, c.ID, collections.Query{Sort: []collections.SortKey{{Field: "price", Desc: true}}, Limit: 5})
	if err != nil || q.IndexHint == nil || q.IndexHint.Field != "price" || q.IndexHint.SlowQueries != 2 {
		t.Fatalf("hint after sorting: %+v %v", q.IndexHint, err)
	}
	if _, err := e.store.PurgeSlowQueries(e.ctx); err != nil {
		t.Fatal(err)
	}
}

// A query stopped at the time limit is the slowest of all: it counts too, and its error carries the
// hint. A lock on the records holds the query until the limit stops it.
func TestIndexHintOnTimeout(t *testing.T) {
	e := setup(t, collections.Options{})
	e.store = collections.New(e.pool, e.spaces, e.docs, e.quota, collections.Options{MaxFieldIndexes: 5, OwnerURL: dbtest.OwnerURL(e.pool),
		QueryTimeout: 200 * time.Millisecond, SlowQuery: time.Hour, HintRecords: 50, HintQueries: 2})
	shop := e.team(t, "shop", false, map[string]authz.Role{"lead@x.de": authz.Admin})
	lead := e.actor(t, "lead@x.de")
	c, err := e.store.Create(e.ctx, lead, collections.CreateParams{ParentID: shop.ID, Name: "Products", Schema: products()})
	if err != nil {
		t.Fatal(err)
	}
	lead = e.actor(t, "lead@x.de")
	var data []map[string]any
	for i := range 60 {
		data = append(data, map[string]any{"sku": fmt.Sprintf("S-%d", i), "price": i, "weight": i})
	}
	if _, err := e.store.Write(e.ctx, lead, c.ID, collections.WriteParams{Items: items(data...)}); err != nil {
		t.Fatal(err)
	}
	// blocked runs fn while the records are locked; the lock goes after 700 ms, when the query has
	// been stopped and the sample of the hint waits for it.
	blocked := func(fn func() error) error {
		tx, err := e.pool.Begin(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(e.ctx, `LOCK TABLE collection_objects IN ACCESS EXCLUSIVE MODE`); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() {
			time.Sleep(700 * time.Millisecond)
			_ = tx.Rollback(e.ctx)
			close(done)
		}()
		err = fn()
		<-done
		return err
	}
	few := collections.Query{Filter: map[string]any{"weight": map[string]any{"gte": 57}}}
	all := collections.Query{Filter: map[string]any{"price": map[string]any{"gte": 0}}}
	for i, want := range []string{"", "", "weight"} {
		q := few
		if i == 0 {
			q = all // not counted: an index on price would not have helped
		}
		err := blocked(func() error { _, err := e.store.Query(e.ctx, lead, c.ID, q); return err })
		var te *collections.TimeoutError
		if !errors.As(err, &te) || !errors.Is(err, collections.ErrInvalid) || !strings.Contains(err.Error(), "took longer than 200ms") {
			t.Fatalf("query %d: %v", i, err)
		}
		if (want == "") != (te.Hint == nil) || (te.Hint != nil && (te.Hint.Field != want || te.Hint.SlowQueries != 2)) {
			t.Fatalf("query %d: hint %+v, want one on %q", i, te.Hint, want)
		}
	}
	sugg, err := e.store.IndexSuggestions(e.ctx, lead, c.ID)
	if err != nil || len(sugg) != 1 || sugg[0].Field != "weight" {
		t.Fatalf("suggestions after the stopped queries: %+v %v", sugg, err)
	}
}

func TestFieldIndexesSwitchedOff(t *testing.T) {
	e := setup(t, collections.Options{})
	shop := e.team(t, "shop", false, map[string]authz.Role{"lead@x.de": authz.Admin})
	lead := e.actor(t, "lead@x.de")
	c, err := e.store.Create(e.ctx, lead, collections.CreateParams{ParentID: shop.ID, Name: "Products", Schema: products()})
	if err != nil {
		t.Fatal(err)
	}
	lead = e.actor(t, "lead@x.de")
	if _, _, err := e.store.SetIndex(e.ctx, lead, c.ID, "price"); err == nil || !strings.Contains(err.Error(), "switched off") {
		t.Fatalf("index with the limit 0: %v", err)
	}
	// The limit of the instance counts the indexes of all collections.
	e.store = collections.New(e.pool, e.spaces, e.docs, e.quota, collections.Options{MaxFieldIndexes: 5, MaxFieldIndexesTotal: 1})
	if _, _, err := e.store.SetIndex(e.ctx, lead, c.ID, "price"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.store.SetIndex(e.ctx, lead, c.ID, "weight"); !errors.Is(err, collections.ErrQuota) {
		t.Fatalf("limit of the instance: %v", err)
	}
}
