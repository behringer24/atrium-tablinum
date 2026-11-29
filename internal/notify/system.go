package notify

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// licenceWarnDays is how long before the end of its term a licence is a reason to send the report.
const licenceWarnDays = 14

// SystemInfo is what the daily report of an instance admin says about the server itself: how far the indexing is,
// when the background tasks last ran and what the licence says. The server hands it over (SetSystem); this package
// knows nothing about where it comes from.
type SystemInfo struct {
	Sections SectionsInfo
	Tasks    []TaskRun
	// Licence is nil for an edition without a licence.
	Licence *LicenceStatus
}

// SectionsInfo is the progress of the indexing: how many sections have a vector of the configured model.
type SectionsInfo struct {
	Model   string
	Total   int
	Pending int // sections of new entries that wait for their first vector
	Stale   int // sections embedded with another model, or without a vector
	// Rebuild says that an instance admin asked for a new embedding of everything.
	Rebuild bool
}

// TaskRun is how a background task did last.
type TaskRun struct {
	Name    string
	LastRun time.Time // zero = it has not run yet
	Err     string
}

// LicenceStatus is the licence of the instance as an edition reports it.
type LicenceStatus struct {
	Status, Summary, Notice string
	Valid                   bool
	Expires                 *time.Time
}

// SystemReader reads the SystemInfo when a report is made.
type SystemReader func(ctx context.Context) (SystemInfo, error)

// SetSystem hands over where the report finds the figures about the server. Without it the report of an instance
// admin has no such part.
func (s *Service) SetSystem(r SystemReader) {
	s.mu.Lock()
	s.system = r
	s.mu.Unlock()
}

// systemRows are the lines about the server for the report of an instance admin. They are for information and
// do not decide whether the report is sent (Context), except a licence that ends soon or does not apply any more:
// that is something to act on.
func (s *Service) systemRows(ctx context.Context, now time.Time) []reportRow {
	s.mu.Lock()
	read := s.system
	s.mu.Unlock()
	if read == nil {
		return nil
	}
	info, err := read(ctx)
	if err != nil {
		return nil
	}
	rows := []reportRow{{Label: "System", Head: true}}
	// Indexing
	if sec := info.Sections; sec.Total > 0 || sec.Model != "" {
		done := sec.Total - sec.Pending - sec.Stale
		if done < 0 {
			done = 0
		}
		v := fmt.Sprintf("%d of %d sections embedded", done, sec.Total)
		if sec.Total > 0 && done < sec.Total {
			v += fmt.Sprintf(" (%d %%)", done*100/sec.Total)
		}
		var rest []string
		if sec.Pending > 0 {
			rest = append(rest, fmt.Sprintf("%d new waiting", sec.Pending))
		}
		if sec.Stale > 0 {
			label := fmt.Sprintf("%d of another model", sec.Stale)
			if sec.Rebuild {
				label = fmt.Sprintf("%d being re-embedded", sec.Stale)
			}
			rest = append(rest, label)
		}
		if len(rest) > 0 {
			v += ", " + strings.Join(rest, ", ")
		}
		rows = append(rows, reportRow{Label: "Indexing", Value: v, Context: true, Alert: sec.Stale > 0 && !sec.Rebuild})
	}
	// Background tasks
	if len(info.Tasks) > 0 {
		var lines []string
		failed := false
		for _, t := range info.Tasks {
			l := t.Name + ": "
			switch {
			case t.LastRun.IsZero():
				l += "has not run yet"
			default:
				l += t.LastRun.UTC().Format("2 Jan 15:04") + " UTC"
			}
			if t.Err != "" {
				failed = true
				l += ", failed: " + shorten(t.Err, 120)
			}
			lines = append(lines, l)
		}
		rows = append(rows, reportRow{Label: "Background tasks, last run", Lines: lines, Context: true, Alert: failed})
	}
	// Licence
	if l := info.Licence; l != nil {
		v, alert := licenceLine(l, now)
		rows = append(rows, reportRow{Label: "Licence", Value: v, Alert: alert, Context: !alert})
	}
	if len(rows) == 1 {
		return nil // only the heading
	}
	return rows
}

// licenceLine says what the licence is and whether it needs a look: it ends within licenceWarnDays, has ended, or
// does not apply.
func licenceLine(l *LicenceStatus, now time.Time) (string, bool) {
	v := l.Summary
	if v == "" {
		v = l.Status
	}
	var days int
	if l.Expires != nil {
		d := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		e := time.Date(l.Expires.Year(), l.Expires.Month(), l.Expires.Day(), 0, 0, 0, 0, time.UTC)
		days = int(e.Sub(d).Hours() / 24)
	}
	switch {
	case !l.Valid && l.Status != "" && l.Status != "none":
		return v, true
	case l.Valid && l.Expires != nil && days <= licenceWarnDays:
		when := fmt.Sprintf("in %d days", days)
		switch {
		case days < 0:
			when = "has passed"
		case days == 0:
			when = "today"
		case days == 1:
			when = "tomorrow"
		}
		return fmt.Sprintf("%s The term ends on %s (%s).", strings.TrimSpace(v), l.Expires.Format("2 Jan 2006"), when), true
	case l.Valid && l.Expires != nil:
		return fmt.Sprintf("%s Valid until %s.", strings.TrimSpace(v), l.Expires.Format("2 Jan 2006")), false
	}
	return v, false
}
