package main

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/behringer24/atrium-tablinum/internal/config"
	"github.com/behringer24/atrium-tablinum/internal/notify"
	"github.com/behringer24/atrium-tablinum/internal/storage"
)

// storageInfo measures what the daily report says about room: the size of the database with its largest tables and
// the disks named in the configuration (the one the server runs on if none is named). A failure is reported as
// text in the answer, so that the rest of the part about the server is still sent.
func storageInfo(ctx context.Context, pool *pgxpool.Pool, cfg config.Storage) *notify.StorageInfo {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	info := diskInfo(cfg)
	if d, err := storage.Measure(ctx, pool, 3); err != nil {
		info.DatabaseErr = err.Error()
	} else {
		info.DatabaseBytes = d.Bytes
		if g, err := storage.GrowthOver(ctx, pool, d.Bytes, time.Now(), 7*24*time.Hour); err == nil && g != nil {
			info.Growth = &notify.DatabaseGrowth{Bytes: g.Bytes, Days: g.Days}
		}
		for _, t := range d.Largest {
			info.Largest = append(info.Largest, notify.TableSize{Name: t.Name, Bytes: t.Bytes})
		}
	}
	return info
}

// diskInfo reads only the disks named in the configuration (the one the server runs on if none is named), with the
// limits that make one of them "running low". It is cheap enough for a check that runs every minute.
func diskInfo(cfg config.Storage) *notify.StorageInfo {
	info := &notify.StorageInfo{WarnFreePercent: cfg.WarnFreePercent, WarnFreeBytes: uint64(cfg.WarnFreeGB) << 30}
	paths := cfg.DiskPaths
	if len(paths) == 0 {
		paths = storage.DefaultPaths()
	}
	for _, d := range storage.Disks(paths) {
		info.Disks = append(info.Disks, notify.DiskSpace{Path: d.Path, Total: d.TotalBytes, Free: d.FreeBytes, Err: d.Err})
	}
	return info
}
