package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/behringer24/atrium-tablinum/internal/allowlist"
	"github.com/behringer24/atrium-tablinum/internal/audit"
	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/chunk"
	"github.com/behringer24/atrium-tablinum/internal/collections"
	"github.com/behringer24/atrium-tablinum/internal/config"
	"github.com/behringer24/atrium-tablinum/internal/db"
	"github.com/behringer24/atrium-tablinum/internal/docs"
	"github.com/behringer24/atrium-tablinum/internal/edition"
	"github.com/behringer24/atrium-tablinum/internal/embed"
	"github.com/behringer24/atrium-tablinum/internal/httpx"
	"github.com/behringer24/atrium-tablinum/internal/idp"
	"github.com/behringer24/atrium-tablinum/internal/ingest"
	"github.com/behringer24/atrium-tablinum/internal/jobs"
	"github.com/behringer24/atrium-tablinum/internal/maintenance"
	mcpserver "github.com/behringer24/atrium-tablinum/internal/mcp"
	"github.com/behringer24/atrium-tablinum/internal/notify"
	"github.com/behringer24/atrium-tablinum/internal/oauth"
	"github.com/behringer24/atrium-tablinum/internal/product"
	"github.com/behringer24/atrium-tablinum/internal/quota"
	"github.com/behringer24/atrium-tablinum/internal/reembed"
	"github.com/behringer24/atrium-tablinum/internal/relations"
	"github.com/behringer24/atrium-tablinum/internal/search"
	"github.com/behringer24/atrium-tablinum/internal/share"
	"github.com/behringer24/atrium-tablinum/internal/skills"
	"github.com/behringer24/atrium-tablinum/internal/spaces"
	"github.com/behringer24/atrium-tablinum/internal/storage"
	"github.com/behringer24/atrium-tablinum/internal/users"
)

func main() {
	cfgPath := flag.String("config", "config.yaml", "path to config.yaml")
	flag.Parse()

	level := new(slog.LevelVar)
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(log)

	// A word after the flags is a command of the edition (atrium-tablinum -config config.yaml token ...).
	if args := flag.Args(); len(args) > 0 {
		os.Exit(runCommand(*cfgPath, args, log))
	}
	if err := run(*cfgPath, log, level); err != nil {
		log.Error("Startup failed", "error", err)
		os.Exit(1)
	}
}

// runCommand runs a command of the edition with the database and the edition started as the server does,
// and returns the exit status. It does not migrate and starts no endpoint: it needs a server that has run.
func runCommand(cfgPath string, args []string, log *slog.Logger) int {
	cmd := edition.LookupCommand(args[0])
	if cmd == nil {
		if names := edition.CommandNames(); len(names) > 0 {
			fmt.Fprintf(os.Stderr, "unknown command %q; this build has: %s\n", args[0], strings.Join(names, ", "))
		} else {
			fmt.Fprintf(os.Stderr, "unknown command %q; this build has no commands (usage: atrium-tablinum [-config path])\n", args[0])
		}
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if edition.IsStandalone(args[0]) {
		return cmd(ctx, edition.CommandEnv{Env: edition.Env{Log: log}, Args: args[1:], Stdout: os.Stdout, Stderr: os.Stderr})
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "configuration:", err)
		return 1
	}
	pool, err := db.Open(ctx, cfg.Database.URL)
	if err != nil {
		fmt.Fprintln(os.Stderr, "database:", err)
		return 1
	}
	defer pool.Close()
	env := edition.Env{Pool: pool, BaseURL: cfg.Instance.BaseURL, Log: log, HasSection: !cfg.License.IsZero(), Section: cfg.License.Decode}
	ed, err := edition.Start(ctx, env)
	if err != nil {
		fmt.Fprintln(os.Stderr, "edition:", err)
		return 1
	}
	return cmd(ctx, edition.CommandEnv{Env: env, Edition: ed, Args: args[1:], Stdout: os.Stdout, Stderr: os.Stderr})
}

func run(cfgPath string, log *slog.Logger, level *slog.LevelVar) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	if cfg.Instance.LogLevel != "" {
		_ = level.UnmarshalText([]byte(cfg.Instance.LogLevel))
	}

	if cfg.Audit.Stdout {
		audit.SetSink(os.Stdout)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	migrationURL := cfg.Database.MigrationURL
	if migrationURL == "" {
		migrationURL = cfg.Database.URL
	}
	if migrationURL != cfg.Database.URL {
		// The schema is changed by its owner; the server then runs with the account that cannot.
		mpool, err := db.Open(ctx, migrationURL)
		if err != nil {
			return fmt.Errorf("migration account: %w", err)
		}
		err = db.Migrate(ctx, mpool, db.Embedding{Model: cfg.Embedding.Model, Dimensions: cfg.Embedding.Dimensions, AllowDimensionChange: cfg.Embedding.AllowDimensionChange})
		if err == nil {
			err = db.MigrateEdition(ctx, mpool, edition.Migrations())
		}
		mpool.Close()
		if err != nil {
			return err
		}
	}
	pool, err := db.Open(ctx, cfg.Database.URL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if migrationURL == cfg.Database.URL {
		if err := db.Migrate(ctx, pool, db.Embedding{Model: cfg.Embedding.Model, Dimensions: cfg.Embedding.Dimensions, AllowDimensionChange: cfg.Embedding.AllowDimensionChange}); err != nil {
			return err
		}
		if err := db.MigrateEdition(ctx, pool, edition.Migrations()); err != nil {
			return err
		}
	}
	if super, err := db.IsSuperuser(ctx, pool); err == nil && super {
		log.Warn("The server connects to the database as a superuser: a flaw in it could switch off the triggers that freeze released skills or alter the audit log. See docs/deployment.md, \"Separate database accounts\"")
	}

	emb, err := embed.New(cfg.Embedding.Settings())
	if err != nil {
		return err
	}
	log.Info("Embedding backend", "backend", cfg.Embedding.Backend, "model", cfg.Embedding.Model, "dimensions", cfg.Embedding.Dimensions)

	// The edition of this build (internal/edition).
	ed, err := edition.Start(ctx, edition.Env{Pool: pool, BaseURL: cfg.Instance.BaseURL, Log: log,
		HasSection: !cfg.License.IsZero(), Section: cfg.License.Decode})
	if err != nil {
		return err
	}
	log.Info("Edition", "edition", ed.Name(), "line", product.CurrentLine().Name, "line_date", product.CurrentLine().Coverage().Format("2006-01-02"))

	userStore := users.New(pool, users.Options{BootstrapAdmins: cfg.Auth.BootstrapAdmins, PersonalEnabled: cfg.Spaces.Personal.Enabled, LinkByEmail: cfg.Auth.LinkAccountsByEmail,
		MaxUsers: ed.MaxUsers})
	spaceStore := spaces.New(pool)
	checker := authz.NewChecker(pool, authz.DefaultCacheTTL)
	userStore.OnChange = checker.InvalidateAll
	spaceStore.OnChange = checker.InvalidateAll

	// Notifications are off unless config.yaml turns them on and names connections
	// (docs/design/notifications.md). The edition decides how many connections are used.
	var notifier *notify.Service
	var emitter notify.Emitter
	if cfg.Notifications.Enabled {
		conns := make([]notify.Connection, 0, len(cfg.Notifications.Connections))
		for _, c := range cfg.Notifications.Connections {
			conns = append(conns, notify.Connection{Name: c.Name, Type: c.Type, URL: c.URL, Secret: c.Secret, Host: c.Host, Port: c.Port,
				TLS: c.TLS, Username: c.Username, Password: c.Password, From: c.From})
		}
		notifier = notify.New(pool, userStore, checker, spaceStore, notify.Options{Enabled: true, Connections: conns,
			Limits: func() (int, int) { return edition.NotificationLimits(ed) }, PersonalChoices: func() bool { return edition.PersonalChoices(ed) }, BackgroundTasks: func() bool { return edition.BackgroundTasks(ed) }, AllowPrivateNetworks: cfg.Notifications.AllowPrivateNetworks, Instance: cfg.Instance.ShortName, Product: cfg.Instance.ProductName})
		if _, left := notifier.Connections(); len(left) > 0 {
			log.Warn("Connections for notifications are left out: this edition uses one web hook and one SMTP connection", "left_out", left)
		}
		emitter = notifier
	}

	ing, err := ingest.New(ingest.Config{
		MaxDocumentBytes: cfg.Policy.MaxDocumentBytes,
		Chunk:            chunk.Options{TargetTokens: cfg.Chunking.TargetTokens, MaxTokens: cfg.Chunking.MaxTokens},
		FTSLanguages:     cfg.Search.FTSLanguages,
	}, emb)
	if err != nil {
		return err
	}
	// The limits come from config.yaml; an instance admin overrides them at runtime (admin_quotas)
	// and the override applies to the next write, without a restart.
	quotaStore := quota.New(pool, quota.Defaults{
		Personal: quota.Limits{Documents: cfg.Spaces.Personal.MaxDocuments, Bytes: cfg.Spaces.Personal.MaxBytes,
			Skills: cfg.Skills.PersonalMaxSkills, SkillBytes: cfg.Skills.PersonalMaxBytes, SkillVersions: cfg.Skills.MaxVersionsPerSkill,
			Collections: cfg.Collections.PersonalMaxCollections, Objects: cfg.Collections.PersonalMaxObjects, ObjectBytes: cfg.Collections.PersonalMaxBytes},
		Team: quota.Limits{Documents: cfg.Spaces.Team.MaxDocuments, Bytes: cfg.Spaces.Team.MaxBytes,
			Skills: cfg.Skills.TeamMaxSkills, SkillBytes: cfg.Skills.TeamMaxBytes, SkillVersions: cfg.Skills.MaxVersionsPerSkill,
			Collections: cfg.Collections.TeamMaxCollections, Objects: cfg.Collections.TeamMaxObjects, ObjectBytes: cfg.Collections.TeamMaxBytes},
	})
	shareOpt := share.Options{Enabled: cfg.Sharing.Enabled, MaxPerRecipient: cfg.Sharing.MaxPendingPerRecipient, MaxPerSender: cfg.Sharing.MaxPendingPerSender, Notify: emitter}
	docStore := docs.New(pool, spaceStore, ing, docs.Options{
		Quota:               quotaStore,
		HandoffTTLDays:      cfg.Spaces.HandoffTTLDays,
		DuplicateThreshold:  cfg.Policy.DuplicateThreshold,
		InlineIndexSections: cfg.Policy.InlineIndexSections,
		Share:               shareOpt,
		Notify:              emitter,
	})
	if notifier != nil {
		notifier.SetQuota(quotaStore) // for the storage warnings of the daily report
	}
	skillStore := skills.New(pool, spaceStore, skills.Options{AllowSelfApproval: cfg.Skills.AllowSelfApproval, Quota: quotaStore, Share: shareOpt, Notify: emitter})
	cl := cfg.Collections
	// Indexes on fields of collections are built with the account that owns the schema; the server's
	// own account may not change it. With one account for both, ownerURL stays empty.
	ownerURL := ""
	if migrationURL != cfg.Database.URL {
		ownerURL = migrationURL
	}
	collectionStore := collections.New(pool, spaceStore, docStore, quotaStore, collections.Options{
		AllowIBANFields: cl.AllowIBANFields, MaxUploadBytes: cl.MaxUploadBytes, MaxPartBytes: cl.MaxPartBytes, MaxImportRows: cl.MaxImportRows,
		UploadLinkTTL: cl.UploadLinkTTL, ImportTTL: cl.ImportTTL, MaxPageSize: cl.MaxPageSize, MaxGroups: cl.MaxGroups,
		QueryTimeout: cl.QueryTimeout, ExportTimeout: cl.ExportTimeout, UndoDays: cl.UndoDays,
		MaxFieldIndexes: cl.MaxFieldIndexes, MaxFieldIndexesTotal: cl.MaxFieldIndexesTotal, OwnerURL: ownerURL,
		SlowQuery: cl.SlowQuery, HintRecords: cl.IndexHintMinRecords, HintQueries: cl.IndexHintMinQueries,
	})
	relationStore := relations.New(pool, spaceStore, collectionStore)
	searchSvc, err := search.New(pool, emb, search.Config{
		FTSLanguages: cfg.Search.FTSLanguages, CandidatesPerMethod: cfg.Search.CandidatesPerMethod, RRFK: cfg.Search.RRFK,
		DefaultLimit: cfg.Search.DefaultLimit, MaxLimit: cfg.Search.MaxLimit, HNSWEfSearch: cfg.Search.HNSWEfSearch,
	})
	if err != nil {
		return err
	}

	runner := jobs.New(pool, 5*time.Second)
	// After a change of the embedding model an instance admin starts the rebuild of the vectors
	// (admin_reembed); this task works through it in the background, also across restarts.
	reembedder := reembed.New(pool, emb)
	if cfg.Audit.RetentionDays > 0 {
		keep := time.Duration(cfg.Audit.RetentionDays) * 24 * time.Hour
		runner.AddPeriodic(jobs.Periodic{Name: "audit_retention", Every: 24 * time.Hour, Run: func(ctx context.Context) error {
			n, err := audit.Purge(ctx, pool, keep)
			if n > 0 {
				log.Info("Audit entries purged", "deleted", n, "older_than_days", cfg.Audit.RetentionDays)
			}
			return err
		}})
	}
	// The size of the database once a day, for the growth the daily report names.
	runner.AddPeriodic(jobs.Periodic{Name: "storage_sample", Every: time.Hour, Run: func(ctx context.Context) error {
		_, err := storage.RecordSize(ctx, pool, time.Now())
		return err
	}})
	runner.AddPeriodic(jobs.Periodic{Name: "export_links", Every: time.Hour, Run: func(ctx context.Context) error {
		return mcpserver.PurgeExportLinks(ctx, pool)
	}})
	runner.AddPeriodic(jobs.Periodic{Name: "reembed", Every: time.Minute, Run: reembedder.Run})
	// A long entry is saved with its first sections embedded; this task embeds the rest, so that
	// saving answers at once and does not depend on how long the embedding service needs.
	runner.AddPeriodic(jobs.Periodic{Name: "index_pending", Every: 15 * time.Second, Run: reembedder.IndexPending})
	if notifier != nil {
		// Routes new events, sends what is due with retries, and cleans up.
		runner.AddPeriodic(jobs.Periodic{Name: "notifications", Every: 10 * time.Second, Run: notifier.Run})
	}
	runner.AddPeriodic(jobs.Periodic{Name: "expire_handoffs", Every: time.Hour, Run: func(ctx context.Context) error {
		n, err := docStore.ExpireHandoffs(ctx)
		if n > 0 {
			log.Info("Expired handoffs deleted", "count", n)
		}
		return err
	}})
	// Imports that were not committed in time, the states kept to undo a migration of a collection, and
	// old counts of slow queries.
	runner.AddPeriodic(jobs.Periodic{Name: "collection_cleanup", Every: time.Hour, Run: func(ctx context.Context) error {
		n, err := collectionStore.PurgeImports(ctx)
		if n > 0 {
			log.Info("Expired imports deleted", "count", n)
		}
		if err != nil {
			return err
		}
		if _, err = collectionStore.PurgeBackups(ctx); err != nil {
			return err
		}
		_, err = collectionStore.PurgeSlowQueries(ctx)
		return err
	}})
	// Builds the indexes on fields that admins asked for and drops those they removed or whose
	// collection was deleted. It connects with the account that owns the schema only when there is
	// something to do.
	runner.AddPeriodic(jobs.Periodic{Name: "collection_indexes", Every: 15 * time.Second, Run: collectionStore.MaintainIndexes})
	// Rebuilds of bloated tables and indexes that an instance admin asked for (admin_maintenance); the plan is read-only.
	maint := maintenance.New(pool, maintenance.Options{OwnerURL: ownerURL, AllowRewrite: cfg.Maintenance.AllowRewrite,
		DiskPaths: cfg.Storage.DiskPaths, WarnFreeBytes: uint64(cfg.Storage.WarnFreeGB) << 30})
	runner.AddPeriodic(jobs.Periodic{Name: "maintenance", Every: 15 * time.Second, Run: maint.RunQueued})
	if days := cfg.Spaces.Personal.RetentionDaysAfterOffboarding; days > 0 {
		runner.AddPeriodic(jobs.Periodic{Name: "purge_offboarded", Every: time.Hour, Run: func(ctx context.Context) error {
			n, err := docStore.PurgeOffboarded(ctx, days)
			if n > 0 {
				log.Info("Personal spaces of blocked accounts deleted after the grace period", "count", n)
			}
			return err
		}})
	}

	icon, err := mcpserver.LoadIcon(cfg.Instance.IconFile)
	if err != nil {
		return err
	}
	healthChecks := []mcpserver.HealthCheck{
		{Name: "database", Check: func(ctx context.Context) (string, error) { return "", pool.Ping(ctx) }},
		{Name: "embedder", Check: func(ctx context.Context) (string, error) {
			if sr, ok := emb.(embed.StatusReporter); ok {
				if c := sr.Circuit(); c.Open {
					return "", fmt.Errorf("embedding is paused after repeated failures (%s); search uses full text and background embedding waits, next attempt in %s", c.LastError, c.RetryIn.Round(time.Second))
				}
			}
			return cfg.Embedding.Backend, emb.Ping(ctx)
		}},
		// Informational: sections of another model are still found by full text.
		{Name: "embeddings", Check: func(ctx context.Context) (string, error) {
			st, err := reembedder.Status(ctx)
			if err != nil {
				return "", err
			}
			switch {
			case st.Stale == 0 && st.Pending > 0:
				return fmt.Sprintf("%d of %d sections of new entries are being embedded in the background, found by full text meanwhile", st.Pending, st.Total), nil
			case st.Stale == 0:
				return fmt.Sprintf("all %d sections embedded with %s", st.Total, st.Model), nil
			case st.Requested != nil:
				return fmt.Sprintf("re-embedding under way: %d of %d sections left", st.Stale, st.Total), nil
			}
			return fmt.Sprintf("%d of %d sections not embedded with %s, found by full text only: start admin_reembed", st.Stale, st.Total, st.Model), nil
		}},
		// Informational: an edition problem never makes the instance unhealthy.
		{Name: "edition", Check: func(ctx context.Context) (string, error) { return edition.Probe(ctx, ed) }},
		// A disk that is running low (the limits of the section storage) fails the check, so that the instance admins
		// are told when it changes (health_changed), not only in the daily report. Only the disks are read here: the
		// check runs every minute.
		{Name: "disk_space", Check: func(ctx context.Context) (string, error) {
			st := diskInfo(cfg.Storage)
			lines, low := st.DiskLines()
			detail := strings.Join(lines, "; ")
			if low {
				return "", errors.New(detail)
			}
			return detail, nil
		}},
	}
	for _, hc := range edition.HealthChecks(ed) {
		healthChecks = append(healthChecks, mcpserver.HealthCheck{Name: hc.Name, Check: hc.Check})
	}
	if notifier != nil {
		// Tell the instance admins when a check changes between ok and failing (the notifications check itself is left out).
		watch := make([]notify.Check, 0, len(healthChecks))
		for _, hc := range healthChecks {
			watch = append(watch, notify.Check{Name: hc.Name, Run: hc.Check})
		}
		runner.AddPeriodic(jobs.Periodic{Name: "health_watch", Every: time.Minute, Run: notifier.WatchHealth(watch)})
		// What the daily report of an instance admin says about the server itself.
		notifier.SetSystem(func(ctx context.Context) (notify.SystemInfo, error) {
			var info notify.SystemInfo
			if st, err := reembedder.Status(ctx); err == nil {
				info.Sections = notify.SectionsInfo{Model: st.Model, Total: st.Total, Pending: st.Pending, Stale: st.Stale, Rebuild: st.Requested != nil}
			}
			for _, p := range runner.PeriodicStatus() {
				info.Tasks = append(info.Tasks, notify.TaskRun{Name: p.Name, LastRun: p.LastRun, Err: p.LastErr})
			}
			sort.Slice(info.Tasks, func(i, j int) bool { return info.Tasks[i].Name < info.Tasks[j].Name })
			info.Storage = storageInfo(ctx, pool, cfg.Storage)
			if h, err := maint.Hint(ctx); err == nil && h != nil {
				info.Maintenance = &notify.MaintenanceHint{Objects: h.Objects, Gain: h.Gain}
			}
			if l, ok := edition.Licence(ed); ok {
				info.Licence = &notify.LicenceStatus{Status: l.Status, Valid: l.Valid, Summary: l.Summary, Notice: l.Notice, Expires: l.Expires}
			}
			return info, nil
		})
	}
	healthChecks = append(healthChecks, mcpserver.HealthCheck{Name: "notifications", Check: func(ctx context.Context) (string, error) {
		if notifier == nil {
			return "off", nil
		}
		return notifier.Summary(ctx)
	}})
	mcpSrv := mcpserver.New(
		mcpserver.Deps{
			Users: userStore, Spaces: spaceStore, Docs: docStore, Skills: skillStore, Collections: collectionStore, Relations: relationStore, Quota: quotaStore, Edition: ed, Search: searchSvc, Checker: checker,
			Pool: pool, Jobs: runner, Reembed: reembedder, EmbeddingModel: cfg.Embedding.Model, EmbeddingDimensions: cfg.Embedding.Dimensions,
			SupportConfig: cfg.SupportSummary(),
			Health:        healthChecks, Notify: notifier,
			Storage:     func(ctx context.Context) *notify.StorageInfo { return storageInfo(ctx, pool, cfg.Storage) },
			Maintenance: maint,
		},
		mcpserver.Settings{
			ProductName: cfg.Instance.ProductName, ShortName: cfg.Instance.ShortName, OrganizationName: cfg.Instance.OrganizationName,
			BaseURL: cfg.Instance.BaseURL,
			IconURL: strings.TrimRight(cfg.Instance.BaseURL, "/") + "/icon", IconMIME: icon.MIME,
			HandoffTTLDays: cfg.Spaces.HandoffTTLDays, DescriptionOverrides: cfg.Tools.Descriptions,
			DefaultSpaceByGroup: cfg.Spaces.DefaultSpaceByGr, WritesPerMinute: cfg.Policy.RateLimitWritesPerMinute, ServiceWritesPerMinute: cfg.Policy.RateLimitServiceWritesPerMinute, ReadsPerMinute: cfg.Policy.RateLimitReadsPerMinute,
			PersonalRetentionDays: cfg.Spaces.Personal.RetentionDaysAfterOffboarding,
			SharingEnabled:        cfg.Sharing.Enabled,
			// A reverse proxy on the same host reaches us via loopback with the public Host header.
			DisableHostProtection: len(cfg.Instance.TrustedProxies) > 0,
		})

	proxies, err := httpx.ParseProxies(cfg.Instance.TrustedProxies)
	if err != nil {
		return err
	}
	// The names come from the configuration on the first start; afterwards the database decides.
	if err := mcpSrv.InitIdentity(ctx); err != nil {
		return err
	}
	if notifier != nil {
		notifier.SetInstanceName(mcpSrv.ShortName) // mails carry the name an instance admin set, not the first-start value
	}

	mux := http.NewServeMux()

	var verifier auth.TokenVerifier
	resourceMetadataURL := ""
	allowStore := allowlist.New(pool)
	mcpSrv.Allowlist = allowStore
	for _, pc := range cfg.Auth.Providers {
		mcpSrv.LoginProviders = append(mcpSrv.LoginProviders, mcpserver.LoginProvider{
			ID: pc.ID, Type: pc.Type, Domains: pc.AllowedDomains, Emails: pc.AllowedEmails, Tenants: pc.AllowedTenants})
	}
	if len(cfg.Auth.Providers) > 0 {
		providers := make([]idp.Provider, 0, len(cfg.Auth.Providers))
		for _, pc := range cfg.Auth.Providers {
			p, err := idp.New(pc)
			if err != nil {
				return err
			}
			if a, ok := p.(idp.AdditionsSetter); ok {
				a.SetAdditions(allowStore)
			}
			providers = append(providers, p)
		}
		oauthSrv := oauth.NewServer(oauth.Config{
			BaseURL: cfg.Instance.BaseURL, ProductName: cfg.Instance.ProductName,
			AllowedRedirect: cfg.Auth.AllowedRedirectURIs, AllowLoopback: cfg.Auth.AllowLoopbackRedirects, TrustedProxies: proxies,
		}, oauth.NewStore(pool, cfg.Auth.AccessTokenTTL, cfg.Auth.RefreshTokenTTL).WithSessionMaxAge(cfg.Auth.SessionMaxAge), userStore, providers)
		oauthSrv.Register(mux)
		runner.AddPeriodic(jobs.Periodic{Name: "oauth_cleanup", Every: time.Hour, Run: oauthSrv.Cleanup})
		mcpSrv.RevokeTokens = oauthSrv.RevokeUser // offboarding
		mcpSrv.RevokeAllTokens = oauthSrv.RevokeAll
		mcpSrv.ListSessions = func(ctx context.Context, user uuid.UUID) ([]mcpserver.SessionInfo, error) {
			list, err := oauthSrv.Sessions(ctx, user)
			out := make([]mcpserver.SessionInfo, 0, len(list))
			for _, x := range list {
				out = append(out, mcpserver.SessionInfo{ClientID: x.ClientID, Client: x.ClientName, Started: x.Started, LastUsed: x.LastUsed})
			}
			return out, err
		}
		mcpSrv.RevokeClient = oauthSrv.RevokeClient
		verifier = oauthSrv.Verifier()
		resourceMetadataURL = oauthSrv.ResourceMetadataURL()
	}
	// Tokens of an edition (service accounts) are checked before the OAuth tokens. The edition decides
	// whether a token is one of its own; anything else falls through.
	if tv, ok := ed.(edition.TokenVerifier); ok {
		verifier = devFirst(tv.Verifier(), verifier)
	}
	if cfg.Instance.DevMode {
		log.Warn("dev_mode is active - not suitable for production", "user", cfg.Instance.DevUser)
		verifier = devFirst(mcpserver.DevVerifier(userStore, cfg.Instance.DevToken, cfg.Instance.DevUser), verifier)
	}

	mux.Handle("/mcp", mcpSrv.Handler(verifier, resourceMetadataURL))
	mux.Handle("GET /icon", icon.Handler())
	mux.Handle("GET /favicon.ico", icon.Handler())
	mux.Handle("GET /skills/export/{space}/{name}", mcpSrv.SkillExportHandler(verifier, resourceMetadataURL))
	mux.Handle("GET /export/{token}", mcpSrv.ExportHandler())
	mux.Handle("POST /import/{token}", mcpSrv.ImportHandler())
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	// The embedding service is not asked: without it Atrium still answers, with full text search. admin_health and
	// the notice health_changed report it.
	var stopping atomic.Bool
	mux.Handle("GET /readyz", readiness(log, &stopping, func(ctx context.Context) error {
		if err := pool.Ping(ctx); err != nil {
			return fmt.Errorf("database unreachable: %w", err)
		}
		return nil
	}))

	// Before the background tasks start: with a port that is in use there is nothing to wait for.
	ln, err := net.Listen("tcp", cfg.Instance.Listen)
	if err != nil {
		return err
	}
	if err := runner.Start(ctx); err != nil {
		return err
	}
	defer runner.Wait()

	// The read timeouts bound only the request (headers and body), so open streams (SSE) are not cut,
	// but a client that sends a body byte by byte cannot hold a connection forever.
	srv := &http.Server{Addr: cfg.Instance.Listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout: time.Minute, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10}
	log.Info("Server starting", "product", cfg.Instance.ProductName, "listen", cfg.Instance.Listen, "base_url", cfg.Instance.BaseURL)
	return serve(ctx, stop, srv, ln, log, &stopping, cfg.Instance.ShutdownDelay)
}

// drainTime is how long open requests get to finish once the server takes no new ones.
const drainTime = 10 * time.Second

// serve answers requests until ctx ends. Then it first says so in /readyz (stopping) and goes on for delay, so that a
// load balancer stops sending; after that it takes no new requests and waits for the open ones. A second signal ends
// the process at once (release gives the signals back).
func serve(ctx context.Context, release func(), srv *http.Server, ln net.Listener, log *slog.Logger, stopping *atomic.Bool, delay time.Duration) error {
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(ln) }()
	select {
	case err := <-failed:
		release() // ends the background tasks, too
		return err
	case <-ctx.Done():
	}
	release()
	stopping.Store(true)
	log.Info("Server stopping", "delay", delay)
	select {
	case err := <-failed:
		return err
	case <-time.After(delay):
	}
	sctx, cancel := context.WithTimeout(context.Background(), drainTime)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		log.Warn("Requests were still open when the server stopped", "error", err)
		_ = srv.Close()
	}
	return nil
}

// devFirst asks the first verifier (the static dev token, or the tokens of an edition) and otherwise
// defers to the next one (the OAuth verifier, if any). Only a token the first does not know falls through.
func devFirst(dev, next auth.TokenVerifier) auth.TokenVerifier {
	return func(ctx context.Context, token string, r *http.Request) (*auth.TokenInfo, error) {
		info, err := dev(ctx, token, r)
		if err == nil || next == nil || !errors.Is(err, auth.ErrInvalidToken) {
			return info, err
		}
		return next(ctx, token, r)
	}
}

// readiness answers /readyz. The endpoint is public, so it says only ok or not ready (what is
// wrong goes to the log, and admin_health shows it to admins), and a result is reused for a few
// seconds so that polling it cannot be used to hammer the database.
func readiness(log *slog.Logger, stopping *atomic.Bool, check func(context.Context) error) http.Handler {
	var (
		mu      sync.Mutex
		checked time.Time
		ready   bool
	)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if stopping.Load() {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		mu.Lock()
		if time.Since(checked) > 5*time.Second {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
			err := check(ctx)
			cancel()
			if err != nil && (ready || checked.IsZero()) {
				log.Warn("Not ready", "reason", err)
			}
			ready, checked = err == nil, time.Now()
		}
		ok := ready
		mu.Unlock()
		if !ok {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok"))
	})
}
