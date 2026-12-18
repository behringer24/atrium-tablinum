package config

// Maintenance sets what admin_maintenance may do (docs/user/05-instance-admin.md, "Rebuilding tables and indexes").
type Maintenance struct {
	// AllowRewrite lets an instance admin rewrite a table with VACUUM FULL, which locks it while it runs. Rebuilding
	// an index does not need it: that runs without blocking readers and writers.
	AllowRewrite bool `yaml:"allow_rewrite"`
}
