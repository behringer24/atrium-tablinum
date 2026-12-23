package notify_test

import (
	"strings"
	"testing"

	"github.com/behringer24/atrium-tablinum/internal/notify"
)

// admin_health and the daily report use the same words and the same limits for the disks.
func TestDiskLines(t *testing.T) {
	const gb = uint64(1) << 30
	st := &notify.StorageInfo{
		Disks: []notify.DiskSpace{
			{Path: "/", Total: 100 * gb, Free: 54 * gb},
			{Path: "/data", Total: 100 * gb, Free: 10 * gb},
			{Path: "/gone", Err: "no such file or directory"},
		},
		WarnFreePercent: 15,
	}
	lines, low := st.DiskLines()
	if len(lines) != 3 || !low {
		t.Fatalf("lines %q, low %v", lines, low)
	}
	if !strings.Contains(lines[0], "54 %") || strings.Contains(lines[0], "low") {
		t.Errorf("room that is left: %q", lines[0])
	}
	if !strings.Contains(lines[1], "running low") || !strings.Contains(lines[2], "cannot be read") {
		t.Errorf("lines: %q", lines)
	}
	// Limits at 0: the figures are information only.
	st.WarnFreePercent = 0
	if _, low := st.DiskLines(); low {
		t.Error("no limit set, but a disk is marked as low")
	}
}

func TestGrowthText(t *testing.T) {
	const mb = int64(1) << 20
	for _, c := range []struct {
		g    *notify.DatabaseGrowth
		want string
	}{
		{nil, ""},
		{&notify.DatabaseGrowth{Bytes: 512 * mb, Days: 7}, "+512.0 MB in 7 days"},
		{&notify.DatabaseGrowth{Bytes: -64 * mb, Days: 1}, "-64.0 MB in 1 day"},
		{&notify.DatabaseGrowth{Days: 3}, "unchanged in 3 days"},
	} {
		if got := c.g.GrowthText(); got != c.want {
			t.Errorf("%v: %q, want %q", c.g, got, c.want)
		}
	}
}
