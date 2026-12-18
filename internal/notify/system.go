package notify

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/behringer24/atrium-tablinum/internal/storage"
)

// licenceWarnDays is how long before the end of its term a licence is a reason to send the report.
const licenceWarnDays = 14

// SystemInfo is what the daily report of an instance admin says about the server itself: how far the indexing is,
// when the background tasks last ran, how much room Atrium takes and what the licence says. The server hands it over
// (SetSystem); this package knows nothing about where it comes from.
type SystemInfo struct {
	Sections SectionsInfo
	Tasks    []TaskRun
	// Storage is nil when the server does not measure it.
	Storage *StorageInfo
	// Maintenance is nil when no table or index is far larger than its rows justify.
	Maintenance *MaintenanceHint
	// Licence is nil for an edition without a licence.
	Licence *LicenceStatus
}

// MaintenanceHint says that tables or indexes could be rebuilt (admin_maintenance); Gain is an upper bound.
type MaintenanceHint struct {
	Objects int
	Gain    int64
}

// StorageInfo is how much room the database takes and how much the disks have left.
type StorageInfo struct {
	// DatabaseBytes is the size of the database; DatabaseErr says why it could not be read (then DatabaseBytes is 0).
	DatabaseBytes int64
	DatabaseErr   string
	// Growth is how the size changed over the days the server has a record of; nil when there is no history yet.
	Growth *DatabaseGrowth
	// Largest are the biggest tables, the biggest first.
	Largest []TableSize
	Disks   []DiskSpace
	// A disk is low when less than WarnFreePercent of it or less than WarnFreeBytes are free (0 = not checked).
	WarnFreePercent int
	WarnFreeBytes   uint64
}

// DatabaseGrowth is the change of the size over a number of whole days; Bytes is negative when the database shrank.
type DatabaseGrowth struct {
	Bytes int64
	Days  int
}

// TableSize is a table with its indexes.
type TableSize struct {
	Name  string
	Bytes int64
}

// DiskSpace is one disk as the server sees it; Err says why a path could not be read.
type DiskSpace struct {
	Path        string
	Total, Free uint64
	Err         string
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
	// Room taken and left
	rows = append(rows, storageRows(info.Storage)...)
	// Rebuilds worth asking for: information only, never a reason to send the report.
	if h := info.Maintenance; h != nil && h.Objects > 0 {
		rows = append(rows, reportRow{Label: "Maintenance", Value: fmt.Sprintf("%d tables or indexes take much more room than their rows justify, up to %s could be given back", h.Objects, storage.Format(h.Gain)),
			Lines: []string{"Ask your assistant for the maintenance plan."}, Context: true})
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

// storageRows say how much room Atrium takes (the database) and how much the disks have left. A disk that is nearly
// full is something to act on, so it is a reason to send the report; the sizes themselves are for information.
func storageRows(st *StorageInfo) []reportRow {
	if st == nil {
		return nil
	}
	var rows []reportRow
	switch {
	case st.DatabaseErr != "":
		rows = append(rows, reportRow{Label: "Database size", Value: "could not be read: " + shorten(st.DatabaseErr, 120), Context: true})
	case st.DatabaseBytes > 0:
		r := reportRow{Label: "Database size", Value: storage.Format(st.DatabaseBytes) + growthText(st.Growth), Context: true}
		if len(st.Largest) > 0 {
			parts := make([]string, 0, len(st.Largest))
			for _, t := range st.Largest {
				parts = append(parts, fmt.Sprintf("%s %s", t.Name, storage.Format(t.Bytes)))
			}
			r.Lines = []string{"Largest tables: " + strings.Join(parts, ", ")}
		}
		rows = append(rows, r)
	}
	if len(st.Disks) > 0 {
		lines, low := st.DiskLines()
		rows = append(rows, reportRow{Label: "Disk space (server)", Lines: lines, Alert: low, Context: !low})
	}
	return rows
}

// DiskLines says for every disk how much is free, one line each, and whether any of them is running low. The daily
// report and admin_health use the same words and the same limits.
func (st *StorageInfo) DiskLines() (lines []string, low bool) {
	for _, d := range st.Disks {
		if d.Err != "" {
			lines = append(lines, fmt.Sprintf("%s: cannot be read (%s)", d.Path, shorten(d.Err, 80)))
			continue
		}
		l := fmt.Sprintf("%s: %s of %s free (%s)", d.Path, storage.Format(int64(d.Free)), storage.Format(int64(d.Total)), freeShare(d))
		if st.diskLow(d) {
			low = true
			l += ", running low"
		}
		lines = append(lines, l)
	}
	return lines, low
}

// GrowthText says how the database size changed over the days on record, for example "+400.0 MB in 7 days"; empty
// without history.
func (g *DatabaseGrowth) GrowthText() string {
	return strings.TrimPrefix(growthText(g), ", ")
}

// growthText says how the size changed, for example ", +400.0 MB in 7 days"; nothing without history.
func growthText(g *DatabaseGrowth) string {
	if g == nil || g.Days < 1 {
		return ""
	}
	span := fmt.Sprintf("in %d days", g.Days)
	if g.Days == 1 {
		span = "in 1 day"
	}
	switch {
	case g.Bytes == 0:
		return ", unchanged " + span
	case g.Bytes < 0:
		return ", -" + storage.Format(-g.Bytes) + " " + span
	}
	return ", +" + storage.Format(g.Bytes) + " " + span
}

// freeShare is the free part of a disk as a percentage; below one percent it says so instead of showing 0.
func freeShare(d DiskSpace) string {
	if d.Total == 0 {
		return "size unknown"
	}
	p := float64(d.Free) * 100 / float64(d.Total)
	if p < 1 {
		return "less than 1 %"
	}
	return fmt.Sprintf("%d %%", int(p))
}

// diskLow says that a disk has less than the configured share or size left.
func (st *StorageInfo) diskLow(d DiskSpace) bool {
	if d.Total == 0 {
		return false
	}
	if st.WarnFreePercent > 0 && d.Free*100 < d.Total*uint64(st.WarnFreePercent) {
		return true
	}
	return st.WarnFreeBytes > 0 && d.Free < st.WarnFreeBytes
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
