package collections_test

import (
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/collections"
)

// pgx keeps every query as a prepared statement. After five runs Postgres may switch such a statement
// to a generic plan, which knows neither the collection nor the field and so cannot use an index that
// covers one collection or one field. The queries of collections are planned with their values every
// time; this test runs one query often on a single connection and asks Postgres how it was planned.
func TestQueriesArePlannedWithTheirValues(t *testing.T) {
	e := setup(t, collections.Options{})
	cfg := e.pool.Config()
	cfg.MaxConns = 1
	one, err := pgxpool.NewWithConfig(e.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer one.Close()
	store := collections.New(one, e.spaces, e.docs, e.quota, collections.Options{})

	sales := e.team(t, "sales", false, map[string]authz.Role{"lead@x.de": authz.Admin})
	lead := e.actor(t, "lead@x.de")
	c, err := store.Create(e.ctx, lead, collections.CreateParams{ParentID: sales.ID, Name: "Partners", Schema: partners()})
	if err != nil {
		t.Fatal(err)
	}
	lead = e.actor(t, "lead@x.de")
	var data []map[string]any
	for i := range 200 {
		data = append(data, map[string]any{"partner_id": fmt.Sprintf("P-%d", i), "company_name": "Firm", "annual_revenue": i * 1000})
	}
	if _, err := store.Write(e.ctx, lead, c.ID, collections.WriteParams{Items: items(data...)}); err != nil {
		t.Fatal(err)
	}
	for i := range 10 {
		q, err := store.Query(e.ctx, lead, c.ID, collections.Query{
			Filter: map[string]any{"annual_revenue": map[string]any{"gte": i * 10000}},
			Sort:   []collections.SortKey{{Field: "annual_revenue", Desc: true}}, Limit: 5})
		if err != nil || len(q.Objects) != 5 {
			t.Fatalf("query %d: %d records, %v", i, len(q.Objects), err)
		}
	}
	var generic, custom int64
	if err := one.QueryRow(e.ctx, `SELECT COALESCE(sum(generic_plans), 0)::bigint, COALESCE(sum(custom_plans), 0)::bigint
FROM pg_prepared_statements WHERE statement LIKE 'SELECT o.id, o.revision, o.data%ORDER BY%'`).Scan(&generic, &custom); err != nil {
		t.Fatal(err)
	}
	if custom < 10 || generic != 0 {
		t.Fatalf("the page query was planned %d times with its values and %d times generically; want only the former", custom, generic)
	}
}
