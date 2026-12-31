// Package config loads and validates config.yaml. Secrets are referenced as ${ENV_VAR}
// in the YAML and expanded from the environment before parsing.
package config

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/behringer24/atrium-tablinum/internal/embed"
	"github.com/behringer24/atrium-tablinum/internal/product"
)

type Config struct {
	Instance  Instance  `yaml:"instance"`
	Auth      Auth      `yaml:"auth"`
	Database  Database  `yaml:"database"`
	Embedding Embedding `yaml:"embedding"`
	Reranker  Reranker  `yaml:"reranker"`
	Search    Search    `yaml:"search"`
	Chunking  Chunking  `yaml:"chunking"`
	Audit     Audit     `yaml:"audit"`
	Spaces    Spaces    `yaml:"spaces"`
	Policy    Policy    `yaml:"policy"`
	Tools     Tools     `yaml:"tools"`
	Skills    Skills    `yaml:"skills"`
	Sharing   Sharing   `yaml:"sharing"`
	// Collections are the limits and switches of collections (typed records, docs/collections.md).
	Collections Collections `yaml:"collections"`
	// Notifications are the connections that notices go through; off by default.
	Notifications Notifications `yaml:"notifications"`
	// Storage says which disks the daily report of an instance admin looks at and when free space is low.
	Storage Storage `yaml:"storage"`
	// Maintenance sets what admin_maintenance (rebuilding bloated tables and indexes) may do.
	Maintenance Maintenance `yaml:"maintenance"`
	// License is opaque here: only the edition that supports a licence knows its keys (internal/edition).
	License yaml.Node `yaml:"license"`
}

type Instance struct {
	ProductName string `yaml:"product_name"`
	// ShortName is the form users say in a chat. Empty = "Atrium" for the default product
	// name, otherwise the product name itself.
	ShortName        string `yaml:"short_name"`
	OrganizationName string `yaml:"organization_name"`
	// IconFile is an image (svg, png, ico, jpg, webp; up to 256 KB) shown as favicon and in the
	// server info. Empty = the built-in Atrium icon.
	IconFile string `yaml:"icon_file"`
	// LogLevel is debug, info (default), warn or error. debug adds one line per MCP request
	// (method, tool, resource URI, client), useful to see which route a client takes.
	LogLevel string `yaml:"log_level"`
	// BaseURL is the public HTTPS address clients see. It is the same whether TLS is
	// terminated by the bundled nginx, an existing reverse proxy or a tunnel.
	BaseURL string `yaml:"base_url"`
	Listen  string `yaml:"listen"`
	// ShutdownDelay is how long the server goes on answering after it was told to stop, while /readyz says "not
	// ready", so that a load balancer takes it out first. 0 = it stops at once.
	ShutdownDelay time.Duration `yaml:"shutdown_delay"`
	DevMode       bool          `yaml:"dev_mode"`
	// TrustedProxies lists CIDRs (or single IPs) whose X-Forwarded-For/-Proto/-Host
	// headers are honoured. Empty = the server is reached directly and ignores them.
	TrustedProxies []string `yaml:"trusted_proxies"`
	// DevToken is the static bearer token accepted when dev_mode is on. Empty = the
	// server requires one (it is never generated or logged). DevUser is the account it maps to.
	DevToken string `yaml:"dev_token"`
	DevUser  string `yaml:"dev_user"`
}

type Auth struct {
	Providers       []Provider    `yaml:"providers"`
	BootstrapAdmins []string      `yaml:"bootstrap_admins"`
	AccessTokenTTL  time.Duration `yaml:"access_token_ttl"`
	RefreshTokenTTL time.Duration `yaml:"refresh_token_ttl"`
	// SessionMaxAge is the absolute lifetime of a login per client; after it the user logs in
	// again even if the connection is used all the time. 0 = unlimited.
	SessionMaxAge time.Duration `yaml:"session_max_age"`
	// LinkAccountsByEmail lets a login through a second provider take over the account with
	// the same e-mail. Off by default, see users.Options.LinkByEmail.
	LinkAccountsByEmail bool `yaml:"link_accounts_by_email"`
	// AllowedRedirectURIs are the callback URLs dynamic clients may register. A trailing
	// "*" matches any suffix (e.g. https://chatgpt.com/connector/oauth/*).
	AllowedRedirectURIs []string `yaml:"allowed_redirect_uris"`
	// AllowLoopbackRedirects also accepts http://localhost, 127.0.0.1 and [::1] with any
	// port, which local clients such as Claude Code use (RFC 8252).
	AllowLoopbackRedirects bool `yaml:"allow_loopback_redirects"`
}

type Provider struct {
	ID             string   `yaml:"id"`
	Type           string   `yaml:"type"` // google | entra | oidc
	Issuer         string   `yaml:"issuer"`
	ClientID       string   `yaml:"client_id"`
	ClientSecret   string   `yaml:"client_secret"`
	AllowedDomains []string `yaml:"allowed_domains"`
	// AllowedEmails admits individual addresses in addition to the domains (google, oidc),
	// e.g. private Gmail accounts without a Workspace domain.
	AllowedEmails  []string `yaml:"allowed_emails"`
	AllowedTenants []string `yaml:"allowed_tenants"`
	// GroupsClaim: for entra a bool-like switch (any non-empty value enables it),
	// for oidc the claim name. Kept as string so both shapes of the example parse.
	GroupsClaim string `yaml:"groups_claim"`
	// AllowUnverifiedEmail accepts generic OIDC logins whose ID token lacks
	// email_verified=true. Only for IdPs that never send the claim.
	AllowUnverifiedEmail bool `yaml:"allow_unverified_email"`
	// EmailTrusted (type entra only) treats the e-mail addresses of the allowed tenants as
	// verified, so that they may be linked to existing accounts and used for bootstrap admins.
	// Set it only for a tenant whose users cannot choose their own address and that has no
	// guests. Default false.
	EmailTrusted bool `yaml:"email_trusted"`
}

type Database struct {
	// URL is the account the server runs with.
	URL string `yaml:"url"`
	// MigrationURL, if set, is the account that applies the schema migrations at start (it owns the
	// schema); URL can then be an account that cannot change the schema, disable triggers or alter
	// the audit log. Empty = the migrations run with URL, as before. scripts/db-roles.sql sets both
	// accounts up (docs/deployment.md, "Separate database accounts"). The environment variable
	// DATABASE_MIGRATION_URL sets it when the file leaves it empty.
	MigrationURL string `yaml:"migration_url"`
}

type Embedding struct {
	Backend    string `yaml:"backend"` // tei | openai | bedrock (see embed.Backends)
	URL        string `yaml:"url"`
	Model      string `yaml:"model"`
	Dimensions int    `yaml:"dimensions"`
	APIKey     string `yaml:"api_key"`
	// QueryPrefix and DocumentPrefix are put in front of every text, for models that
	// need them (E5: "query: " / "passage: ").
	QueryPrefix    string `yaml:"query_prefix"`
	DocumentPrefix string `yaml:"document_prefix"`
	// Timeout bounds one request to the embedding backend.
	Timeout time.Duration `yaml:"timeout"`
	// MaxConcurrent bounds the requests to the embedding backend that run at the same time; further
	// ones wait. Default 4.
	MaxConcurrent int `yaml:"max_concurrent"`
	// Options are the settings only one backend knows; see docs/embedding.md.
	Options map[string]string `yaml:"options"`
	// AllowDimensionChange lets one start with a dimension other than the database's rebuild the
	// vector column: all vectors are dropped and admin_reembed builds them again. Off by default;
	// set it for that one start only.
	AllowDimensionChange bool `yaml:"allow_dimension_change"`
}

// Settings converts the config section for the embed package.
func (e Embedding) Settings() embed.Settings {
	return embed.Settings{
		Backend: e.Backend, URL: e.URL, Model: e.Model, Dimensions: e.Dimensions, APIKey: e.APIKey,
		QueryPrefix: e.QueryPrefix, DocumentPrefix: e.DocumentPrefix, Timeout: e.Timeout, MaxConcurrent: e.MaxConcurrent, Options: e.Options,
	}
}

type Reranker struct {
	Enabled    bool   `yaml:"enabled"`
	Backend    string `yaml:"backend"`
	URL        string `yaml:"url"`
	Candidates int    `yaml:"candidates"`
}

type Search struct {
	FTSLanguages        []string `yaml:"fts_languages"`
	CandidatesPerMethod int      `yaml:"candidates_per_method"`
	RRFK                int      `yaml:"rrf_k"`
	DefaultLimit        int      `yaml:"default_limit"`
	MaxLimit            int      `yaml:"max_limit"`
	HNSWEfSearch        int      `yaml:"hnsw_ef_search"`
}

type Chunking struct {
	TargetTokens int `yaml:"target_tokens"`
	MaxTokens    int `yaml:"max_tokens"`
}

type Spaces struct {
	Personal         PersonalSpaces    `yaml:"personal"`
	Team             TeamSpaces        `yaml:"team"`
	HandoffTTLDays   int               `yaml:"handoff_ttl_days"`
	DefaultSpaceByGr map[string]string `yaml:"default_space_by_group"`
}

// Audit controls where the audit log goes besides the database table.
type Audit struct {
	// Stdout writes every audit event as one JSON line ("log":"audit") to the standard output, for a
	// log collector. The application log goes to the standard error. Off by default.
	Stdout bool `yaml:"stdout"`
	// RetentionDays deletes entries older than this many days from the table, daily. 0 keeps them
	// for ever; otherwise at least audit.MinRetentionDays (30).
	RetentionDays int `yaml:"retention_days"`
}

// MinAuditRetentionDays is the shortest retention the database accepts.
const MinAuditRetentionDays = 30

type PersonalSpaces struct {
	Enabled                       bool  `yaml:"enabled"`
	MaxDocuments                  int   `yaml:"max_documents"`
	MaxBytes                      int64 `yaml:"max_bytes"`
	RetentionDaysAfterOffboarding int   `yaml:"retention_days_after_offboarding"`
}

// TeamSpaces are the default limits of every team space; an instance admin changes them at runtime
// (admin_quotas), per space or for all. 0 = unlimited.
type TeamSpaces struct {
	MaxDocuments int   `yaml:"max_documents"`
	MaxBytes     int64 `yaml:"max_bytes"`
}

type Policy struct {
	DuplicateThreshold       float64 `yaml:"duplicate_threshold"`
	MaxDocumentBytes         int     `yaml:"max_document_bytes"`
	RateLimitWritesPerMinute int     `yaml:"rate_limit_writes_per_minute"`
	// RateLimitServiceWritesPerMinute is the same limit for service accounts, which write in bursts (a
	// sync of many files); 0 = unlimited.
	RateLimitServiceWritesPerMinute int `yaml:"rate_limit_service_writes_per_minute"`
	// RateLimitReadsPerMinute caps search, read and list calls per user (each search costs an
	// embedding); 0 = unlimited.
	RateLimitReadsPerMinute int `yaml:"rate_limit_reads_per_minute"`
	// InlineIndexSections is how many sections of an entry are embedded while it is being saved. The
	// embedding service needs seconds for each section, so by default (-1) none is: the entry is saved at
	// once and a background task embeds it; it is found by full text until then. A number above 0 embeds
	// that many sections first (so the duplicate check can compare by meaning at once), 0 = every section
	// before answering (a long entry can then outlast the client's patience).
	InlineIndexSections int `yaml:"inline_index_sections"`
}

// Skills configures the skill registry (docs/skills.md).
type Skills struct {
	// AllowSelfApproval lets the author of a skill version also approve it. Off by default;
	// meant for small installations with a single curator.
	AllowSelfApproval bool `yaml:"allow_self_approval"`
	// PersonalMaxSkills and PersonalMaxBytes limit one personal space (count of skills, stored
	// file bytes over all versions); MaxVersionsPerSkill limits the versions of one skill in any
	// space. 0 = unlimited.
	PersonalMaxSkills   int   `yaml:"personal_max_skills"`
	PersonalMaxBytes    int64 `yaml:"personal_max_bytes"`
	MaxVersionsPerSkill int   `yaml:"max_versions_per_skill"`
	// TeamMaxSkills and TeamMaxBytes are the defaults for every team space (count of skills, file
	// bytes over all versions). 0 = unlimited.
	TeamMaxSkills int   `yaml:"team_max_skills"`
	TeamMaxBytes  int64 `yaml:"team_max_bytes"`
}

// Sharing configures sending a knowledge entry or a skill to another user's personal space, where
// the recipient reviews it. Off by default.
type Sharing struct {
	Enabled bool `yaml:"enabled"`
	// MaxPendingPerRecipient caps the received items (drafts and returned ones, sent by anybody)
	// that wait in one personal space; MaxPendingPerSender those of one sender in one personal
	// space. They keep somebody from filling another user's review list.
	MaxPendingPerRecipient int `yaml:"max_pending_per_recipient"`
	MaxPendingPerSender    int `yaml:"max_pending_per_sender"`
}

type Tools struct {
	Descriptions map[string]string `yaml:"descriptions"`
}

// Collections holds the limits of collections. The counts per space are defaults that an instance
// admin overrides at runtime with admin_quotas; the rest applies to every call. 0 = unlimited where
// a count is meant.
type Collections struct {
	PersonalMaxCollections int   `yaml:"personal_max_collections"`
	PersonalMaxObjects     int   `yaml:"personal_max_objects"`
	PersonalMaxBytes       int64 `yaml:"personal_max_bytes"`
	TeamMaxCollections     int   `yaml:"team_max_collections"`
	TeamMaxObjects         int   `yaml:"team_max_objects"`
	TeamMaxBytes           int64 `yaml:"team_max_bytes"`
	// AllowIBANFields lets a space admin mark a field whose values may be IBANs (bank details of
	// partners, for example). Off by default: every other field, and every entry, keeps refusing them.
	AllowIBANFields bool `yaml:"allow_iban_fields"`
	// MaxUploadBytes limits one file sent to a one-time upload link, MaxPartBytes one part of CSV sent
	// through the chat, MaxImportRows the rows of one import.
	MaxUploadBytes int64 `yaml:"max_upload_bytes"`
	MaxPartBytes   int   `yaml:"max_part_bytes"`
	MaxImportRows  int   `yaml:"max_import_rows"`
	// UploadLinkTTL is how long an upload link works; ImportTTL how long an import that was not
	// committed is kept.
	UploadLinkTTL time.Duration `yaml:"upload_link_ttl"`
	ImportTTL     time.Duration `yaml:"import_ttl"`
	// MaxPageSize, MaxGroups and QueryTimeout limit one query.
	MaxPageSize  int           `yaml:"max_page_size"`
	MaxGroups    int           `yaml:"max_groups"`
	QueryTimeout time.Duration `yaml:"query_timeout"`
	// ExportTimeout limits one export of records (export_objects), which reads them all at once.
	ExportTimeout time.Duration `yaml:"export_timeout"`
	// UndoDays is how long the state before a schema change is kept so that the change can be undone.
	UndoDays int `yaml:"undo_days"`
	// MaxFieldIndexes is the most indexes on fields an admin may set on one collection (0 = none, and
	// no hints); MaxFieldIndexesTotal those of all collections together (0 = no limit).
	MaxFieldIndexes      int `yaml:"max_field_indexes"`
	MaxFieldIndexesTotal int `yaml:"max_field_indexes_total"`
	// A query slower than SlowQuery (or one that hit QueryTimeout) that sorts by a field without an
	// index, or whose range comparison on one picks out at most one in ten records, is counted; once a
	// collection holds IndexHintMinRecords records and IndexHintMinQueries such queries of one field
	// were counted in 14 days, its admins get the hint that an index on the field would pay off.
	SlowQuery           time.Duration `yaml:"slow_query"`
	IndexHintMinRecords int           `yaml:"index_hint_min_records"`
	IndexHintMinQueries int           `yaml:"index_hint_min_queries"`
}

// Defaults returns the configuration used for every field the YAML leaves out.
func Defaults() Config {
	return Config{
		Instance: Instance{
			ProductName: product.DefaultName,
			Listen:      ":8080",
			DevUser:     "dev@example.test",
		},
		Auth: Auth{
			AccessTokenTTL:         time.Hour,
			RefreshTokenTTL:        720 * time.Hour,
			SessionMaxAge:          2160 * time.Hour,
			AllowLoopbackRedirects: true,
		},
		Embedding: Embedding{Backend: "tei", Model: "BAAI/bge-m3", Dimensions: 1024, Timeout: 60 * time.Second, MaxConcurrent: 4},
		Reranker:  Reranker{Backend: "tei", Candidates: 30},
		Search: Search{
			FTSLanguages:        []string{"german", "english", "simple"},
			CandidatesPerMethod: 50,
			RRFK:                60,
			DefaultLimit:        5,
			MaxLimit:            20,
			HNSWEfSearch:        100,
		},
		Chunking: Chunking{TargetTokens: 500, MaxTokens: 800},
		Spaces: Spaces{
			Personal: PersonalSpaces{
				Enabled:                       true,
				MaxDocuments:                  500,
				MaxBytes:                      10 << 20,
				RetentionDaysAfterOffboarding: 30,
			},
			Team:           TeamSpaces{MaxDocuments: 5000, MaxBytes: 200 << 20},
			HandoffTTLDays: 14,
		},
		Skills:  Skills{PersonalMaxSkills: 50, PersonalMaxBytes: 5 << 20, MaxVersionsPerSkill: 100, TeamMaxSkills: 300, TeamMaxBytes: 50 << 20},
		Sharing: Sharing{MaxPendingPerRecipient: 20, MaxPendingPerSender: 3},
		Storage: Storage{WarnFreePercent: 15, WarnFreeGB: 2},
		Collections: Collections{
			PersonalMaxCollections: 10, PersonalMaxObjects: 50000, PersonalMaxBytes: 50 << 20,
			TeamMaxCollections: 50, TeamMaxObjects: 1000000, TeamMaxBytes: 1 << 30,
			MaxUploadBytes: 100 << 20, MaxPartBytes: 1 << 20, MaxImportRows: 500000,
			UploadLinkTTL: 15 * time.Minute, ImportTTL: 24 * time.Hour,
			MaxPageSize: 1000, MaxGroups: 10000, QueryTimeout: 15 * time.Second, ExportTimeout: 30 * time.Minute, UndoDays: 14,
			MaxFieldIndexes: 5, MaxFieldIndexesTotal: 100,
			SlowQuery: time.Second, IndexHintMinRecords: 10000, IndexHintMinQueries: 5,
		},
		Policy: Policy{
			DuplicateThreshold:              0.90,
			MaxDocumentBytes:                200000,
			RateLimitWritesPerMinute:        20,
			RateLimitServiceWritesPerMinute: 600,
			RateLimitReadsPerMinute:         120,
			InlineIndexSections:             -1,
		},
	}
}

// envRef matches ${VAR} and ${VAR:-default}. With a default, an unset or empty variable yields the
// default instead of an error, so optional settings need no entry in the environment.
var envRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}`)

// Load reads path, expands ${VAR} references, applies defaults and validates.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config: %w", err)
	}
	return Parse(raw, os.LookupEnv)
}

// Parse is Load without the file system; lookup resolves ${VAR} references.
func Parse(raw []byte, lookup func(string) (string, bool)) (*Config, error) {
	var missing []string
	expanded := envRef.ReplaceAllStringFunc(string(raw), func(m string) string {
		parts := envRef.FindStringSubmatch(m)
		name := parts[1]
		v, ok := lookup(name)
		if !ok || v == "" {
			if strings.HasPrefix(m, "${"+name+":-") {
				return parts[2]
			}
			missing = append(missing, name)
		}
		return v
	})
	// A ${VAR} inside a YAML comment must not fail the load, so only report
	// variables that survive in non-comment lines.
	missing = filterUncommented(string(raw), missing)
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing environment variables: %s", strings.Join(dedupe(missing), ", "))
	}

	cfg := Defaults()
	dec := yaml.NewDecoder(strings.NewReader(expanded))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("parsing config: %w", err)
	}
	if v, ok := lookup("DATABASE_MIGRATION_URL"); ok && v != "" && cfg.Database.MigrationURL == "" {
		// The compose setup passes the migration account through the environment, so that a
		// config.yaml written before the two accounts existed keeps working.
		cfg.Database.MigrationURL = v
	}
	if cfg.Instance.ShortName == "" {
		cfg.Instance.ShortName = cfg.Instance.ProductName
		if cfg.Instance.ProductName == product.DefaultName {
			cfg.Instance.ShortName = product.DefaultShortName
		}
	}
	cfg.Notifications.defaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// Validate checks cross-field rules and returns all problems at once.
func (c *Config) Validate() error {
	var errs []string
	add := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }

	if c.Instance.ProductName == "" {
		add("instance.product_name must not be empty")
	}
	if c.Skills.PersonalMaxSkills < 0 || c.Skills.PersonalMaxBytes < 0 || c.Skills.MaxVersionsPerSkill < 0 || c.Skills.TeamMaxSkills < 0 || c.Skills.TeamMaxBytes < 0 || c.Spaces.Team.MaxDocuments < 0 || c.Spaces.Team.MaxBytes < 0 {
		add("skills quotas must not be negative (0 = unlimited)")
	}
	if cl := c.Collections; cl.PersonalMaxCollections < 0 || cl.PersonalMaxObjects < 0 || cl.PersonalMaxBytes < 0 ||
		cl.TeamMaxCollections < 0 || cl.TeamMaxObjects < 0 || cl.TeamMaxBytes < 0 {
		add("collections quotas must not be negative (0 = unlimited)")
	}
	if cl := c.Collections; cl.MaxUploadBytes < 1 || cl.MaxPartBytes < 1 || cl.MaxImportRows < 1 || cl.UploadLinkTTL < time.Minute ||
		cl.ImportTTL < time.Hour || cl.MaxPageSize < 1 || cl.MaxGroups < 1 || cl.QueryTimeout < time.Second || cl.ExportTimeout < time.Minute || cl.UndoDays < 0 {
		add("collections: max_upload_bytes, max_part_bytes, max_import_rows, max_page_size and max_groups must be positive, upload_link_ttl at least 1m, import_ttl at least 1h, query_timeout at least 1s, export_timeout at least 1m, undo_days 0 or more")
	}
	if cl := c.Collections; cl.MaxFieldIndexes < 0 || cl.MaxFieldIndexesTotal < 0 || cl.SlowQuery < 100*time.Millisecond ||
		cl.IndexHintMinRecords < 1 || cl.IndexHintMinQueries < 1 {
		add("collections: max_field_indexes and max_field_indexes_total must not be negative, slow_query must be at least 100ms, index_hint_min_records and index_hint_min_queries at least 1")
	}
	switch c.Instance.LogLevel {
	case "", "debug", "info", "warn", "error":
	default:
		add("instance.log_level must be debug, info, warn or error")
	}
	if c.Instance.Listen == "" {
		add("instance.listen must not be empty")
	}
	if c.Instance.ShutdownDelay < 0 || c.Instance.ShutdownDelay > 5*time.Minute {
		add("instance.shutdown_delay must be between 0 and 5m")
	}
	if u, err := url.Parse(c.Instance.BaseURL); err != nil || u.Host == "" {
		add("instance.base_url must be an absolute URL")
	} else if u.Scheme != "https" && !(c.Instance.DevMode && isLoopback(u.Hostname())) {
		add("instance.base_url must use https (http only with dev_mode and localhost)")
	}
	for _, p := range c.Instance.TrustedProxies {
		if !validIPOrCIDR(p) {
			add("instance.trusted_proxies: %q is neither an IP nor a CIDR", p)
		}
	}
	if d := c.Audit.RetentionDays; d != 0 && d < MinAuditRetentionDays {
		add("audit.retention_days must be 0 (keep for ever) or at least %d", MinAuditRetentionDays)
	}
	if c.Instance.DevMode {
		// A static token without expiry is only acceptable where nobody else can reach it.
		if u, err := url.Parse(c.Instance.BaseURL); err == nil && !isLoopback(u.Hostname()) {
			add("instance.dev_mode is only allowed with a base_url on localhost")
		}
		if !loopbackListen(c.Instance.Listen) {
			add("instance.dev_mode needs instance.listen on loopback (e.g. \"127.0.0.1:8080\"), otherwise the static dev token is reachable from the network")
		}
		if c.Instance.DevToken == "" {
			add("instance.dev_mode needs its own instance.dev_token (at least 16 characters); it is no longer generated and logged")
		}
	}
	if c.Instance.DevToken != "" && !c.Instance.DevMode {
		add("instance.dev_token is only allowed with dev_mode")
	}
	if c.Instance.DevToken != "" && len(c.Instance.DevToken) < 16 {
		add("instance.dev_token must be at least 16 characters")
	}
	if c.Database.URL == "" {
		add("database.url is missing")
	}

	if len(c.Auth.Providers) == 0 && !c.Instance.DevMode {
		add("auth.providers: at least one Identity Provider required (or dev_mode)")
	}
	seen := map[string]bool{}
	for i, p := range c.Auth.Providers {
		at := fmt.Sprintf("auth.providers[%d]", i)
		if p.ID == "" || seen[p.ID] {
			add("%s.id is missing or duplicated", at)
		}
		seen[p.ID] = true
		if p.ClientID == "" || p.ClientSecret == "" {
			add("%s: client_id and client_secret required", at)
		}
		switch p.Type {
		case "google":
			if len(p.AllowedDomains) == 0 && len(p.AllowedEmails) == 0 {
				add("%s: allowed_domains or allowed_emails required", at)
			}
		case "entra":
			if len(p.AllowedTenants) == 0 {
				add("%s: allowed_tenants required", at)
			}
			if len(p.AllowedEmails) > 0 {
				add("%s: allowed_emails is not supported for entra", at)
			}
		case "oidc":
			if p.Issuer == "" {
				add("%s: issuer required", at)
			}
			if len(p.AllowedDomains) == 0 && len(p.AllowedEmails) == 0 {
				add("%s: allowed_domains or allowed_emails required", at)
			}
		default:
			add("%s.type %q unknown (google | entra | oidc)", at, p.Type)
		}
		if p.EmailTrusted && p.Type != "entra" {
			add("%s: email_trusted only applies to type entra (Google and OIDC send email_verified)", at)
		}
	}
	for _, u := range c.Auth.AllowedRedirectURIs {
		base := strings.TrimSuffix(u, "*")
		if strings.HasSuffix(u, "*") && !strings.HasSuffix(base, "/") {
			add("auth.allowed_redirect_uris: %q must have a / before the * (\"https://host/path/*\"), otherwise it also matches other hosts", u)
		}
		if pu, err := url.Parse(base); err != nil || pu.Scheme != "https" || pu.Host == "" || pu.Fragment != "" {
			add("auth.allowed_redirect_uris: %q must be an https URL", u)
		}
	}
	if c.Auth.AccessTokenTTL <= 0 || c.Auth.RefreshTokenTTL <= 0 {
		add("auth: token TTLs must be positive")
	}

	if c.Embedding.Dimensions <= 0 || c.Embedding.Dimensions > 2000 {
		// pgvector indexes at most 2000 dimensions with HNSW.
		add("embedding.dimensions must be between 1 and 2000")
	} else if err := embed.Validate(c.Embedding.Settings()); err != nil {
		add("%s", err)
	}
	if c.Reranker.Enabled && c.Reranker.URL == "" {
		add("reranker.url is missing")
	}

	hasSimple := false
	for _, l := range c.Search.FTSLanguages {
		if l == "simple" {
			hasSimple = true
		}
	}
	if !hasSimple {
		add(`search.fts_languages must contain "simple"`)
	}
	if c.Search.DefaultLimit < 1 || c.Search.DefaultLimit > c.Search.MaxLimit {
		add("search: default_limit must be between 1 and max_limit")
	}
	if c.Search.CandidatesPerMethod < 1 || c.Search.RRFK < 1 {
		add("search: candidates_per_method and rrf_k must be positive")
	}
	if c.Chunking.TargetTokens < 1 || c.Chunking.MaxTokens < c.Chunking.TargetTokens {
		add("chunking: max_tokens must be >= target_tokens > 0")
	}
	if c.Policy.DuplicateThreshold <= 0 || c.Policy.DuplicateThreshold > 1 {
		add("policy.duplicate_threshold must be in (0, 1]")
	}
	if c.Policy.MaxDocumentBytes < 1 {
		add("policy.max_document_bytes must be positive")
	}
	if c.Policy.InlineIndexSections < -1 {
		add("policy.inline_index_sections must be -1 (none), 0 (all) or a number of sections")
	}
	if c.Spaces.HandoffTTLDays < 1 {
		add("spaces.handoff_ttl_days must be >= 1")
	}
	if c.Sharing.MaxPendingPerRecipient < 1 || c.Sharing.MaxPendingPerSender < 1 {
		add("sharing: max_pending_per_recipient and max_pending_per_sender must be >= 1")
	}
	if c.Sharing.Enabled && !c.Spaces.Personal.Enabled {
		add("sharing.enabled needs spaces.personal.enabled: received items land in the personal space")
	}
	c.Notifications.validate(add)
	c.Storage.validate(add)

	if len(errs) > 0 {
		return fmt.Errorf("invalid configuration:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return nil
}

func isLoopback(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validIPOrCIDR(s string) bool {
	if net.ParseIP(s) != nil {
		return true
	}
	_, _, err := net.ParseCIDR(s)
	return err == nil
}

func filterUncommented(raw string, names []string) []string {
	if len(names) == 0 {
		return nil
	}
	live := map[string]bool{}
	for _, line := range strings.Split(raw, "\n") {
		if i := strings.Index(line, "#"); i >= 0 {
			line = line[:i]
		}
		for _, m := range envRef.FindAllStringSubmatch(line, -1) {
			live[m[1]] = true
		}
	}
	var out []string
	for _, n := range names {
		if live[n] {
			out = append(out, n)
		}
	}
	return out
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// loopbackListen reports whether a listen address binds to the loopback interface only.
func loopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	return isLoopback(host)
}
