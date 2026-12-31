// Package edition is the extension point of the build: it names the edition in effect and the number
// of active user accounts it is for.
//
// This tree is complete and tested on its own: every hook has a default that needs nothing else.
// Keep the hooks few.
package edition

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/auth"
)

const (
	// Community is the name of the edition of this build.
	Community = "community"

	// CommunityMaxUsers is the number of active user accounts the Community edition is for.
	CommunityMaxUsers = 8

	// CommunityMaxWebhooks and CommunityMaxMail are the number of web hook connections and of SMTP
	// connections the Community edition sends notices through. More may be configured; the first of
	// each kind is used.
	CommunityMaxWebhooks = 1
	CommunityMaxMail     = 1
)

// Env is what the server hands to the edition at start-up.
type Env struct {
	Pool    *pgxpool.Pool
	BaseURL string // instance.base_url
	Log     *slog.Logger
	// HasSection says whether config.yaml has a "license" section; Section decodes it into a struct.
	// The section is opaque here.
	HasSection bool
	Section    func(into any) error
}

// Running is the edition of the running instance.
type Running interface {
	// Name is the edition in effect, shown by server_info.
	Name() string
	// MaxUsers is the number of active user accounts the instance may have; 0 = unlimited. It is
	// asked whenever a new account would be created, so a change applies at once.
	MaxUsers() int
}

// TokenVerifier is optionally implemented by an edition that accepts bearer tokens of its own on /mcp, next
// to the OAuth tokens of the logins. The check it returns is asked first; for a token that is none of its own it
// answers auth.ErrInvalidToken, and the OAuth check follows. The community edition has none.
type TokenVerifier interface {
	Verifier() auth.TokenVerifier
}

// NotificationLimiter is optionally implemented by an edition that sends notices through more
// connections than the Community edition does. 0 = unlimited.
type NotificationLimiter interface {
	NotificationLimits() (webhooks, mail int)
}

// NotificationLimits is the number of web hook and of SMTP connections the edition uses.
func NotificationLimits(r Running) (webhooks, mail int) {
	if l, ok := r.(NotificationLimiter); ok {
		return l.NotificationLimits()
	}
	return CommunityMaxWebhooks, CommunityMaxMail
}

// PersonalChoices says whether the edition lets people choose what they are told. It is asked of an edition that has
// the optional method PersonalChoices() bool, next to NotificationLimits; the Community edition has none.
func PersonalChoices(r Running) bool {
	if p, ok := r.(interface{ PersonalChoices() bool }); ok {
		return p.PersonalChoices()
	}
	return false
}

// BackgroundTasks says whether the edition has tasks in the background whose failure is worth a notice
// (notify.TaskFailed). It is asked of an edition that has the optional method BackgroundTasks() bool; the Community
// edition has none.
func BackgroundTasks(r Running) bool {
	if b, ok := r.(interface{ BackgroundTasks() bool }); ok {
		return b.BackgroundTasks()
	}
	return false
}

// Prober is optionally implemented by an edition to say more in admin_health than its name.
type Prober interface {
	Probe(ctx context.Context) (detail string, err error)
}

// Probe is the detail of the "edition" check of admin_health.
func Probe(ctx context.Context, r Running) (string, error) {
	if p, ok := r.(Prober); ok {
		return p.Probe(ctx)
	}
	return r.Name() + " edition", nil
}

// HealthCheck is a check an edition adds to admin_health: an error means that it fails.
type HealthCheck struct {
	Name  string
	Check func(ctx context.Context) (detail string, err error)
}

// HealthChecks are the checks of the edition, next to those of the server. They are asked of an edition that has the
// optional method HealthChecks() []HealthCheck; the Community edition has none.
func HealthChecks(r Running) []HealthCheck {
	if h, ok := r.(interface{ HealthChecks() []HealthCheck }); ok {
		return h.HealthChecks()
	}
	return nil
}

// LicenceInfo is what the daily report says about the licence of an instance.
type LicenceInfo struct {
	// Status is the state of the licence as the edition names it ("valid", "expired", ...).
	Status string
	// Valid says that the licence is in effect.
	Valid bool
	// Summary is one sentence for an admin, Notice a sentence about a date that is near ("" = none).
	Summary, Notice string
	// Expires is the end of the term; nil if there is none.
	Expires *time.Time
}

// LicenceReporter is optionally implemented by an edition that works with a licence.
type LicenceReporter interface {
	Licence() LicenceInfo
}

// Licence is the licence of the edition, if it has one (false for the Community edition).
func Licence(r Running) (LicenceInfo, bool) {
	if l, ok := r.(LicenceReporter); ok {
		return l.Licence(), true
	}
	return LicenceInfo{}, false
}

// StartFunc starts an edition once the database is ready.
type StartFunc func(ctx context.Context, env Env) (Running, error)

var start StartFunc = startCommunity

// Register replaces the default edition. It is meant to be called from init().
func Register(f StartFunc) { start = f }

// Start starts the edition of this build.
func Start(ctx context.Context, env Env) (Running, error) { return start(ctx, env) }

type community struct{}

func (community) Name() string  { return Community }
func (community) MaxUsers() int { return CommunityMaxUsers }

// startCommunity never fails: a "license" section is not read, so one configuration file can serve
// builds with and without licence support (a rollback, a test image). The log says that it was ignored.
func startCommunity(_ context.Context, env Env) (Running, error) {
	if env.HasSection {
		log := env.Log
		if log == nil {
			log = slog.Default()
		}
		log.Warn("The \"license\" section of the configuration is ignored: this build has no licence support",
			"edition", Community, "max_users", CommunityMaxUsers)
	}
	return community{}, nil
}

// CollectionMembers says whether a collection may have members of its own, like a sub-space. It is asked of
// an edition that has the optional method CollectionMembers() bool; the Community edition has none: there a
// collection has exactly the members and roles of the space it belongs to.
func CollectionMembers(r Running) bool {
	if c, ok := r.(interface{ CollectionMembers() bool }); ok {
		return c.CollectionMembers()
	}
	return false
}
