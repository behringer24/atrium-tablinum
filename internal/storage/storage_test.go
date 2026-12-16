package storage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/behringer24/atrium-tablinum/internal/dbtest"
)

func TestFormat(t *testing.T) {
	for in, want := range map[int64]string{
		-5: "0 bytes", 0: "0 bytes", 1023: "1023 bytes", 1024: "1 kB", 1536: "2 kB", 5 << 20: "5.0 MB",
		(5 << 30) + (1 << 29): "5.5 GB", 3 << 40: "3.0 TB",
	} {
		if got := Format(in); got != want {
			t.Errorf("Format(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestDisksReadsAnExistingPathAndNamesAMissingOne(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "nothing", "here")
	got := Disks([]string{dir, missing})
	if len(got) != 2 {
		t.Fatalf("one entry per path: %v", got)
	}
	if got[0].Err != "" || got[0].TotalBytes == 0 || got[0].FreeBytes > got[0].TotalBytes {
		t.Fatalf("the disk of a directory that exists must have a size and free space within it: %+v", got[0])
	}
	if p := got[0].FreePercent(); p < 0 || p > 100 {
		t.Errorf("free percent out of range: %v", p)
	}
	if got[1].Err == "" || got[1].Path != missing || got[1].TotalBytes != 0 {
		t.Errorf("a path that cannot be read is listed with its error, not left out: %+v", got[1])
	}
	if (Disk{}).FreePercent() != 0 {
		t.Error("a disk of unknown size has no percentage")
	}
}

func TestDefaultPathExists(t *testing.T) {
	for _, p := range DefaultPaths() {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("the default path %q must exist: %v", p, err)
		}
	}
}

func TestMeasureNamesTheLargestTables(t *testing.T) {
	pool := dbtest.NewPool(t)
	ctx := context.Background()
	d, err := Measure(ctx, pool, 3)
	if err != nil {
		t.Fatal(err)
	}
	if d.Bytes <= 0 {
		t.Fatalf("a migrated database has a size: %+v", d)
	}
	if len(d.Largest) != 3 {
		t.Fatalf("asked for three tables: %+v", d.Largest)
	}
	for i := 1; i < len(d.Largest); i++ {
		if d.Largest[i].Bytes > d.Largest[i-1].Bytes {
			t.Errorf("the biggest come first: %+v", d.Largest)
		}
	}
	for _, tb := range d.Largest {
		if tb.Name == "" || tb.Bytes <= 0 {
			t.Errorf("a table has a name and a size: %+v", tb)
		}
	}
	if none, err := Measure(ctx, pool, 0); err != nil || len(none.Largest) != 0 || none.Bytes <= 0 {
		t.Errorf("without a request for tables only the size comes: %+v, %v", none, err)
	}
}

func TestTheSizePerDayAndHowItGrows(t *testing.T) {
	pool := dbtest.NewPool(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC)
	const gb = int64(1) << 30
	put := func(daysAgo int, bytes int64) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO storage_samples (day, database_bytes) VALUES ($1::date, $2) ON CONFLICT (day) DO UPDATE SET database_bytes = EXCLUDED.database_bytes`,
			now.AddDate(0, 0, -daysAgo).Format("2006-01-02"), bytes); err != nil {
			t.Fatal(err)
		}
	}
	growth := func(current int64) *Growth {
		t.Helper()
		g, err := GrowthOver(ctx, pool, current, now, 7*24*time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}

	if g := growth(3 * gb); g != nil {
		t.Fatalf("without history there is no figure: %+v", g)
	}
	put(0, gb)
	if g := growth(3 * gb); g != nil {
		t.Fatalf("today's value is no baseline: %+v", g)
	}
	// Less history than the window: the oldest day that is at least a day old.
	put(3, 2*gb)
	put(1, 2*gb+gb/2)
	if g := growth(3 * gb); g == nil || g.Days != 3 || g.Bytes != gb {
		t.Fatalf("three days of history: %+v", g)
	}
	// History reaches the window: the day that is seven days ago, not a nearer one.
	put(7, gb)
	put(9, gb/2)
	if g := growth(3 * gb); g == nil || g.Days != 7 || g.Bytes != 2*gb {
		t.Fatalf("seven days: %+v", g)
	}
	// A gap in the days: the closest older day is the baseline, and the span says so.
	if _, err := pool.Exec(ctx, `DELETE FROM storage_samples WHERE day = $1::date`, now.AddDate(0, 0, -7).Format("2006-01-02")); err != nil {
		t.Fatal(err)
	}
	if g := growth(3 * gb); g == nil || g.Days != 9 || g.Bytes != 3*gb-gb/2 {
		t.Fatalf("a gap: %+v", g)
	}
	// A database that became smaller.
	if g := growth(gb / 4); g == nil || g.Bytes >= 0 {
		t.Fatalf("a smaller database shows a negative change: %+v", g)
	}

	// Recording replaces the value of the day and deletes what is too old.
	put(500, gb)
	size, err := RecordSize(ctx, pool, now)
	if err != nil || size <= 0 {
		t.Fatalf("record: %d %v", size, err)
	}
	if _, err := RecordSize(ctx, pool, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	var n int
	var today int64
	if err := pool.QueryRow(ctx, `SELECT count(*), max(database_bytes) FILTER (WHERE day = $1::date) FROM storage_samples WHERE day = $1::date`, now.Format("2006-01-02")).Scan(&n, &today); err != nil || n != 1 || today <= 0 {
		t.Fatalf("one row for the day, with the latest value: %d %d %v", n, today, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM storage_samples WHERE day = $1::date`, now.AddDate(0, 0, -500).Format("2006-01-02")).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a day older than %d days is deleted: %d %v", keepSamples, n, err)
	}
}
