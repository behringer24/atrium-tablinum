package collections

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/behringer24/atrium-tablinum/internal/docs"
)

// A filter is a JSON object. Each key is a field name with an object of operators, all of which must
// hold ({"country": {"eq": "DE"}, "revenue": {"gte": 100000}}), or one of "and", "or" (lists of
// filters) and "not" (a filter). Comparisons never match a record that lacks the field; "exists"
// asks for that, and "not" turns a condition into its exact opposite, records without the field
// included.

// Filter operators.
var operators = []string{"eq", "ne", "gt", "gte", "lt", "lte", "in", "exists", "contains"}

const (
	maxFilterDepth = 6
	maxConditions  = 50
	maxInValues    = 1000
	maxSortFields  = 3
	maxGroupFields = 3
	maxMetrics     = 10
	// DefaultPageSize is the page size when a query gives none.
	DefaultPageSize = 50
)

type compiler struct {
	sc    Schema
	args  []any
	conds int
	// fields lists the fields the filter uses, for the report of missing values.
	fields []string
	// negated counts the "not" around the condition being compiled.
	negated int
	// ranged lists the fields compared by range outside any "not": an index on them could serve the query.
	ranged []string
	// uses are those comparisons, one per field object of the filter, so that the hints can tell how
	// many records they pick out (selective in indexes.go).
	uses []rangeUse
}

// rangeUse is one field object of a filter with its range comparisons (gt, gte, lt, lte) outside any
// "not": the part of the filter an index on the field could answer.
type rangeUse struct {
	field string
	ops   map[string]any
}

// rangeOp says whether an operator compares by range.
func rangeOp(op string) bool { return op == "gt" || op == "gte" || op == "lt" || op == "lte" }

func (c *compiler) arg(v any) string {
	c.args = append(c.args, v)
	return "$" + strconv.Itoa(len(c.args))
}

func (c *compiler) useField(name string) {
	if !containsStr(c.fields, name) {
		c.fields = append(c.fields, name)
	}
}

// compile turns a filter into a SQL predicate on collection_objects aliased o.
func (c *compiler) compile(filter any, depth int) (string, error) {
	if depth > maxFilterDepth {
		return "", invalid("the filter is nested too deeply (at most %d levels)", maxFilterDepth)
	}
	m, ok := filter.(map[string]any)
	if !ok {
		return "", invalid("a filter is an object of fields and operators, or and/or/not")
	}
	if len(m) == 0 {
		return "true", nil
	}
	var parts []string
	for _, k := range sortedKeys(m) {
		v := m[k]
		switch k {
		case "and", "or":
			list, ok := v.([]any)
			if !ok || len(list) == 0 {
				return "", invalid("%q takes a list of filters", k)
			}
			var sub []string
			for _, f := range list {
				p, err := c.compile(f, depth+1)
				if err != nil {
					return "", err
				}
				sub = append(sub, p)
			}
			op := " AND "
			if k == "or" {
				op = " OR "
			}
			parts = append(parts, "("+strings.Join(sub, op)+")")
		case "not":
			c.negated++
			p, err := c.compile(v, depth+1)
			c.negated--
			if err != nil {
				return "", err
			}
			parts = append(parts, "(NOT "+p+")")
		default:
			f, ok := c.sc.Field(k)
			if !ok {
				return "", invalid("filter: field %q is not in the schema (describe_collection lists the fields)", k)
			}
			ops, ok := v.(map[string]any)
			if !ok || len(ops) == 0 {
				return "", invalid("filter: field %q takes an object of operators like {\"eq\": ...}", k)
			}
			c.useField(k)
			use := rangeUse{field: f.Name, ops: map[string]any{}}
			for _, op := range sortedKeys(ops) {
				p, err := c.condition(f, op, ops[op])
				if err != nil {
					return "", err
				}
				parts = append(parts, p)
				if rangeOp(op) && c.negated == 0 {
					use.ops[op] = ops[op]
				}
			}
			if len(use.ops) > 0 {
				c.uses = append(c.uses, use)
			}
		}
	}
	return "(" + strings.Join(parts, " AND ") + ")", nil
}

var todayRe = regexp.MustCompile(`^today(?:([+-])(\d{1,5}))?$`)

// filterValue checks a value of a condition against the field. A date field also takes "today",
// "today+90" or "today-30" (days, UTC).
func filterValue(f Field, v any) (any, error) {
	if f.Type == TypeDate {
		if s, ok := v.(string); ok {
			if m := todayRe.FindStringSubmatch(strings.ToLower(strings.TrimSpace(s))); m != nil {
				d := time.Now().UTC()
				if m[2] != "" {
					n, _ := strconv.Atoi(m[2])
					if m[1] == "-" {
						n = -n
					}
					d = d.AddDate(0, 0, n)
				}
				return d.Format("2006-01-02"), nil
			}
		}
	}
	if f.Type == TypeList {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("expects a text")
		}
		return s, nil
	}
	return f.Check(v)
}

// expr is the SQL expression of a field's value, typed for comparisons; an index on the field is built
// on the same expression (valueSQL).
func (c *compiler) expr(f Field) string {
	name := c.arg(f.Name)
	switch f.Type {
	case TypeInteger, TypeNumber:
		return valueSQL(kindNumber, "o.data", name)
	case TypeBoolean:
		return "(o.data->>" + name + ")::boolean"
	}
	return valueSQL(kindText, "o.data", name)
}

// exact makes a condition false instead of unknown where a "not" is around it, so that "not" includes
// the records without a value. Elsewhere unknown and false select alike, and the bare comparison is
// what an index on the field can answer.
func (c *compiler) exact(p string) string {
	if c.negated > 0 {
		return "COALESCE(" + p + ", false)"
	}
	return p
}

// candidates are the fields of a query that an index could serve, among those that can have one:
// compared by range outside any "not", and the first sort field.
func (c *compiler) candidates(sorted string) []string {
	var out []string
	for _, n := range append(append([]string{}, c.ranged...), sorted) {
		f, ok := c.sc.Field(n)
		if !ok || slices.Contains(out, n) {
			continue
		}
		if kind, _ := indexKind(f); kind != "" {
			out = append(out, n)
		}
	}
	return out
}

func (c *compiler) condition(f Field, op string, v any) (string, error) {
	c.conds++
	if c.conds > maxConditions {
		return "", invalid("the filter has more than %d conditions", maxConditions)
	}
	bad := func(msg string) error { return invalid("filter %s.%s: %s", f.Name, op, msg) }
	switch op {
	case "exists":
		b, ok := v.(bool)
		if !ok {
			return "", bad("takes true or false")
		}
		p := "(o.data ? " + c.arg(f.Name) + ")"
		if !b {
			p = "(NOT " + p + ")"
		}
		return p, nil
	case "in":
		list, ok := v.([]any)
		if !ok || len(list) == 0 || len(list) > maxInValues {
			return "", bad(fmt.Sprintf("takes a list of 1 to %d values", maxInValues))
		}
		if f.Type == TypeList || f.Type == TypeBoolean {
			return "", bad("is not available for this type")
		}
		// One containment per value, like eq, so that the index on data finds the records.
		wanted := make([]string, len(list))
		for i, x := range list {
			val, err := filterValue(f, x)
			if err != nil {
				return "", bad(err.Error())
			}
			doc, _ := json.Marshal(map[string]any{f.Name: val})
			wanted[i] = string(doc)
		}
		return "(o.data @> ANY(" + c.arg(wanted) + "::jsonb[]))", nil
	case "contains":
		s, ok := v.(string)
		if !ok || s == "" {
			return "", bad("takes a text")
		}
		switch f.Type {
		case TypeList:
			// Containment of a one-item list, so that the index on data finds the records.
			doc, _ := json.Marshal(map[string]any{f.Name: []string{s}})
			return "(o.data @> " + c.arg(string(doc)) + "::jsonb)", nil
		case TypeText:
			esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
			return c.exact("(o.data->>" + c.arg(f.Name) + ") ILIKE " + c.arg("%"+esc+"%")), nil
		}
		return "", bad("is available for text and list fields")
	case "eq", "ne", "gt", "gte", "lt", "lte":
		if f.Type == TypeList {
			return "", bad("use contains for a list field")
		}
		if f.Type == TypeBoolean && op != "eq" && op != "ne" {
			return "", bad("a yes/no field compares with eq and ne only")
		}
		val, err := filterValue(f, v)
		if err != nil {
			return "", bad(err.Error())
		}
		if op == "eq" {
			// Containment uses the index on data.
			doc, _ := json.Marshal(map[string]any{f.Name: val})
			return "(o.data @> " + c.arg(string(doc)) + "::jsonb)", nil
		}
		sqlOp := map[string]string{"ne": "<>", "gt": ">", "gte": ">=", "lt": "<", "lte": "<="}[op]
		if op != "ne" && c.negated == 0 && !slices.Contains(c.ranged, f.Name) {
			c.ranged = append(c.ranged, f.Name)
		}
		var p string
		switch f.Type {
		case TypeInteger, TypeNumber:
			p = c.expr(f) + " " + sqlOp + " " + c.arg(keyText(val)) + "::numeric"
		case TypeBoolean:
			p = c.expr(f) + " " + sqlOp + " " + c.arg(val)
		default:
			p = c.expr(f) + " " + sqlOp + " " + c.arg(keyText(val))
		}
		return c.exact(p), nil
	}
	return "", invalid("filter: unknown operator %q (use %s)", op, strings.Join(operators, ", "))
}

// SortKey orders a query.
type SortKey struct {
	Field string `json:"field"`
	Desc  bool   `json:"desc,omitempty"`
}

// Query describes a search over the records.
type Query struct {
	Filter map[string]any
	Select []string
	Sort   []SortKey
	Limit  int
	Cursor string
	// Count asks for the exact number of matching records.
	Count bool
	// Extra includes the values kept in extra.
	Extra bool
}

// QueryResult is one page of records.
type QueryResult struct {
	Objects []Object `json:"objects"`
	// Total is the exact number of matching records when it was asked for.
	Total *int `json:"total,omitempty"`
	// NextCursor fetches the next page; empty on the last one.
	NextCursor string `json:"next_cursor,omitempty"`
	// Missing counts, for every field the filter or the sort uses, the records of the collection that
	// have no value in it, and Parked those that keep a value for it in extra. Such records never match
	// a comparison.
	Missing map[string]int `json:"missing,omitempty"`
	Parked  map[string]int `json:"parked,omitempty"`
	// IndexHint says that an index on a field would have made this slow query fast, once such queries
	// recur (indexes.go).
	IndexHint *IndexSuggestion `json:"index_hint,omitempty"`
}

type cursorState struct {
	Offset int    `json:"o"`
	Bind   string `json:"b"`
}

func (s *Store) bindHash(c Collection, a docs.Actor, q Query) string {
	b, _ := json.Marshal([]any{c.ID, a.User.ID, c.Version, q.Filter, q.Sort})
	h := sha256.Sum256(b)
	return base64.RawURLEncoding.EncodeToString(h[:12])
}

func (s *Store) signCursor(st cursorState) string {
	b, _ := json.Marshal(st)
	m := hmac.New(sha256.New, s.cursorKey)
	m.Write(b)
	return base64.RawURLEncoding.EncodeToString(b) + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:16])
}

func (s *Store) readCursor(cur, bind string) (int, error) {
	body, sig, ok := strings.Cut(cur, ".")
	if !ok {
		return 0, invalid("the cursor is not valid; run the query again without it")
	}
	b, err1 := base64.RawURLEncoding.DecodeString(body)
	mac, err2 := base64.RawURLEncoding.DecodeString(sig)
	m := hmac.New(sha256.New, s.cursorKey)
	m.Write(b)
	if err1 != nil || err2 != nil || !hmac.Equal(mac, m.Sum(nil)[:16]) {
		return 0, invalid("the cursor is not valid or has expired; run the query again without it")
	}
	var st cursorState
	if err := json.Unmarshal(b, &st); err != nil || st.Bind != bind || st.Offset < 0 {
		return 0, invalid("the cursor belongs to another query; run the query again without it")
	}
	return st.Offset, nil
}

// readTx runs fn in a read-only transaction with the query time limit.
//
// Every statement in it is planned with its values (plan_cache_mode). pgx keeps each query as a prepared
// statement, and after five runs Postgres may switch it to a generic plan, which knows neither the
// collection nor the field: it estimates a small collection like the whole shared table and cannot use
// an index that covers one collection or one field. Planning each run costs little next to reading
// the records.
func (s *Store) readTx(ctx context.Context, fn func(pgx.Tx) error) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL statement_timeout = %d", s.opt.QueryTimeout.Milliseconds())); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "SET LOCAL plan_cache_mode = force_custom_plan"); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		if strings.Contains(err.Error(), "statement timeout") {
			return &TimeoutError{Limit: s.opt.QueryTimeout}
		}
		return err
	}
	return tx.Commit(ctx)
}

// TimeoutError says that a query took longer than the limit (Options.QueryTimeout). It is an
// ErrInvalid: the caller can narrow the query. Hint is set when an index on a field would make such
// queries fast and they recur (indexes.go).
type TimeoutError struct {
	Limit time.Duration
	Hint  *IndexSuggestion
}

func (e *TimeoutError) Error() string {
	return ErrInvalid.Error() + "\n" + e.Reason()
}

// Reason is the message without the mark of invalid input.
func (e *TimeoutError) Reason() string {
	return fmt.Sprintf("the query took longer than %s; narrow the filter", e.Limit)
}

func (e *TimeoutError) Is(target error) bool { return target == ErrInvalid }

// slowHint counts a query for the hints on indexes when it took longer than Options.SlowQuery or hit
// the time limit (err is a *TimeoutError), and returns the hint when one is due. The hint of a query
// that hit the limit also goes into its error, because the slowest queries are the ones an index
// helps most. Other errors count nothing.
func (s *Store) slowHint(ctx context.Context, c Collection, cp *compiler, sorted string, start time.Time, err error) *IndexSuggestion {
	if s.opt.MaxFieldIndexes <= 0 {
		return nil
	}
	took := time.Since(start)
	var te *TimeoutError
	timedOut := errors.As(err, &te)
	if (err != nil && !timedOut) || (!timedOut && took < s.opt.SlowQuery) {
		return nil
	}
	hint := s.slowQuery(ctx, c, cp, sorted, took)
	if timedOut {
		te.Hint = hint
	}
	return hint
}

// page is a compiled query for one page of records.
type page struct {
	sql, where string
	args       []any
	whereArgs  int // the parameters of where; the sort adds more that only the page query uses
	cp         *compiler
	sorted     string // the first sort field
	sel        []string
	limit      int
	offset     int
	bind       string
}

// selection is the compiled filter, order and fields of a query, shared by its pages and by an export
// (export.go).
type selection struct {
	where     string
	order     []string
	args      []any
	whereArgs int // the parameters of where; the order adds more
	cp        *compiler
	sorted    string // the first sort field
	sel       []string
}

// planSelection compiles the filter, the order and the chosen fields of a query on the collection. The
// order ends with the record ID, so that it is stable.
func planSelection(c Collection, filter map[string]any, sort []SortKey, fields []string) (selection, error) {
	cp := &compiler{sc: c.Schema}
	cp.arg(c.ID)
	p := selection{cp: cp, where: "o.collection_id = $1"}
	if len(filter) > 0 {
		cond, err := cp.compile(filter, 0)
		if err != nil {
			return selection{}, err
		}
		p.where += " AND " + cond
	}
	p.whereArgs = len(cp.args)
	if len(sort) > maxSortFields {
		return selection{}, invalid("sort by at most %d fields", maxSortFields)
	}
	for i, sk := range sort {
		f, ok := c.Schema.Field(sk.Field)
		if !ok {
			return selection{}, invalid("sort: field %q is not in the schema", sk.Field)
		}
		if f.Type == TypeList {
			return selection{}, invalid("sort: a list field cannot be sorted")
		}
		cp.useField(f.Name)
		if i == 0 {
			p.sorted = f.Name
		}
		// Records without a value come last either way. An index read backwards gives them first, so
		// where no matching record can lack the value (a required field, or one the filter names at its
		// top level, which keeps either only records with a value or only those without), the order is
		// written so that the index serves it.
		dir := " ASC NULLS LAST"
		if sk.Desc {
			dir = " DESC NULLS LAST"
			if _, named := filter[f.Name]; f.Required || named {
				dir = " DESC"
			}
		}
		p.order = append(p.order, cp.expr(f)+dir)
	}
	p.order = append(p.order, "o.id")
	for _, n := range fields {
		if _, ok := c.Schema.Field(n); !ok {
			return selection{}, invalid("select: field %q is not in the schema", n)
		}
		if !slices.Contains(p.sel, n) {
			p.sel = append(p.sel, n)
		}
	}
	p.args = cp.args
	return p, nil
}

// planPage compiles a query for one page of records of the collection.
func (s *Store) planPage(c Collection, a docs.Actor, q Query) (page, error) {
	ps, err := planSelection(c, q.Filter, q.Sort, q.Select)
	if err != nil {
		return page{}, err
	}
	p := page{cp: ps.cp, where: ps.where, args: ps.args, whereArgs: ps.whereArgs, sorted: ps.sorted, sel: ps.sel}
	p.limit = q.Limit
	if p.limit <= 0 {
		p.limit = DefaultPageSize
	}
	p.limit = min(p.limit, s.opt.MaxPageSize)
	p.bind = s.bindHash(c, a, q)
	if q.Cursor != "" {
		var err error
		if p.offset, err = s.readCursor(q.Cursor, p.bind); err != nil {
			return page{}, err
		}
	}
	p.sql = `SELECT o.id, o.revision, o.data, o.extra, o.updated_at FROM collection_objects o WHERE ` + p.where +
		` ORDER BY ` + strings.Join(ps.order, ", ") + fmt.Sprintf(" LIMIT %d OFFSET %d", p.limit+1, p.offset)
	return p, nil
}

// Query returns matching records, a page at a time.
func (s *Store) Query(ctx context.Context, a docs.Actor, id uuid.UUID, q Query) (QueryResult, error) {
	c, err := s.Get(ctx, a, id)
	if err != nil {
		return QueryResult{}, err
	}
	p, err := s.planPage(c, a, q)
	if err != nil {
		return QueryResult{}, err
	}
	limit := p.limit
	res := QueryResult{Objects: []Object{}}
	start := time.Now()
	err = s.readTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, p.sql, p.args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var (
				o           Object
				oid         uuid.UUID
				data, extra []byte
			)
			if err := rows.Scan(&oid, &o.Revision, &data, &extra, &o.UpdatedAt); err != nil {
				rows.Close()
				return err
			}
			o.ID = oid.String()
			if o.Data, err = decodeData(data); err != nil {
				rows.Close()
				return err
			}
			if len(p.sel) > 0 {
				picked := map[string]any{}
				for _, n := range p.sel {
					if v, ok := o.Data[n]; ok {
						picked[n] = v
					}
				}
				o.Data = picked
			}
			if q.Extra {
				if o.Extra, err = decodeExtra(extra); err != nil {
					rows.Close()
					return err
				}
				if len(o.Extra) == 0 {
					o.Extra = nil
				}
			}
			res.Objects = append(res.Objects, o)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(res.Objects) > limit {
			res.Objects = res.Objects[:limit]
			res.NextCursor = s.signCursor(cursorState{Offset: p.offset + limit, Bind: p.bind})
		}
		if q.Count {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM collection_objects o WHERE `+p.where, p.args[:p.whereArgs]...).Scan(&n); err != nil {
				return err
			}
			res.Total = &n
		}
		if len(p.cp.fields) > 0 {
			res.Missing, res.Parked, err = missingValues(ctx, tx, c.ID, p.cp.fields)
		}
		return err
	})
	hint := s.slowHint(ctx, c, p.cp, p.sorted, start, err)
	if err != nil {
		return QueryResult{}, err
	}
	res.IndexHint = hint
	return res, nil
}

// missingValues counts per field the records without a value and those with one parked in extra, from
// the counts the database keeps (counts.go), so that a selective query does not read every record.
func missingValues(ctx context.Context, tx pgx.Tx, id uuid.UUID, fields []string) (map[string]int, map[string]int, error) {
	c, err := loadCounts(ctx, tx, id)
	if err != nil {
		return nil, nil, err
	}
	missing, parked := c.missing(fields)
	return missing, parked, nil
}

// Metric is one aggregate.
type Metric struct {
	Op    string `json:"op"` // count, count_distinct, sum, avg, min, max
	Field string `json:"field,omitempty"`
}

// Aggregation groups the matching records.
type Aggregation struct {
	Filter  map[string]any
	GroupBy []string
	Metrics []Metric
	// SortBy orders the groups by a metric name ("count", "sum_revenue") or a group field; Desc reverses.
	SortBy string
	Desc   bool
	Limit  int
}

// Group is one group of an aggregation. Key is empty when the query has no group_by. Metrics holds
// exact decimals as text, so that no rounding of the client changes them.
type Group struct {
	Key     map[string]any `json:"key,omitempty"`
	Count   int            `json:"count"`
	Metrics map[string]any `json:"metrics,omitempty"`
	// Values counts per metric name the records of the group that had a value for it (the others are
	// left out of the metric). It does not hold the values of the group fields; those are in Key.
	Values map[string]int `json:"values,omitempty"`
}

// AggregationResult holds the groups.
type AggregationResult struct {
	Groups []Group `json:"groups"`
	// Truncated is set when there were more groups than the limit.
	Truncated bool             `json:"truncated,omitempty"`
	Missing   map[string]int   `json:"missing,omitempty"`
	Parked    map[string]int   `json:"parked,omitempty"`
	IndexHint *IndexSuggestion `json:"index_hint,omitempty"`
}

// Aggregate counts, sums and averages over the matching records, in groups.
func (s *Store) Aggregate(ctx context.Context, a docs.Actor, id uuid.UUID, q Aggregation) (AggregationResult, error) {
	c, err := s.Get(ctx, a, id)
	if err != nil {
		return AggregationResult{}, err
	}
	cp := &compiler{sc: c.Schema}
	cp.arg(c.ID)
	where := "o.collection_id = $1"
	if len(q.Filter) > 0 {
		p, err := cp.compile(q.Filter, 0)
		if err != nil {
			return AggregationResult{}, err
		}
		where += " AND " + p
	}
	if len(q.GroupBy) > maxGroupFields {
		return AggregationResult{}, invalid("group by at most %d fields", maxGroupFields)
	}
	if len(q.Metrics) > maxMetrics {
		return AggregationResult{}, invalid("at most %d metrics", maxMetrics)
	}
	var selects, groups []string
	sortable := map[string]string{"count": "count(*)"}
	for _, g := range q.GroupBy {
		f, ok := c.Schema.Field(g)
		if !ok {
			return AggregationResult{}, invalid("group_by: field %q is not in the schema", g)
		}
		if f.Type == TypeList {
			return AggregationResult{}, invalid("group_by: a list field cannot be grouped")
		}
		cp.useField(g)
		e := "(o.data->>" + cp.arg(g) + ")"
		groups = append(groups, e)
		selects = append(selects, e)
		if f.Type == TypeInteger || f.Type == TypeNumber {
			sortable[g] = e + "::numeric"
		} else {
			sortable[g] = e
		}
	}
	selects = append(selects, "count(*)")
	type metricCol struct {
		name string
	}
	var mcols []metricCol
	for _, m := range q.Metrics {
		op := strings.ToLower(strings.TrimSpace(m.Op))
		if op == "count" && m.Field == "" {
			continue // always there
		}
		f, ok := c.Schema.Field(m.Field)
		if !ok {
			return AggregationResult{}, invalid("metric %s: field %q is not in the schema", op, m.Field)
		}
		cp.useField(f.Name)
		raw := "(o.data->>" + cp.arg(f.Name) + ")"
		numeric := f.Type == TypeInteger || f.Type == TypeNumber
		var e string
		switch op {
		case "count":
			e = "count(" + raw + ")"
		case "count_distinct":
			e = "count(DISTINCT " + raw + ")"
		case "sum", "avg":
			if !numeric {
				return AggregationResult{}, invalid("metric %s: field %q is not a number", op, f.Name)
			}
			e = op + "(" + raw + "::numeric)"
			if op == "avg" {
				e = "round(avg(" + raw + "::numeric), 6)"
			}
		case "min", "max":
			switch {
			case numeric:
				e = op + "(" + raw + "::numeric)"
			case f.Type == TypeDate || f.Type == TypeText || f.Type == TypeChoice:
				e = op + "(" + raw + ")"
			default:
				return AggregationResult{}, invalid("metric %s: not available for %s fields", op, f.Type)
			}
		default:
			return AggregationResult{}, invalid("metric: op must be count, count_distinct, sum, avg, min or max")
		}
		name := op + "_" + f.Name
		mcols = append(mcols, metricCol{name})
		sortable[name] = e
		selects = append(selects, e+"::text", "count("+raw+")")
	}
	orderBy := ""
	if q.SortBy != "" {
		e, ok := sortable[q.SortBy]
		if !ok {
			return AggregationResult{}, invalid("sort_by: use count, a metric name like sum_revenue, or a group field")
		}
		dir := " ASC"
		if q.Desc {
			dir = " DESC"
		}
		orderBy = " ORDER BY " + e + dir + " NULLS LAST"
	} else if len(groups) > 0 {
		orderBy = " ORDER BY " + strings.Join(groups, ", ")
	}
	limit := q.Limit
	if limit <= 0 || limit > s.opt.MaxGroups {
		limit = s.opt.MaxGroups
	}
	sql := `SELECT ` + strings.Join(selects, ", ") + ` FROM collection_objects o WHERE ` + where
	if len(groups) > 0 {
		sql += ` GROUP BY ` + strings.Join(groups, ", ")
	}
	sql += orderBy + fmt.Sprintf(" LIMIT %d", limit+1)
	res := AggregationResult{Groups: []Group{}}
	start := time.Now()
	err = s.readTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sql, cp.args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			vals := make([]any, len(selects))
			gv := make([]*string, len(groups))
			var count int
			mv := make([]*string, len(mcols))
			mn := make([]int, len(mcols))
			i := 0
			for j := range groups {
				vals[i] = &gv[j]
				i++
			}
			vals[i] = &count
			i++
			for j := range mcols {
				vals[i] = &mv[j]
				vals[i+1] = &mn[j]
				i += 2
			}
			if err := rows.Scan(vals...); err != nil {
				rows.Close()
				return err
			}
			g := Group{Count: count}
			if len(groups) > 0 {
				g.Key = map[string]any{}
				for j, name := range q.GroupBy {
					if gv[j] == nil {
						g.Key[name] = nil
					} else {
						g.Key[name] = *gv[j]
					}
				}
			}
			if len(mcols) > 0 {
				g.Metrics, g.Values = map[string]any{}, map[string]int{}
				for j, m := range mcols {
					if mv[j] == nil {
						g.Metrics[m.name] = nil
					} else {
						g.Metrics[m.name] = *mv[j]
					}
					g.Values[m.name] = mn[j]
				}
			}
			res.Groups = append(res.Groups, g)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(res.Groups) > limit {
			res.Groups, res.Truncated = res.Groups[:limit], true
		}
		if len(cp.fields) > 0 {
			res.Missing, res.Parked, err = missingValues(ctx, tx, c.ID, cp.fields)
		}
		return err
	})
	hint := s.slowHint(ctx, c, cp, "", start, err)
	if err != nil {
		return AggregationResult{}, err
	}
	res.IndexHint = hint
	return res, nil
}

// Stats describe the state of a collection's records.
type Stats struct {
	Objects int `json:"objects"`
	// WithExtra counts the records that keep values in extra; ExtraFields the most frequent names there.
	WithExtra   int            `json:"with_extra"`
	ExtraFields map[string]int `json:"extra_fields,omitempty"`
	LastChange  *time.Time     `json:"last_change,omitempty"`
}

// Stats counts the records of a collection and what waits in extra.
func (s *Store) Stats(ctx context.Context, a docs.Actor, id uuid.UUID) (Stats, error) {
	c, err := s.Get(ctx, a, id)
	if err != nil {
		return Stats{}, err
	}
	var st Stats
	err = s.readTx(ctx, func(tx pgx.Tx) error {
		cn, err := loadCounts(ctx, tx, c.ID)
		if err != nil {
			return err
		}
		st.Objects, st.WithExtra, st.ExtraFields = cn.Objects, cn.WithExtra, cn.topExtra(20)
		// Alone in its query, max() reads one entry of the index on (collection_id, updated_at).
		return tx.QueryRow(ctx, `SELECT max(updated_at) FROM collection_objects WHERE collection_id = $1`, c.ID).Scan(&st.LastChange)
	})
	return st, err
}

// GetObjects returns records by their ids or keys.
func (s *Store) GetObjects(ctx context.Context, a docs.Actor, id uuid.UUID, ids []uuid.UUID, keys []map[string]any) ([]Object, error) {
	c, err := s.Get(ctx, a, id)
	if err != nil {
		return nil, err
	}
	var ks []string
	for _, kd := range keys {
		data := map[string]any{}
		if refused, _ := c.Schema.applyPatch(data, map[string]ExtraValue{}, kd, patchOpts{}); len(refused) > 0 {
			return nil, invalid("key: %s", joinProblems(refused))
		}
		k, ok, err := c.Schema.KeyOf(data)
		if !ok {
			return nil, invalid("this collection has no key; find records by their id or with a filter")
		}
		if err != nil {
			return nil, invalid("%v", err)
		}
		ks = append(ks, k)
	}
	if len(ids)+len(ks) > 100 {
		return nil, invalid("at most 100 records at once")
	}
	var out []Object
	err = s.readTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT o.id, o.revision, o.data, o.extra, o.updated_at FROM collection_objects o
WHERE o.collection_id = $1 AND (o.id = ANY($2::uuid[]) OR o.key = ANY($3::text[])) ORDER BY o.id`, c.ID, nonNil(ids), nonNilStr(ks))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				o           Object
				oid         uuid.UUID
				data, extra []byte
			)
			if err := rows.Scan(&oid, &o.Revision, &data, &extra, &o.UpdatedAt); err != nil {
				return err
			}
			o.ID = oid.String()
			if o.Data, err = decodeData(data); err != nil {
				return err
			}
			if o.Extra, err = decodeExtra(extra); err != nil {
				return err
			}
			if len(o.Extra) == 0 {
				o.Extra = nil
			}
			out = append(out, o)
		}
		return rows.Err()
	})
	return out, err
}
