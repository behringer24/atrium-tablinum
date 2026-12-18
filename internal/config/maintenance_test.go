package config

import "testing"

// Rewriting a table locks it, so it is off unless an operator allows it.
func TestMaintenanceRewriteIsOffByDefault(t *testing.T) {
	vars := env(map[string]string{"GOOGLE_SECRET": "s", "DATABASE_URL": "postgres://x"})
	cfg, err := Parse([]byte(minimal), vars)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Maintenance.AllowRewrite {
		t.Error("allow_rewrite is on by default")
	}
	cfg, err = Parse([]byte(minimal+"\nmaintenance:\n  allow_rewrite: true\n"), vars)
	if err != nil || !cfg.Maintenance.AllowRewrite {
		t.Errorf("set: %v %+v", err, cfg.Maintenance)
	}
}
