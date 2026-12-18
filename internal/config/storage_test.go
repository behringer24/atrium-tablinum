package config

import (
	"strings"
	"testing"
)

func TestStorageDefaultsAndLimits(t *testing.T) {
	vars := env(map[string]string{"GOOGLE_SECRET": "s", "DATABASE_URL": "postgres://x"})
	cfg, err := Parse([]byte(minimal), vars)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Storage.DiskPaths) != 0 || cfg.Storage.WarnFreePercent != 15 || cfg.Storage.WarnFreeGB != 2 {
		t.Errorf("defaults: %+v", cfg.Storage)
	}
	ok := minimal + "\nstorage:\n  disk_paths: [\"/\", \"/pgdata\"]\n  warn_free_percent: 0\n  warn_free_gb: 20\n"
	cfg, err = Parse([]byte(ok), vars)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Storage.DiskPaths) != 2 || cfg.Storage.WarnFreePercent != 0 || cfg.Storage.WarnFreeGB != 20 {
		t.Errorf("set: %+v", cfg.Storage)
	}
	for what, raw := range map[string]string{
		"a share above 99":    minimal + "\nstorage:\n  warn_free_percent: 100\n",
		"a negative share":    minimal + "\nstorage:\n  warn_free_percent: -1\n",
		"a negative size":     minimal + "\nstorage:\n  warn_free_gb: -1\n",
		"an empty path":       minimal + "\nstorage:\n  disk_paths: [\"/\", \" \"]\n",
		"more than ten paths": minimal + "\nstorage:\n  disk_paths: [" + strings.TrimSuffix(strings.Repeat("\"/a\",", 11), ",") + "]\n",
	} {
		if _, err := Parse([]byte(raw), vars); err == nil {
			t.Errorf("%s must be refused", what)
		}
	}
}
