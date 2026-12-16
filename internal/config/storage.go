package config

import "strings"

// Storage tells the daily report of an instance admin which disks to look at and when to call free space low
// (docs/user/05-instance-admin.md, "Notifications").
type Storage struct {
	// DiskPaths are paths whose disk the report names: the free space and the size. Empty = the file system the
	// server runs on. Add the path where the database files are visible to the server (a volume mounted read-only,
	// for a database that does not share the disk of the server).
	DiskPaths []string `yaml:"disk_paths"`
	// WarnFreePercent calls a disk low when less than this share of it is free (0 = no warning by share).
	WarnFreePercent int `yaml:"warn_free_percent"`
	// WarnFreeGB calls a disk low when less than this many gigabytes are free (0 = no warning by size).
	WarnFreeGB int `yaml:"warn_free_gb"`
}

func (s *Storage) validate(add func(string, ...any)) {
	if len(s.DiskPaths) > 10 {
		add("storage.disk_paths names at most 10 paths")
	}
	for i, p := range s.DiskPaths {
		if strings.TrimSpace(p) == "" {
			add("storage.disk_paths[%d] must not be empty", i)
		}
	}
	if s.WarnFreePercent < 0 || s.WarnFreePercent > 99 {
		add("storage.warn_free_percent must be between 0 and 99")
	}
	if s.WarnFreeGB < 0 {
		add("storage.warn_free_gb must not be negative")
	}
}
