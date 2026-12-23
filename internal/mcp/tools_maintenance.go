package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/behringer24/atrium-tablinum/internal/maintenance"
	"github.com/behringer24/atrium-tablinum/internal/storage"
)

type maintenanceIn struct {
	Action  string   `json:"action,omitempty" jsonschema:"plan (default), run or status"`
	Objects []string `json:"objects,omitempty" jsonschema:"run: names from the plan (at most 50); empty = every candidate of the mode"`
	Mode    string   `json:"mode,omitempty" jsonschema:"run: reindex (default, rebuilds indexes without blocking) or rewrite (tables, locks them)"`
	Confirm bool     `json:"confirm,omitempty" jsonschema:"run: true only after confirmation by the user, who was told what is rebuilt"`
}

type maintenanceObject struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Table  string `json:"table,omitempty"`
	Mode   string `json:"mode,omitempty"`
	Size   string `json:"size,omitempty"`
	Rows   int64  `json:"live_rows,omitempty"`
	Gain   string `json:"expected_gain,omitempty"`
	Reason string `json:"reason,omitempty"`
	State  string `json:"state,omitempty"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	Error  string `json:"error,omitempty"`
}

type maintenanceRun struct {
	State   string              `json:"state"`
	Mode    string              `json:"mode"`
	Before  string              `json:"before"`
	After   string              `json:"after,omitempty"`
	Gave    string              `json:"given_back,omitempty"`
	Error   string              `json:"error,omitempty"`
	Started string              `json:"started,omitempty"`
	Ended   string              `json:"finished,omitempty"`
	Objects []maintenanceObject `json:"objects"`
}

type maintenanceOut struct {
	Message string `json:"message,omitempty"`
	// plan
	Candidates   []maintenanceObject `json:"candidates,omitempty"`
	ExpectedGain string              `json:"expected_gain,omitempty"`
	FreeSpace    string              `json:"free_space,omitempty"`
	Invalid      []string            `json:"left_over_indexes,omitempty"`
	AllowRewrite *bool               `json:"rewrite_allowed,omitempty"`
	// run and status
	Run *maintenanceRun `json:"run,omitempty"`
}

func fmtBytes(n int64) string { return storage.Format(n) }

func (s *Server) adminMaintenance(ctx context.Context, c *call, in maintenanceIn) (maintenanceOut, error) {
	out, err := s.maintain(ctx, c, in)
	var ref *maintenance.Refusal
	if errors.As(err, &ref) {
		return maintenanceOut{}, userErr(ref.Msg)
	}
	return out, err
}

func (s *Server) maintain(ctx context.Context, c *call, in maintenanceIn) (maintenanceOut, error) {
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "", "plan":
		p, err := s.Maintenance.Plan(ctx)
		if err != nil {
			return maintenanceOut{}, err
		}
		out := maintenanceOut{Invalid: p.Invalid, AllowRewrite: &p.AllowRewrite}
		for _, cd := range p.Candidates {
			out.Candidates = append(out.Candidates, maintenanceObject{Name: cd.Name, Kind: cd.Kind, Table: cd.Table, Mode: cd.Mode,
				Size: fmtBytes(cd.Bytes), Rows: cd.Rows, Gain: "up to " + fmtBytes(cd.Gain), Reason: cd.Reason})
		}
		if p.DiskKnown {
			out.FreeSpace = fmtBytes(int64(p.FreeBytes))
		}
		switch {
		case len(p.Candidates) == 0 && len(p.Invalid) == 0:
			out.Message = "Nothing is far larger than its rows justify. Nothing to rebuild."
		default:
			out.ExpectedGain = "up to " + fmtBytes(p.Gain)
			out.Message = fmt.Sprintf("%d table(s) or index(es) take much more room than their rows justify; a rebuild may give back up to %s (an upper bound: the result after a run counts). "+
				"Indexes are rebuilt with mode=reindex without blocking readers and writers; tables with mode=rewrite, which locks the table while it runs and has to be allowed in config.yaml. "+
				"Run it only on the user's explicit wish: action=run lists what would happen and needs confirm=true.", len(p.Candidates), fmtBytes(p.Gain))
			if len(p.Invalid) > 0 {
				out.Message += fmt.Sprintf(" %d half-built index(es) of an interrupted rebuild are left over; the next run removes them.", len(p.Invalid))
			}
		}
		return out, nil
	case "run":
		sel, err := s.Maintenance.Prepare(ctx, in.Mode, in.Objects)
		if err != nil {
			return maintenanceOut{}, err
		}
		out := maintenanceOut{}
		for _, cd := range sel.Objects {
			out.Candidates = append(out.Candidates, maintenanceObject{Name: cd.Name, Kind: cd.Kind, Table: cd.Table, Mode: cd.Mode, Size: fmtBytes(cd.Bytes), Gain: "up to " + fmtBytes(cd.Gain)})
		}
		out.ExpectedGain = "up to " + fmtBytes(sel.Gain)
		if sel.DiskKnown {
			out.FreeSpace = fmtBytes(int64(sel.FreeBytes))
		}
		if !in.Confirm {
			what := "Indexes are rebuilt one after the other with REINDEX CONCURRENTLY: reads and writes go on, and each rebuild needs room for a second copy of the index for a while."
			if sel.Mode == maintenance.ModeRewrite {
				what = "Tables are rewritten one after the other with VACUUM FULL: each table is LOCKED against reads and writes while it is rewritten, and needs room for a second copy."
			}
			return maintenanceOut{}, userErr(fmt.Sprintf("%d object(s), %s now, may give back up to %s. %s The biggest needs about %s free while it runs. "+
				"It runs in the background and is audited; action=status shows the result with the sizes before and after. "+
				"The room check covers the disks the server can see, not a database on another host. Tell the user, then call again with confirm=true.",
				len(sel.Objects), fmtBytes(sel.Bytes), fmtBytes(sel.Gain), what, fmtBytes(sel.NeedBytes)))
		}
		r, err := s.Maintenance.Queue(ctx, c.Actor.User.ID, sel)
		if err != nil {
			return maintenanceOut{}, err
		}
		out.Candidates = nil
		out.Run = runOut(r)
		out.Message = fmt.Sprintf("Queued: %d object(s), mode %s. A background task starts it within seconds; action=status shows how far it is.", len(sel.Objects), sel.Mode)
		return out, nil
	case "status":
		r, err := s.Maintenance.Latest(ctx)
		if err != nil {
			return maintenanceOut{}, err
		}
		if r == nil {
			return maintenanceOut{Message: "No run yet."}, nil
		}
		return maintenanceOut{Run: runOut(*r), Message: statusMessage(*r)}, nil
	}
	return maintenanceOut{}, userErr("action must be plan, run or status.")
}

func statusMessage(r maintenance.Run) string {
	switch r.State {
	case maintenance.StateQueued:
		return "The run is queued; a background task takes it within seconds."
	case maintenance.StateRunning:
		return "The run is under way."
	case maintenance.StateDone:
		return fmt.Sprintf("Done: %s given back.", fmtBytes(r.Before-r.After))
	case maintenance.StatePartly:
		return "Done in part: some objects were skipped or failed (see their state and error); run the plan again for what is left."
	}
	return "The run failed: " + r.Error
}

func runOut(r maintenance.Run) *maintenanceRun {
	o := &maintenanceRun{State: r.State, Mode: r.Mode, Before: fmtBytes(r.Before), Error: r.Error}
	if r.Started != nil {
		o.Started = r.Started.UTC().Format(time.RFC3339)
	}
	if r.Finished != nil {
		o.Ended = r.Finished.UTC().Format(time.RFC3339)
		o.After = fmtBytes(r.After)
		o.Gave = fmtBytes(r.Before - r.After)
	}
	for _, x := range r.Objects {
		mo := maintenanceObject{Name: x.Name, Kind: x.Kind, Table: x.Table, State: x.State, Error: x.Error, Before: fmtBytes(x.Before)}
		if x.State == maintenance.StateDone {
			mo.After = fmtBytes(x.After)
		}
		o.Objects = append(o.Objects, mo)
	}
	return o
}
