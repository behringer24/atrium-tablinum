// Package maintenance finds tables and indexes that take far more room than their rows justify and rebuilds them on
// request of an instance admin (admin_maintenance, docs/design/maintenance.md).
//
// Postgres reuses the room of deleted rows but gives no file space back, and an index shrinks only when it is rebuilt.
// After a big import that is deleted again the files keep their peak size. Nothing here runs by itself: a plan only
// reads the catalogue, and a run needs a confirmation, is queued in maintenance_runs and taken by a background task.
package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/behringer24/atrium-tablinum/internal/audit"
	"github.com/behringer24/atrium-tablinum/internal/storage"
)

const (
	// ModeReindex rebuilds an index without blocking readers and writers; ModeRewrite rewrites a table under a lock.
	ModeReindex = "reindex"
	ModeRewrite = "rewrite"

	// MaxObjects is how many objects one run takes.
	MaxObjects = 50

	// An index is a candidate from minBytes on when it is indexFactor times as large as the heap of its table; a table
	// when its heap is at least minBytes and holds fewer than one live row per rowBytes (long texts live in TOAST,
	// outside the heap, so wide rows do not count). These fit the case the design note starts from and are constants
	// until a real instance shows a need to change them.
	minBytes    = int64(8) << 20
	indexFactor = 5
	rowBytes    = 2048
	// floorBytes is what a rebuilt object is assumed to need at least, so that the expected gain is an upper bound.
	floorBytes = int64(1) << 20

	lockTimeout = "5s"
	keepRuns    = 50

	// States of a run and of an object in it.
	StateQueued  = "queued"
	StateRunning = "running"
	StateDone    = "done"
	StatePartly  = "partly"
	StateFailed  = "failed"
	StateSkipped = "skipped"
)

// Refusal is a reason to refuse that the instance admin can act on; the tool shows its text.
type Refusal struct{ Msg string }

func (r *Refusal) Error() string { return r.Msg }

func refuse(format string, a ...any) error { return &Refusal{Msg: fmt.Sprintf(format, a...)} }

// Options are what the service needs from the configuration.
type Options struct {
	// OwnerURL is the account that owns the schema (database.migration_url); empty when the server runs with one account.
	OwnerURL string
	// AllowRewrite allows ModeRewrite (maintenance.allow_rewrite).
	AllowRewrite bool
	// DiskPaths are the disks to look at for free room (storage.disk_paths); empty = the one the server runs on.
	DiskPaths []string
	// WarnFreeBytes is kept free on top of what a rebuild needs (storage.warn_free_gb).
	WarnFreeBytes uint64
}

// Service plans and runs rebuilds.
type Service struct {
	pool    *pgxpool.Pool
	opt     Options
	started time.Time
}

// New returns the service. A run that was under way when an earlier process stopped is marked failed by the first
// tick of RunQueued.
func New(pool *pgxpool.Pool, opt Options) *Service {
	return &Service{pool: pool, opt: opt, started: time.Now()}
}

// Candidate is a table or an index worth rebuilding.
type Candidate struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"` // table | index
	Table string `json:"table"`
	// Mode is how it is rebuilt: reindex for an index, rewrite for a table.
	Mode string `json:"mode"`
	// Bytes is the size now (an index; a table with its indexes and TOAST), Rows the live rows the catalogue knows.
	Bytes  int64  `json:"bytes"`
	Rows   int64  `json:"rows"`
	Gain   int64  `json:"expected_gain_bytes"`
	Reason string `json:"reason"`
}

// Plan is what could be rebuilt and what stands in the way.
type Plan struct {
	Candidates []Candidate
	// Gain is the sum of the expected gains, an upper bound.
	Gain int64
	// FreeBytes is the least free room of the disks that could be read; DiskKnown is false when none could.
	FreeBytes uint64
	DiskKnown bool
	// Invalid are indexes that an interrupted concurrent rebuild left behind; the next run removes them.
	Invalid      []string
	AllowRewrite bool
	// OwnerAccount says that a separate account (database.migration_url) does the work.
	OwnerAccount bool
}

const candidateSQL = `
SELECT ic.relname, tc.relname, pg_relation_size(ic.oid), pg_relation_size(tc.oid),
       GREATEST(COALESCE(st.n_live_tup, 0), tc.reltuples::bigint, 0)
FROM pg_index i
JOIN pg_class ic ON ic.oid = i.indexrelid
JOIN pg_class tc ON tc.oid = i.indrelid
JOIN pg_namespace n ON n.oid = tc.relnamespace
LEFT JOIN pg_stat_user_tables st ON st.relid = tc.oid
WHERE n.nspname = 'public' AND tc.relkind = 'r' AND i.indisvalid AND NOT i.indisexclusion
  AND pg_relation_size(ic.oid) >= $1 AND pg_relation_size(ic.oid) >= $2 * pg_relation_size(tc.oid)
ORDER BY pg_relation_size(ic.oid) DESC, ic.relname`

const tableSQL = `
SELECT tc.relname, pg_total_relation_size(tc.oid), pg_relation_size(tc.oid),
       GREATEST(COALESCE(st.n_live_tup, 0), tc.reltuples::bigint, 0)
FROM pg_class tc
JOIN pg_namespace n ON n.oid = tc.relnamespace
LEFT JOIN pg_stat_user_tables st ON st.relid = tc.oid
WHERE n.nspname = 'public' AND tc.relkind = 'r' AND pg_relation_size(tc.oid) >= $1
  AND pg_relation_size(tc.oid) >= $2 * GREATEST(COALESCE(st.n_live_tup, 0), tc.reltuples::bigint, 1)
ORDER BY pg_total_relation_size(tc.oid) DESC, tc.relname`

const invalidSQL = `
SELECT ic.relname
FROM pg_index i
JOIN pg_class ic ON ic.oid = i.indexrelid
JOIN pg_class tc ON tc.oid = i.indrelid
JOIN pg_namespace n ON n.oid = tc.relnamespace
WHERE n.nspname = 'public' AND NOT i.indisvalid AND ic.relname ~ '_ccnew[0-9]*$'
  AND NOT EXISTS (SELECT 1 FROM pg_stat_progress_create_index p WHERE p.index_relid = ic.oid)
ORDER BY ic.relname`

// Plan reads the catalogue (no row is read, like the size in the daily report) and lists what is far larger than
// its rows justify. A GIN index may be larger than its table without being bloated, so these are candidates; the
// expected gain is an upper bound and the answer after a run is what counts.
func (s *Service) Plan(ctx context.Context) (Plan, error) {
	p := Plan{AllowRewrite: s.opt.AllowRewrite, OwnerAccount: s.opt.OwnerURL != ""}
	rows, err := s.pool.Query(ctx, candidateSQL, minBytes, indexFactor)
	if err != nil {
		return p, err
	}
	for rows.Next() {
		var c Candidate
		var heap int64
		if err := rows.Scan(&c.Name, &c.Table, &c.Bytes, &heap, &c.Rows); err != nil {
			rows.Close()
			return p, err
		}
		c.Kind, c.Mode = "index", ModeReindex
		c.Gain = gain(c.Bytes, heap)
		c.Reason = fmt.Sprintf("the index takes %s for a table of %s", storage.Format(c.Bytes), storage.Format(heap))
		p.Candidates = append(p.Candidates, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return p, err
	}
	rows, err = s.pool.Query(ctx, tableSQL, minBytes, rowBytes)
	if err != nil {
		return p, err
	}
	for rows.Next() {
		var c Candidate
		var heap int64
		if err := rows.Scan(&c.Name, &c.Bytes, &heap, &c.Rows); err != nil {
			rows.Close()
			return p, err
		}
		c.Kind, c.Mode, c.Table = "table", ModeRewrite, c.Name
		c.Gain = gain(c.Bytes, 0)
		c.Reason = fmt.Sprintf("the table takes %s for about %d live rows", storage.Format(heap), c.Rows)
		p.Candidates = append(p.Candidates, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return p, err
	}
	sort.SliceStable(p.Candidates, func(i, j int) bool { return p.Candidates[i].Gain > p.Candidates[j].Gain })
	for _, c := range p.Candidates {
		p.Gain += c.Gain
	}
	if p.Invalid, err = s.invalid(ctx); err != nil {
		return p, err
	}
	p.FreeBytes, p.DiskKnown = s.freeBytes()
	return p, nil
}

// gain is the room a rebuild may give back at most: the size minus what the object needs at least.
func gain(bytes, heap int64) int64 {
	floor := floorBytes
	if heap > floor {
		floor = heap
	}
	if bytes <= floor {
		return 0
	}
	return bytes - floor
}

func (s *Service) invalid(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, invalidSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// freeBytes is the least free room of the disks the server can read. A database on another host is not visible
// from here, so the check only covers the disks named in the configuration (storage.disk_paths).
func (s *Service) freeBytes() (uint64, bool) {
	paths := s.opt.DiskPaths
	if len(paths) == 0 {
		paths = storage.DefaultPaths()
	}
	var least uint64
	known := false
	for _, d := range storage.Disks(paths) {
		if d.Err != "" || d.TotalBytes == 0 {
			continue
		}
		if !known || d.FreeBytes < least {
			least = d.FreeBytes
		}
		known = true
	}
	return least, known
}

// Selection is what a run would rebuild, checked and ready to be queued.
type Selection struct {
	Mode    string
	Objects []Candidate
	// Bytes is their size now, Gain the expected gain (an upper bound).
	Bytes, Gain int64
	// NeedBytes is the room the biggest of them needs while it is rebuilt (objects are rebuilt one after the other).
	NeedBytes int64
	FreeBytes uint64
	DiskKnown bool
}

// Prepare checks a request: the mode, that every name is in a fresh plan and fits the mode, that the account may
// rebuild them and that the disks have the room. Nothing is changed. names empty = every candidate of the mode.
func (s *Service) Prepare(ctx context.Context, mode string, names []string) (Selection, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = ModeReindex
	}
	if mode != ModeReindex && mode != ModeRewrite {
		return Selection{}, refuse("mode must be reindex or rewrite.")
	}
	if mode == ModeRewrite && !s.opt.AllowRewrite {
		return Selection{}, refuse("Rewriting a table locks it while it runs and is switched off on this instance (maintenance.allow_rewrite in config.yaml). " +
			"Rebuilding indexes (mode=reindex) does not block anybody.")
	}
	plan, err := s.Plan(ctx)
	if err != nil {
		return Selection{}, err
	}
	byName := map[string]Candidate{}
	for _, c := range plan.Candidates {
		byName[c.Name] = c
	}
	sel := Selection{Mode: mode, FreeBytes: plan.FreeBytes, DiskKnown: plan.DiskKnown}
	if len(names) == 0 {
		for _, c := range plan.Candidates {
			if c.Mode == mode {
				sel.Objects = append(sel.Objects, c)
			}
		}
	}
	seen := map[string]bool{}
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		c, ok := byName[n]
		switch {
		case !ok:
			return Selection{}, refuse("%q is not in the plan: only what admin_maintenance action=plan lists can be rebuilt.", n)
		case c.Mode != mode:
			return Selection{}, refuse("%q is a %s and is rebuilt with mode=%s, not %s.", n, c.Kind, c.Mode, mode)
		}
		sel.Objects = append(sel.Objects, c)
	}
	if len(sel.Objects) == 0 {
		return Selection{}, refuse("Nothing to rebuild with mode=%s: the plan lists no object for it.", mode)
	}
	if len(sel.Objects) > MaxObjects {
		return Selection{}, refuse("A run takes at most %d objects; name fewer.", MaxObjects)
	}
	sort.SliceStable(sel.Objects, func(i, j int) bool { return sel.Objects[i].Bytes < sel.Objects[j].Bytes })
	for _, c := range sel.Objects {
		sel.Bytes += c.Bytes
		sel.Gain += c.Gain
		if c.Bytes > sel.NeedBytes {
			sel.NeedBytes = c.Bytes
		}
	}
	if sel.DiskKnown && sel.FreeBytes < uint64(sel.NeedBytes)+s.opt.WarnFreeBytes {
		return Selection{}, refuse("Not enough free room: the biggest object needs about %s while it is rebuilt, plus the %s kept free (storage.warn_free_gb), and the disk has %s.",
			storage.Format(sel.NeedBytes), storage.Format(int64(s.opt.WarnFreeBytes)), storage.Format(int64(sel.FreeBytes)))
	}
	if err := s.checkOwner(ctx, sel.Objects); err != nil {
		return Selection{}, err
	}
	return sel, nil
}

// checkOwner refuses when the account that would do the work owns none of the objects, so that nothing is queued that
// cannot run.
func (s *Service) checkOwner(ctx context.Context, objects []Candidate) error {
	conn, release, err := s.ownerConn(ctx)
	if err != nil {
		return refuse("The account that rebuilds could not connect: %v", err)
	}
	defer release()
	for _, c := range objects {
		var owns bool
		err := conn.QueryRow(ctx, `SELECT pg_has_role(current_user, c.relowner, 'MEMBER') FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public' AND c.relname = $1`, c.Name).Scan(&owns)
		if errors.Is(err, pgx.ErrNoRows) {
			return refuse("%q does not exist any more.", c.Name)
		}
		if err != nil {
			return err
		}
		if !owns {
			return refuse("The database account does not own %q and may not rebuild it (a managed database service often keeps this right). Nothing was changed.", c.Name)
		}
	}
	return nil
}

// Object is one table or index of a run.
type Object struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Table  string `json:"table"`
	State  string `json:"state"`
	Before int64  `json:"bytes_before"`
	After  int64  `json:"bytes_after"`
	Error  string `json:"error,omitempty"`
}

// Run is a queued, running or finished rebuild.
type Run struct {
	ID       uuid.UUID
	Mode     string
	State    string
	Error    string
	Objects  []Object
	Before   int64
	After    int64
	Created  time.Time
	Started  *time.Time
	Finished *time.Time
}

// Queue puts a checked selection in the queue; a background task takes it within seconds. Only one run can be queued
// or under way at a time.
func (s *Service) Queue(ctx context.Context, by uuid.UUID, sel Selection) (Run, error) {
	if err := s.failStale(ctx); err != nil {
		return Run{}, err
	}
	objs := make([]Object, 0, len(sel.Objects))
	for _, c := range sel.Objects {
		objs = append(objs, Object{Name: c.Name, Kind: c.Kind, Table: c.Table, State: StateQueued, Before: c.Bytes})
	}
	raw, err := json.Marshal(objs)
	if err != nil {
		return Run{}, err
	}
	var id uuid.UUID
	err = s.pool.QueryRow(ctx, `INSERT INTO maintenance_runs (started_by, mode, objects, bytes_before) VALUES ($1, $2, $3, $4) RETURNING id`,
		by, sel.Mode, raw, sel.Bytes).Scan(&id)
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return Run{}, refuse("A run is already queued or under way. admin_maintenance action=status shows how far it is.")
	}
	if err != nil {
		return Run{}, err
	}
	s.audit(ctx, &by, "maintenance_run", map[string]any{"mode": sel.Mode, "objects": names(objs), "bytes_before": sel.Bytes})
	return s.get(ctx, id)
}

func names(objs []Object) []string {
	out := make([]string, 0, len(objs))
	for _, o := range objs {
		out = append(out, o.Name)
	}
	return out
}

// Latest is the newest run, nil when there was none.
func (s *Service) Latest(ctx context.Context) (*Run, error) {
	var id uuid.UUID
	err := s.pool.QueryRow(ctx, `SELECT id FROM maintenance_runs ORDER BY created_at DESC LIMIT 1`).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r, err := s.get(ctx, id)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *Service) get(ctx context.Context, id uuid.UUID) (Run, error) {
	var r Run
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT id, mode, state, error, objects, bytes_before, bytes_after, created_at, started_at, finished_at
FROM maintenance_runs WHERE id = $1`, id).Scan(&r.ID, &r.Mode, &r.State, &r.Error, &raw, &r.Before, &r.After, &r.Created, &r.Started, &r.Finished)
	if err != nil {
		return Run{}, err
	}
	return r, json.Unmarshal(raw, &r.Objects)
}

// failStale marks a run as failed that was under way when an earlier process stopped: nothing would ever finish it,
// and it would keep every new run out.
func (s *Service) failStale(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `UPDATE maintenance_runs SET state = 'failed', error = 'interrupted by a restart of the server', finished_at = now()
WHERE state = 'running' AND started_at < $1`, s.started)
	return err
}

// RunQueued is the background task: it takes the oldest queued run and does it.
func (s *Service) RunQueued(ctx context.Context) error {
	if err := s.failStale(ctx); err != nil {
		return err
	}
	var id uuid.UUID
	err := s.pool.QueryRow(ctx, `UPDATE maintenance_runs SET state = 'running', started_at = now()
WHERE id = (SELECT id FROM maintenance_runs WHERE state = 'queued' ORDER BY created_at LIMIT 1) RETURNING id`).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	run, err := s.get(ctx, id)
	if err != nil {
		return err
	}
	s.execute(context.WithoutCancel(ctx), run)
	_, err = s.pool.Exec(ctx, `DELETE FROM maintenance_runs WHERE id IN (SELECT id FROM maintenance_runs ORDER BY created_at DESC OFFSET $1)`, keepRuns)
	return err
}

// execute rebuilds the objects of a run one after the other, smallest first, and records every step. A rebuild that
// cannot get its lock within a few seconds is skipped, never queued behind a long transaction.
func (s *Service) execute(ctx context.Context, run Run) {
	conn, release, err := s.ownerConn(ctx)
	if err != nil {
		s.finish(ctx, run, StateFailed, fmt.Sprintf("the account that rebuilds could not connect: %v", err))
		return
	}
	defer release()
	if _, err := conn.Exec(ctx, `SET lock_timeout = '`+lockTimeout+`'`); err != nil {
		s.finish(ctx, run, StateFailed, err.Error())
		return
	}
	defer func() { _, _ = conn.Exec(context.Background(), `RESET lock_timeout`) }()
	s.dropInvalid(ctx, conn)
	for i := range run.Objects {
		o := &run.Objects[i]
		o.State = StateRunning
		s.save(ctx, run)
		o.Before = size(ctx, conn, *o)
		err := rebuild(ctx, conn, run.Mode, *o)
		o.After = size(ctx, conn, *o)
		var pe *pgconn.PgError
		switch {
		case err == nil:
			o.State = StateDone
		case errors.As(err, &pe) && pe.Code == "55P03":
			o.State, o.Error = StateSkipped, "locked by another transaction for more than "+lockTimeout+"; try again later"
		default:
			o.State, o.Error = StateFailed, short(err.Error())
			slog.Error("maintenance: rebuild failed", "object", o.Name, "error", err)
		}
		s.save(ctx, run)
	}
	s.dropInvalid(ctx, conn)
	done, first := 0, ""
	for _, o := range run.Objects {
		if o.State == StateDone {
			done++
		} else if first == "" {
			first = o.Name + ": " + o.Error
		}
	}
	switch {
	case done == len(run.Objects):
		s.finish(ctx, run, StateDone, "")
	case done == 0:
		s.finish(ctx, run, StateFailed, first)
	default:
		s.finish(ctx, run, StatePartly, first)
	}
}

func rebuild(ctx context.Context, conn *pgx.Conn, mode string, o Object) error {
	id := pgx.Identifier{"public", o.Name}.Sanitize()
	if mode == ModeRewrite {
		_, err := conn.Exec(ctx, `VACUUM (FULL, ANALYZE) `+id)
		return err
	}
	_, err := conn.Exec(ctx, `REINDEX INDEX CONCURRENTLY `+id)
	return err
}

func size(ctx context.Context, conn *pgx.Conn, o Object) int64 {
	fn := "pg_relation_size"
	if o.Kind == "table" {
		fn = "pg_total_relation_size"
	}
	var n int64
	if err := conn.QueryRow(ctx, `SELECT `+fn+`($1::regclass)`, pgx.Identifier{"public", o.Name}.Sanitize()).Scan(&n); err != nil {
		return 0
	}
	return n
}

// dropInvalid removes the half-built copies that an interrupted concurrent rebuild leaves behind. Only invalid
// indexes named like those copies, and not being built right now, are touched.
func (s *Service) dropInvalid(ctx context.Context, conn *pgx.Conn) {
	rows, err := conn.Query(ctx, invalidSQL)
	if err != nil {
		return
	}
	var list []string
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil {
			list = append(list, n)
		}
	}
	rows.Close()
	for _, n := range list {
		if _, err := conn.Exec(ctx, `DROP INDEX CONCURRENTLY IF EXISTS `+pgx.Identifier{"public", n}.Sanitize()); err != nil {
			slog.Warn("maintenance: an interrupted copy could not be removed", "index", n, "error", err)
		}
	}
}

func (s *Service) save(ctx context.Context, run Run) {
	raw, err := json.Marshal(run.Objects)
	if err != nil {
		return
	}
	if _, err := s.pool.Exec(ctx, `UPDATE maintenance_runs SET objects = $2 WHERE id = $1`, run.ID, raw); err != nil {
		slog.Warn("maintenance: progress could not be saved", "error", err)
	}
}

func (s *Service) finish(ctx context.Context, run Run, state, errText string) {
	var after int64
	for _, o := range run.Objects {
		if o.State == StateDone {
			after += o.After
		} else {
			after += o.Before
		}
	}
	raw, _ := json.Marshal(run.Objects)
	if _, err := s.pool.Exec(ctx, `UPDATE maintenance_runs SET state = $2, error = $3, objects = $4, bytes_after = $5, finished_at = now() WHERE id = $1`,
		run.ID, state, errText, raw, after); err != nil {
		slog.Error("maintenance: the result could not be saved", "error", err)
	}
	var by *uuid.UUID
	_ = s.pool.QueryRow(ctx, `SELECT started_by FROM maintenance_runs WHERE id = $1`, run.ID).Scan(&by)
	s.audit(ctx, by, "maintenance_done", map[string]any{"mode": run.Mode, "result": state, "objects": len(run.Objects), "bytes_before": run.Before, "bytes_after": after})
}

func (s *Service) audit(ctx context.Context, by *uuid.UUID, action string, details map[string]any) {
	if err := audit.Insert(ctx, s.pool, audit.Event{UserID: by, Client: "system", Action: action, Details: details}); err != nil {
		slog.Error("Audit entry for maintenance failed", "action", action, "error", err)
	}
}

// ownerConn opens a connection with the account that owns the schema, or takes one of the pool when the server runs
// with one account. release gives it back.
func (s *Service) ownerConn(ctx context.Context) (*pgx.Conn, func(), error) {
	if s.opt.OwnerURL == "" {
		pc, err := s.pool.Acquire(ctx)
		if err != nil {
			return nil, nil, err
		}
		return pc.Conn(), pc.Release, nil
	}
	conn, err := pgx.Connect(ctx, s.opt.OwnerURL)
	if err != nil {
		return nil, nil, fmt.Errorf("the account that owns the schema (database.migration_url): %w", err)
	}
	return conn, func() { _ = conn.Close(context.Background()) }, nil
}

func short(s string) string {
	if len(s) > 300 {
		return s[:300] + "…"
	}
	return s
}

// Hint is a line for the daily report: how many objects could be rebuilt and what that may give back.
type Hint struct {
	Objects int
	Gain    int64
}

// Hint reads the plan for the daily report; nil when nothing is worth rebuilding.
func (s *Service) Hint(ctx context.Context) (*Hint, error) {
	p, err := s.Plan(ctx)
	if err != nil || len(p.Candidates) == 0 {
		return nil, err
	}
	return &Hint{Objects: len(p.Candidates), Gain: p.Gain}, nil
}
