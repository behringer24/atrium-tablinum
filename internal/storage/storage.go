// Package storage measures how much room Atrium takes and how much is left: the size of the database with its
// largest tables, and the free space of the disks the server and its database live on. The daily report of an
// instance admin shows it (internal/notify). Nothing here reads content: names of tables and numbers of bytes only.
package storage

import (
	"fmt"
	"os"
	"runtime"
)

// Disk is a file system as the operating system reports it, for one path that was asked about.
type Disk struct {
	Path       string
	TotalBytes uint64
	// FreeBytes is what a process without special rights can still use, not what the file system counts as unused.
	FreeBytes uint64
	// Err is why the path could not be read (it does not exist, or the system does not tell). Empty when the figures hold.
	Err string
}

// FreePercent is the free share of the disk in percent, 0 for a disk of unknown size.
func (d Disk) FreePercent() float64 {
	if d.TotalBytes == 0 {
		return 0
	}
	return float64(d.FreeBytes) * 100 / float64(d.TotalBytes)
}

// DefaultPaths is the disk to ask about when none is configured: the file system the server runs on. In a container
// that is the disk of the host that keeps the images and, with the standard compose file, the volume of the database.
func DefaultPaths() []string {
	if runtime.GOOS == "windows" {
		if wd, err := os.Getwd(); err == nil {
			return []string{wd}
		}
		return []string{`C:\`}
	}
	return []string{"/"}
}

// Disks asks about each path, in the order given. A path that cannot be read is listed with its error, so that the
// report says so instead of leaving a disk out.
func Disks(paths []string) []Disk {
	out := make([]Disk, 0, len(paths))
	for _, p := range paths {
		d := Disk{Path: p}
		total, free, err := diskUsage(p)
		if err != nil {
			d.Err = err.Error()
		} else {
			d.TotalBytes, d.FreeBytes = total, free
		}
		out = append(out, d)
	}
	return out
}

// Format writes a number of bytes the way Postgres does: 1024 as the base, one decimal from the megabytes on.
func Format(b int64) string {
	const k = 1024
	switch {
	case b < 0:
		return "0 bytes"
	case b < k:
		return fmt.Sprintf("%d bytes", b)
	case b < k*k:
		return fmt.Sprintf("%d kB", (b+k/2)/k)
	case b < k*k*k:
		return fmt.Sprintf("%.1f MB", float64(b)/(k*k))
	case b < k*k*k*k:
		return fmt.Sprintf("%.1f GB", float64(b)/(k*k*k))
	}
	return fmt.Sprintf("%.1f TB", float64(b)/(k*k*k*k))
}
