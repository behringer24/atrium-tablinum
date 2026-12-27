// Package notify tells people that something waits for them (docs/design/notifications.md). A change writes
// an event in its own transaction (Emit); a periodic task routes the events to the connections an instance
// admin switched on, collects what is to be sent in an outbox and delivers it with retries.
//
// A web hook points to what waits or what changed and carries no title, no text and no person. A mail goes to one person who
// may see what it names and lists title, type, author, actor and the note of a decision, never the text of an
// entry. The connections (addresses, secrets) come from config.yaml; nothing here can create or change one.
package notify

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/spaces"
	"github.com/behringer24/atrium-tablinum/internal/users"
)

// Kind is what happened.
type Kind string

const (
	DraftWaiting  Kind = "draft_waiting"  // an entry or a skill entered review: told are the curators of the space
	DraftApproved Kind = "draft_approved" // a curator approved a draft: told is its author
	DraftReturned Kind = "draft_returned" // a curator returned a draft: told is its author
	ItemReceived  Kind = "item_received"  // something was sent to a personal space: told is its owner
	HealthChanged Kind = "health_changed" // a check of admin_health changed state: told are the instance admins
	// ReviewDue: the review date of an approved entry has come. Told is the responsible person, or the
	// curators and admins of the space when there is none (or they have left).
	ReviewDue Kind = "review_due"
	// MemberChanged: a person was added to a team space, their role in it changed, or they were removed.
	// Told is that person. Detail is "added <role>", "changed <from> <to>" or "removed <role>".
	MemberChanged Kind = "member_changed"
	// InstanceAdminChanged: the instance admin right was granted or revoked. Told are the person and the
	// other instance admins. Detail is "granted" or "revoked".
	InstanceAdminChanged Kind = "instance_admin_changed"
	// TaskFailed: a task that runs in the background failed or was held, or works again after that. Told are the
	// instance admins, and the admins of the space or collection the task works for (SpaceID), if it names one. Detail
	// is "<task> failed", "<task> held" or "<task> ok", with ": <reason>" after the first
	// two if there is one; the reason never holds content. It is offered where the edition has such tasks
	// (Options.BackgroundTasks).
	TaskFailed Kind = "task_failed"
)

// KindInfo describes an event for the admin tool.
type KindInfo struct {
	Kind        Kind   `json:"event"`
	Description string `json:"description"`
}

// Kinds are the events of every edition, in the order they are listed (see Service.Kinds).
var Kinds = []KindInfo{
	{DraftWaiting, "A draft of an entry or skill waits for review. Told: the curators and admins of the space."},
	{DraftApproved, "A draft was approved. Told: its author."},
	{DraftReturned, "A draft was returned to its author. Told: the author."},
	{ItemReceived, "Somebody sent an entry or skill to a personal space. Told: its owner."},
	{ReviewDue, "The review date of an entry has come. Told: its responsible person, or the curators and admins of the space."},
	{HealthChanged, "A check of admin_health changed between ok and failing. Told: the instance admins."},
	{MemberChanged, "A person was added to a team space, their role in it changed or they were removed. Told: that person."},
	{InstanceAdminChanged, "The instance admin right was granted or revoked. Told: the person and the other instance admins."},
}

var taskKind = KindInfo{TaskFailed, "A task in the background failed or was held, or works again. Told: the instance admins, and the admins of the collection the task keeps up to date."}

// Kinds are the events that can happen in this instance: one that only an edition brings is left out elsewhere, so
// that nobody waits for a notice that never comes.
func (s *Service) Kinds() []KindInfo {
	if s == nil || s.opt.BackgroundTasks == nil || !s.opt.BackgroundTasks() {
		return Kinds
	}
	return append(append([]KindInfo{}, Kinds...), taskKind)
}

// ValidKind reports whether k is an event of any edition.
func ValidKind(k string) bool {
	if k == string(TaskFailed) {
		return true
	}
	for _, i := range Kinds {
		if string(i.Kind) == k {
			return true
		}
	}
	return false
}

// Event is one thing that happened. It names facts by id, never by title or text.
type Event struct {
	Kind        Kind
	SpaceID     *uuid.UUID
	SubjectID   *uuid.UUID
	SubjectKind string // knowledge or skill
	ActorID     *uuid.UUID
	// RecipientID is the person the event is about (the author, the owner of a personal space); nil for
	// events about a space or the instance.
	RecipientID *uuid.UUID
	// Detail is a short fact that is no content: the name of a health check and its state, or what happened
	// to a role.
	Detail string
}

// Execer is satisfied by pgxpool.Pool and pgx.Tx, so an event joins the transaction of the change.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Emitter is what the write paths hold. A nil Emitter means notifications are not wired in.
type Emitter interface {
	Emit(ctx context.Context, db Execer, ev Event) error
}

// Emit passes the event on if there is an emitter.
func Emit(ctx context.Context, e Emitter, db Execer, ev Event) error {
	if e == nil {
		return nil
	}
	return e.Emit(ctx, db, ev)
}

// Connection is a place a notice goes, taken over from config.yaml.
type Connection struct {
	Name, Type  string // slack, webhook or smtp
	URL, Secret string
	Host        string
	Port        int
	TLS         string
	Username    string
	Password    string
	From        string
}

// Options is what the server hands to New.
type Options struct {
	Enabled bool
	// Connections as configured, in order. The first MaxWebhooks web hooks and the first MaxMail SMTP
	// connections are used (0 = all); the others are ignored and reported as such.
	Connections []Connection
	MaxWebhooks int
	MaxMail     int
	// Limits, if set, is asked whenever the connections in use are needed and replaces MaxWebhooks and
	// MaxMail, so that a change of the edition (a licence installed or ended) applies at once.
	Limits func() (webhooks, mail int)
	// AllowPrivateNetworks lets a web hook reach private addresses.
	AllowPrivateNetworks bool
	// Instance is the name shown in a notice (the short name). SetInstanceName replaces it with a live source, so
	// that a name an instance admin changes shows up in the next mail.
	Instance string
	// Product is the name of the product, shown in the footer of a mail; empty = "Atrium Tablinum".
	Product string
	// Mailer replaces the SMTP delivery; for tests.
	Mailer func(ctx context.Context, c Connection, to string, msg []byte) error
	// Now replaces the clock; for tests.
	Now func() time.Time
	// PersonalChoices says whether the edition lets people choose what they are told; if so, a mail ends with the
	// line how to do it. Asked for every mail.
	PersonalChoices func() bool
	// BackgroundTasks says whether the edition has tasks in the background that report TaskFailed.
	BackgroundTasks func() bool
}

// Service routes and delivers notices.
type Service struct {
	pool    *pgxpool.Pool
	users   *users.Store
	checker *authz.Checker
	spaces  *spaces.Store
	opt     Options
	router  Router

	http *http.Client
	// mail sends one message; replaced in tests.
	mail func(ctx context.Context, c Connection, to string, msg []byte) error
	now  func() time.Time

	nameMu       sync.RWMutex
	instanceName func() string // the current short name; nil = Options.Instance

	mu          sync.Mutex
	quota       QuotaReader  // for the storage warnings of the daily report; nil = none
	system      SystemReader // for the part about the server in the report of an instance admin; nil = none
	lastCleanup time.Time
	health      map[string]bool // check name -> ok, for WatchHealth
	status      []CheckResult   // the last result of every check, in order, for the status card of a mail
}

// New builds the service. It never fails: a connection that cannot be used is reported, not fatal.
func New(pool *pgxpool.Pool, u *users.Store, checker *authz.Checker, sp *spaces.Store, opt Options) *Service {
	s := &Service{pool: pool, users: u, checker: checker, spaces: sp, opt: opt, now: time.Now}
	s.router = globalRouter{s}
	s.http = newHTTPClient(opt.AllowPrivateNetworks)
	s.mail = sendSMTP
	if opt.Mailer != nil {
		s.mail = opt.Mailer
	}
	if opt.Now != nil {
		s.now = opt.Now
	}
	return s
}

// SetInstanceName makes the service ask f for the name shown in a notice whenever it needs it. The short name is
// seeded from the configuration and then owned by the database, where an instance admin changes it.
func (s *Service) SetInstanceName(f func() string) {
	s.nameMu.Lock()
	s.instanceName = f
	s.nameMu.Unlock()
}

// instance is the name shown in a notice: the live short name, or the one from the options.
func (s *Service) instance() string {
	s.nameMu.RLock()
	f := s.instanceName
	s.nameMu.RUnlock()
	if f != nil {
		if n := f(); n != "" {
			return n
		}
	}
	return s.opt.Instance
}

// productName is the name of the product, shown in the footer of a mail.
func (s *Service) productName() string {
	if s.opt.Product != "" {
		return s.opt.Product
	}
	return "Atrium Tablinum"
}

// Enabled reports whether notices are sent at all.
func (s *Service) Enabled() bool { return s != nil && s.opt.Enabled && len(s.inUse()) > 0 }

// Emit records an event in the transaction of the change that caused it. It writes nothing while
// notifications are off, so an instance that does not use them keeps no rows.
func (s *Service) Emit(ctx context.Context, db Execer, ev Event) error {
	if !s.Enabled() {
		return nil
	}
	_, err := db.Exec(ctx, insertEvent, string(ev.Kind), ev.SpaceID, ev.SubjectID, ev.SubjectKind, ev.ActorID, ev.RecipientID, ev.Detail)
	return err
}

const insertEvent = `INSERT INTO notification_events (kind, space_id, subject_id, subject_kind, actor_id, recipient_id, detail)
	SELECT $1::text, $2::uuid, $3::uuid, $4::text, $5::uuid, $6::uuid, $7::text`

// EmitWanted is Emit for a process beside the server, which does not know the connections of config.yaml: it leaves
// the event for the server to route if an instance admin switched a connection on for it, and says whether it did.
func EmitWanted(ctx context.Context, db Execer, ev Event) (bool, error) {
	tag, err := db.Exec(ctx, insertEvent+` WHERE EXISTS (SELECT 1 FROM notification_settings s
		JOIN notification_routes r ON r.connection = s.connection WHERE s.enabled AND r.event = $1)`,
		string(ev.Kind), ev.SpaceID, ev.SubjectID, ev.SubjectKind, ev.ActorID, ev.RecipientID, ev.Detail)
	return err == nil && tag.RowsAffected() > 0, err
}

// Connections returns the connections in use and the names of those left out.
func (s *Service) Connections() (active []Connection, ignored []string) {
	return s.resolve()
}

// resolve applies the limits of the edition: the first web hooks and the first SMTP connections in the order
// of the file are in use (0 = all), the others are left out.
func (s *Service) resolve() (active []Connection, ignored []string) {
	maxWebhooks, maxMail := s.opt.MaxWebhooks, s.opt.MaxMail
	if s.opt.Limits != nil {
		maxWebhooks, maxMail = s.opt.Limits()
	}
	var webhooks, mail int
	for _, c := range s.opt.Connections {
		switch c.Type {
		case "smtp":
			if maxMail > 0 && mail >= maxMail {
				ignored = append(ignored, c.Name)
				continue
			}
			mail++
		default:
			if maxWebhooks > 0 && webhooks >= maxWebhooks {
				ignored = append(ignored, c.Name)
				continue
			}
			webhooks++
		}
		active = append(active, c)
	}
	return active, ignored
}

// inUse is the connections in use now.
func (s *Service) inUse() []Connection {
	active, _ := s.resolve()
	return active
}

// connection finds an active connection by name.
func (s *Service) connection(name string) (Connection, bool) {
	for _, c := range s.inUse() {
		if c.Name == name {
			return c, true
		}
	}
	return Connection{}, false
}
