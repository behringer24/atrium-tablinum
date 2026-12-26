package collections_test

import (
	"testing"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/collections"
)

// hostile are texts that would change a statement if one of them reached the SQL instead of a parameter.
var hostile = []string{
	`'`, `''`, `"`, `\`, `\'`, `$1`, `$$`, `;`, `--`, `/*`, `%`, `_`, `{}`, `[]`, `null'`,
	`' OR '1'='1`, `') OR true --`, `x'; DROP TABLE collection_objects; --`, `"}'::jsonb OR true --`, `","partner_id":"P1`,
	`partner_id' OR true --`, `partner_id") OR (true`, `data->>'partner_id'`, `count(*)`, `o.id; SELECT 1`, `company_name DESC, (SELECT 1)`,
}

// Values are parameters, and names are only those of the schema: no text a caller writes becomes a part of a statement.
func TestHostileTextsStayValues(t *testing.T) {
	e := setup(t, collections.Options{})
	team := e.team(t, "sales", false, map[string]authz.Role{"ada@x.de": authz.Admin})
	ada := e.actor(t, "ada@x.de")
	c, err := e.store.Create(e.ctx, ada, collections.CreateParams{ParentID: team.ID, Slug: "partners", Name: "Partners", Schema: partners()})
	if err != nil {
		t.Fatal(err)
	}
	ada = e.actor(t, "ada@x.de")
	data := []map[string]any{{"partner_id": "P1", "company_name": "Harmless"}}
	for i, h := range hostile {
		data = append(data, map[string]any{"partner_id": "H" + string(rune('A'+i)), "company_name": h, "products": []any{h}})
	}
	if _, err := e.store.Write(e.ctx, ada, c.ID, collections.WriteParams{Items: items(data...)}); err != nil {
		t.Fatal(err)
	}
	all := len(data)
	query := func(q collections.Query) (int, error) {
		q.Count = true
		r, err := e.store.Query(e.ctx, ada, c.ID, q)
		if err != nil {
			return 0, err
		}
		return *r.Total, nil
	}
	for _, h := range hostile {
		for op, filter := range map[string]map[string]any{
			"eq":        {"company_name": map[string]any{"eq": h}},
			"in":        {"company_name": map[string]any{"in": []any{h}}},
			"list":      {"products": map[string]any{"contains": h}},
			"not other": {"not": map[string]any{"company_name": map[string]any{"ne": h}}},
		} {
			if n, err := query(collections.Query{Filter: filter}); err != nil || n != 1 {
				t.Errorf("%s %q: %d records, %v, want the one with this value", op, h, n, err)
			}
		}
		// contains takes % and _ as they are, not as wildcards
		if n, err := query(collections.Query{Filter: map[string]any{"company_name": map[string]any{"contains": h}}}); err != nil || n < 1 || n >= all {
			t.Errorf("contains %q: %d of %d records, %v", h, n, all, err)
		}
		for name, q := range map[string]collections.Query{
			"field":    {Filter: map[string]any{h: map[string]any{"eq": "x"}}},
			"operator": {Filter: map[string]any{"company_name": map[string]any{h: "x"}}},
			"sort":     {Sort: []collections.SortKey{{Field: h}}},
			"select":   {Select: []string{h}},
			"cursor":   {Cursor: h},
			"number":   {Filter: map[string]any{"annual_revenue": map[string]any{"gt": h}}},
			"date":     {Filter: map[string]any{"contract_end": map[string]any{"gt": h}}},
		} {
			if _, err := query(q); err == nil {
				t.Errorf("%s %q was accepted", name, h)
			}
		}
		for name, a := range map[string]collections.Aggregation{
			"group":        {GroupBy: []string{h}},
			"metric":       {Metrics: []collections.Metric{{Op: h, Field: "annual_revenue"}}},
			"metric field": {Metrics: []collections.Metric{{Op: "sum", Field: h}}},
			"sort":         {SortBy: h},
		} {
			if _, err := e.store.Aggregate(e.ctx, ada, c.ID, a); err == nil {
				t.Errorf("aggregate, %s %q was accepted", name, h)
			}
		}
		if _, err := e.store.Create(e.ctx, ada, collections.CreateParams{ParentID: team.ID, Slug: "other", Name: "Other",
			Schema: collections.Schema{Fields: []collections.Field{{Name: h, Type: collections.TypeText}}}}); err == nil {
			t.Errorf("a field named %q was accepted", h)
		}
	}
	if n, err := query(collections.Query{}); err != nil || n != all {
		t.Fatalf("%d records afterwards, %v, want %d", n, err, all)
	}
}
