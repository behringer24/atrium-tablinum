package notify_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/chunk"
	"github.com/behringer24/atrium-tablinum/internal/dbtest"
	"github.com/behringer24/atrium-tablinum/internal/docs"
	"github.com/behringer24/atrium-tablinum/internal/ingest"
	"github.com/behringer24/atrium-tablinum/internal/notify"
	"github.com/behringer24/atrium-tablinum/internal/spaces"
	"github.com/behringer24/atrium-tablinum/internal/users"
)

type stubEmbedder struct{}

func (stubEmbedder) Model() string              { return "stub" }
func (stubEmbedder) Dimensions() int            { return dbtest.Dimensions }
func (stubEmbedder) Ping(context.Context) error { return nil }
func (stubEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{0, 0, 1, 0}
	}
	return out, nil
}

type sentMail struct{ to, body string }

type flow struct {
	t       *testing.T
	ctx     context.Context
	pool    *pgxpool.Pool
	users   *users.Store
	spaces  *spaces.Store
	checker *authz.Checker
	docs    *docs.Store
	svc     *notify.Service

	mu      sync.Mutex
	mails   []sentMail
	hooks   []map[string]any
	status  int           // answer of the web hook
	clock   time.Duration // how far the clock of the service is ahead of the real one
	choices bool          // the edition lets people choose what they are told
	tasks   bool          // the edition has tasks in the background
}

func newFlow(t *testing.T) *flow {
	t.Helper()
	f := &flow{t: t, ctx: context.Background(), pool: dbtest.NewPool(t), status: 200}
	f.users = users.New(f.pool, users.Options{BootstrapAdmins: []string{"boss@x.de"}, PersonalEnabled: true})
	f.spaces = spaces.New(f.pool)
	f.checker = authz.NewChecker(f.pool, time.Minute)
	f.users.OnChange = f.checker.InvalidateAll
	f.spaces.OnChange = f.checker.InvalidateAll

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.status == 200 {
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			f.hooks = append(f.hooks, m)
		}
		w.WriteHeader(f.status)
	}))
	t.Cleanup(srv.Close)

	f.svc = notify.New(f.pool, f.users, f.checker, f.spaces, notify.Options{
		Enabled: true, Instance: "Atrium", AllowPrivateNetworks: true,
		Connections: []notify.Connection{
			{Name: "auto", Type: "webhook", URL: srv.URL, Secret: "0123456789abcdef"},
			{Name: "mail", Type: "smtp", Host: "mail.test", Port: 587, TLS: "starttls", From: "atrium@x.de"},
		},
		MaxWebhooks: 1, MaxMail: 1,
		PersonalChoices: func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.choices
		},
		BackgroundTasks: func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.tasks
		},
		Now: func() time.Time {
			f.mu.Lock()
			defer f.mu.Unlock()
			return time.Now().Add(f.clock)
		},
		Mailer: func(_ context.Context, _ notify.Connection, to string, msg []byte) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.mails = append(f.mails, sentMail{to, string(msg)})
			return nil
		},
	})
	ing, err := ingest.New(ingest.Config{MaxDocumentBytes: 2000, Chunk: chunk.Options{TargetTokens: 50, MaxTokens: 80},
		FTSLanguages: []string{"english", "simple"}}, stubEmbedder{})
	if err != nil {
		t.Fatal(err)
	}
	f.docs = docs.New(f.pool, f.spaces, ing, docs.Options{HandoffTTLDays: 14, DuplicateThreshold: 0.9, InlineIndexSections: -1, Notify: f.svc})
	return f
}

func (f *flow) actor(email string) docs.Actor {
	f.t.Helper()
	u, err := f.users.Provision(f.ctx, users.Identity{EmailVerified: true, IDP: "g", Subject: email, Email: email})
	if err != nil {
		f.t.Fatal(err)
	}
	return f.refresh(u)
}

func (f *flow) refresh(u users.User) docs.Actor {
	f.t.Helper()
	u, err := f.users.Get(f.ctx, u.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	r, err := f.checker.EffectiveRoles(f.ctx, u)
	if err != nil {
		f.t.Fatal(err)
	}
	return docs.Actor{User: u, Roles: r, Client: "claude"}
}

func (f *flow) member(sp spaces.Space, a docs.Actor, role authz.Role) docs.Actor {
	f.t.Helper()
	if err := f.spaces.SetMember(f.ctx, sp.ID, spaces.PrincipalUser, a.User.ID, role, a.User.ID); err != nil {
		f.t.Fatal(err)
	}
	return f.refresh(a.User)
}

// run routes and sends; the merge window is skipped by making everything due at once.
func (f *flow) run() {
	f.t.Helper()
	if err := f.svc.Run(f.ctx); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE notification_deliveries SET send_after = now() WHERE status = 'pending'`); err != nil {
		f.t.Fatal(err)
	}
	if err := f.svc.Run(f.ctx); err != nil {
		f.t.Fatal(err)
	}
}

func (f *flow) choose(conn string, enabled bool, mode string, events ...string) {
	f.t.Helper()
	p := notify.Patch{Enabled: &enabled, Events: &events}
	if mode != "" {
		p.Mode = &mode
	}
	if _, _, err := f.svc.SetSetting(f.ctx, conn, p, uuid.New()); err != nil {
		f.t.Fatal(err)
	}
}

// decoded returns the readable text of a message: its parts, with the transfer encoding removed.
func decoded(t *testing.T, raw string) string {
	t.Helper()
	msg, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("a mail must parse: %v", err)
	}
	media, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatalf("content type: %v", err)
	}
	read := func(r io.Reader) string {
		b, _ := io.ReadAll(quotedprintable.NewReader(r))
		return string(b)
	}
	if !strings.HasPrefix(media, "multipart/") {
		return read(msg.Body)
	}
	var out strings.Builder
	mr := multipart.NewReader(msg.Body, params["boundary"])
	for {
		p, err := mr.NextRawPart()
		if err != nil {
			break
		}
		out.WriteString("[" + p.Header.Get("Content-Type") + "]\n" + read(p) + "\n")
	}
	return out.String()
}

func (f *flow) mailTo() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for _, m := range f.mails {
		out[m.to] += decoded(f.t, m.body)
	}
	return out
}

func (f *flow) count(sql string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, sql, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func TestReviewWorkflowNotifiesByRole(t *testing.T) {
	f := newFlow(t)
	sp, err := f.spaces.CreateTeam(f.ctx, spaces.CreateParams{Slug: "ops", Name: "Operations", RequireApproval: true, DefaultRole: authz.Reader})
	if err != nil {
		t.Fatal(err)
	}
	boss := f.actor("boss@x.de")
	curator := f.member(sp, f.actor("cora@x.de"), authz.Curator)
	author := f.member(sp, f.actor("anna@x.de"), authz.Author)
	_ = f.actor("rita@x.de") // reads only, with the default role of the space
	f.choose("auto", true, "", "draft_waiting")
	f.choose("mail", true, "", "draft_waiting", "draft_approved", "draft_returned")

	// Three drafts arrive close together: one notice each, with the number.
	var ids []uuid.UUID
	for _, title := range []string{"One", "Two", "Three"} {
		res, err := f.docs.Store(f.ctx, author, docs.StoreParams{SpaceID: sp.ID, Title: title, Content: "text " + title, Force: true})
		if err != nil || res.Document == nil || res.Document.Status != "draft" {
			t.Fatalf("Store: %v %+v", err, res)
		}
		ids = append(ids, res.Document.ID)
	}
	f.run()

	mails := f.mailTo()
	if len(mails) != 2 || mails["cora@x.de"] == "" || mails["boss@x.de"] == "" {
		t.Fatalf("curators and instance admins are told, nobody else: %v", keys(mails))
	}
	// A mail names what waits: title, type, author and the space, in plain text and in HTML.
	for _, want := range []string{"3 drafts wait for review", "Space: Operations", "Operations</b>", "[text/html; charset=utf-8]",
		"One", "Two", "Three", "Documentation", "Author: ", "anna@x.de"} {
		if !strings.Contains(mails["cora@x.de"], want) {
			t.Errorf("the mail lacks %q: %s", want, mails["cora@x.de"])
		}
	}
	if strings.Contains(mails["cora@x.de"], "text One") {
		t.Errorf("a mail names the title, not the text of an entry")
	}
	if h, _ := json.Marshal(f.hooks); strings.Contains(string(h), "One") || strings.Contains(string(h), "anna") {
		t.Errorf("a web hook names no title and no person: %s", h)
	}
	if len(f.hooks) != 1 || f.hooks[0]["type"] != "draft_waiting" || f.hooks[0]["count"] != float64(3) {
		t.Fatalf("one web hook call with the number: %v", f.hooks)
	}
	if _, named := f.hooks[0]["space"]; named {
		t.Errorf("a web hook names the space only when it is set to")
	}

	// The curator decides: the author is told, the curator is not told of their own decision.
	f.mails = nil
	if _, err := f.docs.Review(f.ctx, curator, docs.ReviewParams{ID: ids[0], Approve: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.docs.Review(f.ctx, curator, docs.ReviewParams{ID: ids[1], Note: "needs a source"}); err != nil {
		t.Fatal(err)
	}
	f.run()
	mails = f.mailTo()
	if len(mails) != 1 || !strings.Contains(mails["anna@x.de"], "approved") || !strings.Contains(mails["anna@x.de"], "returned to you with a note") {
		t.Fatalf("the author hears of both decisions: %v", mails)
	}
	for _, want := range []string{"needs a source", "Returned by: ", "Approved by: ", "cora@x.de"} {
		if !strings.Contains(mails["anna@x.de"], want) {
			t.Errorf("the mail to the author lacks %q: %s", want, mails["anna@x.de"])
		}
	}

	// Nobody is told of their own draft, and a curator's own entry in an approval space is a draft too.
	f.mails = nil
	if _, err := f.docs.Store(f.ctx, curator, docs.StoreParams{SpaceID: sp.ID, Title: "Own", Content: "own text", Force: true}); err != nil {
		t.Fatal(err)
	}
	f.run()
	if m := f.mailTo(); m["cora@x.de"] != "" || m["boss@x.de"] == "" {
		t.Errorf("the curator is not told of their own draft, the admin is: %v", keys(m))
	}
	_ = boss
}

func TestNothingIsSentUntilAnAdminSwitchesAConnectionOn(t *testing.T) {
	f := newFlow(t)
	sp, _ := f.spaces.CreateTeam(f.ctx, spaces.CreateParams{Slug: "ops", Name: "Operations", RequireApproval: true, DefaultRole: authz.Reader})
	author := f.member(sp, f.actor("anna@x.de"), authz.Author)
	if _, err := f.docs.Store(f.ctx, author, docs.StoreParams{SpaceID: sp.ID, Title: "T", Content: "text", Force: true}); err != nil {
		t.Fatal(err)
	}
	f.run()
	if len(f.mails) != 0 || len(f.hooks) != 0 || f.count(`SELECT count(*) FROM notification_deliveries`) != 0 {
		t.Errorf("no connection is on: nothing is planned or sent")
	}
	if f.count(`SELECT count(*) FROM notification_events WHERE routed_at IS NULL`) != 0 {
		t.Errorf("the event must still be marked as routed")
	}
}

func TestDigestWaitsForItsTimeAndMergesPerPerson(t *testing.T) {
	f := newFlow(t)
	sp, _ := f.spaces.CreateTeam(f.ctx, spaces.CreateParams{Slug: "ops", Name: "Operations", RequireApproval: true, DefaultRole: authz.Reader})
	author := f.member(sp, f.actor("anna@x.de"), authz.Author)
	f.member(sp, f.actor("cora@x.de"), authz.Curator)
	f.choose("mail", true, "digest", "draft_waiting")
	for _, title := range []string{"One", "Two"} {
		if _, err := f.docs.Store(f.ctx, author, docs.StoreParams{SpaceID: sp.ID, Title: title, Content: "text " + title, Force: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.svc.Run(f.ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.mails) != 0 {
		t.Fatalf("a digest is not sent at once")
	}
	var at time.Time
	if err := f.pool.QueryRow(f.ctx, `SELECT min(send_after) FROM notification_deliveries`).Scan(&at); err != nil {
		t.Fatal(err)
	}
	if at.UTC().Format("15:04") != "08:00" {
		t.Errorf("the digest goes out at 08:00 UTC, not %v", at)
	}
}

func TestWebhookFailuresAreRetriedAndGivenUp(t *testing.T) {
	f := newFlow(t)
	sp, _ := f.spaces.CreateTeam(f.ctx, spaces.CreateParams{Slug: "ops", Name: "Operations", RequireApproval: true, DefaultRole: authz.Reader})
	author := f.member(sp, f.actor("anna@x.de"), authz.Author)
	f.choose("auto", true, "", "draft_waiting")
	if _, err := f.docs.Store(f.ctx, author, docs.StoreParams{SpaceID: sp.ID, Title: "T", Content: "text", Force: true}); err != nil {
		t.Fatal(err)
	}

	f.status = 503
	f.run()
	if n := f.count(`SELECT count(*) FROM notification_deliveries WHERE status = 'pending' AND attempts = 1 AND last_error LIKE '%503%'`); n != 1 {
		t.Fatalf("a failing receiver leaves the delivery waiting for the next try")
	}
	st, err := f.svc.Stats(f.ctx)
	if err != nil || st["auto"].Pending != 1 || st["auto"].LastError == "" {
		t.Errorf("stats: %+v %v", st["auto"], err)
	}

	f.status = 200
	f.run()
	if n := f.count(`SELECT count(*) FROM notification_deliveries WHERE status = 'sent'`); n != 1 || len(f.hooks) != 1 {
		t.Fatalf("it is sent once the receiver is back: %d %v", n, f.hooks)
	}

	// A refused address is given up at once.
	if _, err := f.docs.Store(f.ctx, author, docs.StoreParams{SpaceID: sp.ID, Title: "U", Content: "other text", Force: true}); err != nil {
		t.Fatal(err)
	}
	f.status = 404
	f.run()
	if n := f.count(`SELECT count(*) FROM notification_deliveries WHERE status = 'failed'`); n != 1 {
		t.Fatalf("404 is not retried")
	}
	if sum, err := f.svc.Summary(f.ctx); err == nil {
		t.Errorf("a given-up notice must show in the health check, got %q", sum)
	}
}

func TestOnlyTheFirstConnectionOfAKindIsUsed(t *testing.T) {
	f := newFlow(t)
	svc := notify.New(f.pool, f.users, f.checker, f.spaces, notify.Options{Enabled: true, MaxWebhooks: 1, MaxMail: 1,
		Connections: []notify.Connection{
			{Name: "one", Type: "slack", URL: "https://hooks.slack.com/services/a"},
			{Name: "two", Type: "webhook", URL: "https://x.example.org/h", Secret: "0123456789abcdef"},
			{Name: "mail", Type: "smtp", Host: "mail.test", Port: 587, TLS: "starttls", From: "a@x.de"},
			{Name: "mail2", Type: "smtp", Host: "mail2.test", Port: 587, TLS: "starttls", From: "a@x.de"},
		}})
	active, left := svc.Connections()
	if len(active) != 2 || active[0].Name != "one" || active[1].Name != "mail" || strings.Join(left, ",") != "two,mail2" {
		t.Errorf("active %v, left out %v", active, left)
	}
	if _, _, err := svc.SetSetting(f.ctx, "two", notify.Patch{}, uuid.New()); err != notify.ErrUnknownConnection {
		t.Errorf("a connection that is left out cannot be set: %v", err)
	}
}

func TestSettingsAreChecked(t *testing.T) {
	f := newFlow(t)
	yes := true
	for what, p := range map[string]notify.Patch{
		"an unknown event":       {Events: &[]string{"everything"}},
		"on without events":      {Enabled: &yes},
		"a bad mode":             {Mode: ptr("hourly")},
		"a bad digest time":      {DigestAt: ptr("25:00")},
		"a digest time with day": {DigestAt: ptr("8am")},
	} {
		if _, _, err := f.svc.SetSetting(f.ctx, "mail", p, uuid.New()); err == nil {
			t.Errorf("%s must be refused", what)
		}
	}
	if _, _, err := f.svc.SetSetting(f.ctx, "mail", notify.Patch{Enabled: &yes, Events: &[]string{"draft_waiting", "draft_waiting", "health_changed"}}, uuid.New()); err != nil {
		t.Fatal(err)
	}
	all, err := f.svc.Settings(f.ctx)
	if err != nil || len(all["mail"].Events) != 2 || !all["mail"].Enabled || all["mail"].Mode != "instant" {
		t.Errorf("settings: %+v %v", all["mail"], err)
	}
}

func TestHealthWatcherReportsChangesNotTheFirstState(t *testing.T) {
	f := newFlow(t)
	f.choose("auto", true, "", "health_changed")
	f.choose("mail", true, "", "health_changed")
	_ = f.actor("boss@x.de")
	failing := true
	watch := f.svc.WatchHealth([]notify.Check{{Name: "embedder", Run: func(context.Context) (string, error) {
		if failing {
			return "", context.DeadlineExceeded
		}
		return "", nil
	}}})
	events := func() int { return f.count(`SELECT count(*) FROM notification_events WHERE kind = 'health_changed'`) }
	if err := watch(f.ctx); err != nil || events() != 0 {
		t.Fatalf("the first run only learns the state: %d %v", events(), err)
	}
	failing = false
	if err := watch(f.ctx); err != nil || events() != 1 {
		t.Fatalf("a change is reported: %d %v", events(), err)
	}
	if err := watch(f.ctx); err != nil || events() != 1 {
		t.Fatalf("no change, no event: %d %v", events(), err)
	}
	f.run()
	if len(f.hooks) != 1 || f.hooks[0]["type"] != "health_changed" || f.hooks[0]["detail"] != "embedder ok" {
		t.Fatalf("hooks: %v", f.hooks)
	}
	if strings.Contains(f.hooks[0]["message"].(string), "deadline") {
		t.Errorf("the error text must not leave the server")
	}
	// The mail to the instance admins shows the state of every check as a card.
	m := f.mailTo()["boss@x.de"]
	for _, want := range []string{"The health check embedder is ok again", "System status: 1 of 1 checks ok", "embedder", "100&nbsp;%", "#2e7d32"} {
		if !strings.Contains(m, want) {
			t.Errorf("the status mail lacks %q: %s", want, m)
		}
	}
}

func ptr[T any](v T) *T { return &v }

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestRightsChangesAreToldToThePersonAndTheInstanceAdmins(t *testing.T) {
	f := newFlow(t)
	sp, err := f.spaces.CreateTeam(f.ctx, spaces.CreateParams{Slug: "ops", Name: "Operations", DefaultRole: authz.Reader})
	if err != nil {
		t.Fatal(err)
	}
	boss := f.actor("boss@x.de")
	anna := f.actor("anna@x.de")
	_ = f.member(sp, f.actor("cora@x.de"), authz.Admin) // an admin of the space is not told of other people's roles
	second := f.actor("boss2@x.de")
	if err := f.users.SetInstanceAdmin(f.ctx, second.User.ID, true); err != nil {
		t.Fatal(err)
	}
	f.choose("auto", true, "", "member_changed", "instance_admin_changed")
	f.choose("mail", true, "", "member_changed", "instance_admin_changed")
	emit := func(ev notify.Event) {
		t.Helper()
		by := boss.User.ID
		ev.ActorID = &by
		if err := f.svc.Emit(f.ctx, f.pool, ev); err != nil {
			t.Fatal(err)
		}
	}

	// A role changes: only the person is told, with the role before and after, and the web hook says nothing about who.
	emit(notify.Event{Kind: notify.MemberChanged, SpaceID: &sp.ID, RecipientID: &anna.User.ID, Detail: "changed reader admin"})
	f.run()
	mails := f.mailTo()
	if len(mails) != 1 || mails["anna@x.de"] == "" {
		t.Fatalf("only the person whose role changed is told: %v", keys(mails))
	}
	for _, want := range []string{"Access change", "Your role in the space Operations changed from Reader to Admin.", "about access, not about content",
		"Reader", "Admin", "manage the members", "boss@x.de", "Not expected?", "[text/html; charset=utf-8]"} {
		if !strings.Contains(mails["anna@x.de"], want) {
			t.Errorf("the mail about the role lacks %q: %s", want, mails["anna@x.de"])
		}
	}
	f.mu.Lock()
	raw := f.mails[0].body
	f.mu.Unlock()
	if !strings.Contains(raw, "Subject: Atrium: Access change - Your role in the space Operations changed from Reader to Admin.") {
		t.Errorf("the subject says what changed: %s", raw[:300])
	}
	if h, _ := json.Marshal(f.hooks); strings.Contains(string(h), "anna") || strings.Contains(string(h), "boss") || len(f.hooks) != 1 || f.hooks[0]["type"] != "member_changed" {
		t.Errorf("a web hook says that a membership changed and names nobody: %s", h)
	}

	// Being removed and being added read differently.
	f.mails, f.hooks = nil, nil
	emit(notify.Event{Kind: notify.MemberChanged, SpaceID: &sp.ID, RecipientID: &anna.User.ID, Detail: "removed admin"})
	emit(notify.Event{Kind: notify.MemberChanged, SpaceID: &sp.ID, RecipientID: &anna.User.ID, Detail: "added author"})
	f.run()
	m := f.mailTo()["anna@x.de"]
	for _, want := range []string{"You were removed from the space Operations.", "No role", "You were added to the space Operations as Author."} {
		if !strings.Contains(m, want) {
			t.Errorf("the mail lacks %q: %s", want, m)
		}
	}

	// The instance admin right: the person and the other instance admins are told, the one who acted is not.
	f.mails, f.hooks = nil, nil
	emit(notify.Event{Kind: notify.InstanceAdminChanged, RecipientID: &anna.User.ID, Detail: "granted"})
	f.run()
	mails = f.mailTo()
	if len(mails) != 2 || mails["anna@x.de"] == "" || mails["boss2@x.de"] == "" {
		t.Fatalf("the person and the other instance admin are told, not the one who acted: %v", keys(mails))
	}
	if !strings.Contains(mails["anna@x.de"], "You were made an instance admin.") || !strings.Contains(mails["anna@x.de"], "Admin rights") {
		t.Errorf("the person hears it in the second person: %s", mails["anna@x.de"])
	}
	for _, want := range []string{"anna@x.de was made an instance admin.", "Not agreed?", "audit log", "admin in every team space"} {
		if !strings.Contains(mails["boss2@x.de"], want) {
			t.Errorf("the mail to the other admin lacks %q: %s", want, mails["boss2@x.de"])
		}
	}
	if h, _ := json.Marshal(f.hooks); strings.Contains(string(h), "anna") || len(f.hooks) != 1 || f.hooks[0]["type"] != "instance_admin_changed" {
		t.Errorf("a web hook names nobody: %s", h)
	}
}

func TestDailyReportIsMadeOncePerRoleAndNotSentWhenEmpty(t *testing.T) {
	f := newFlow(t)
	ops, err := f.spaces.CreateTeam(f.ctx, spaces.CreateParams{Slug: "ops", Name: "Operations", RequireApproval: true, DefaultRole: authz.Reader})
	if err != nil {
		t.Fatal(err)
	}
	hr, err := f.spaces.CreateTeam(f.ctx, spaces.CreateParams{Slug: "hr", Name: "Personal", DefaultRole: authz.Reader})
	if err != nil {
		t.Fatal(err)
	}
	_ = f.actor("boss@x.de")
	_ = f.member(ops, f.actor("cora@x.de"), authz.Curator)
	author := f.member(ops, f.actor("anna@x.de"), authz.Author)
	sam := f.member(hr, f.actor("sam@x.de"), authz.Admin)
	for _, title := range []string{"Geheimtitel Eins", "Geheimtitel Zwei"} {
		if _, err := f.docs.Store(f.ctx, author, docs.StoreParams{SpaceID: ops.ID, Title: title, Content: "text " + title, Force: true}); err != nil {
			t.Fatal(err)
		}
	}

	// The report is chosen apart from the events: no event is on, a report is.
	f.clock = 2 * time.Hour
	at := time.Now().Add(f.clock).Add(-time.Minute).UTC().Format("15:04")
	yes := true
	if _, _, err := f.svc.SetSetting(f.ctx, "mail", notify.Patch{Report: &yes, ReportAt: &at}, uuid.New()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.SetSetting(f.ctx, "auto", notify.Patch{Report: &yes}, uuid.New()); err == nil {
		t.Errorf("the report goes by mail: a web hook cannot have it")
	}
	// Switching it on starts with the next occurrence of its time; this test lets the time of today count.
	if _, err := f.pool.Exec(f.ctx, `UPDATE notification_settings SET report_last = now() - interval '2 days' WHERE connection = 'mail'`); err != nil {
		t.Fatal(err)
	}
	f.run()
	mails := f.mailTo()
	if len(mails) != 2 || mails["boss@x.de"] == "" || mails["cora@x.de"] == "" {
		t.Fatalf("the instance admin and the curator get a report; the author, and the space admin of a quiet space, do not: %v", keys(mails))
	}
	for _, want := range []string{"Daily report", "Instance", "Knowledge entries", "2 new", "Waiting for review", "2 drafts", " UTC"} {
		if !strings.Contains(mails["boss@x.de"], want) {
			t.Errorf("the report of the instance lacks %q: %s", want, mails["boss@x.de"])
		}
	}
	for _, want := range []string{"Operations", "Waiting for review", "2 drafts"} {
		if !strings.Contains(mails["cora@x.de"], want) {
			t.Errorf("the report of the curator lacks %q: %s", want, mails["cora@x.de"])
		}
	}
	if strings.Contains(mails["cora@x.de"], "Knowledge entries") {
		t.Errorf("a curator is told about the review, not about the activity of the space")
	}
	for who, m := range mails {
		if strings.Contains(m, "Geheimtitel") || strings.Contains(m, "anna@x.de") {
			t.Errorf("a report holds figures, no title and no person (%s): %s", who, m)
		}
	}
	if n := f.count(`SELECT count(*) FROM notification_deliveries WHERE kind = 'daily_report' AND recipient_id = $1`, sam.User.ID); n != 0 {
		t.Errorf("an empty report leaves no delivery behind: %d", n)
	}

	// Once a day: running again changes nothing.
	f.mails = nil
	f.run()
	if len(f.mailTo()) != 0 {
		t.Errorf("a report is made once a day")
	}

	// A connection can be set to send empty reports.
	f.mails = nil
	if _, _, err := f.svc.SetSetting(f.ctx, "mail", notify.Patch{ReportEmpty: &yes}, uuid.New()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE notification_settings SET report_last = now() - interval '2 days' WHERE connection = 'mail'`); err != nil {
		t.Fatal(err)
	}
	f.run()
	mails = f.mailTo()
	if mails["sam@x.de"] == "" || !strings.Contains(mails["sam@x.de"], "Nothing to report for this period.") {
		t.Errorf("with report_empty the space admin gets a report that says there is nothing: %v", mails["sam@x.de"])
	}

	// What a person gets is decided with the rights at the moment of sending: a delivery for somebody who has no role
	// any more is dropped.
	f.mails = nil
	rita := f.actor("rita@x.de")
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO notification_deliveries (connection, kind, space_id, recipient_id, detail, send_after)
		VALUES ('mail', 'daily_report', $1, $2, $3, now())`, uuid.Nil, rita.User.ID, time.Now().Add(f.clock).UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	f.run()
	if len(f.mailTo()["rita@x.de"]) != 0 {
		t.Errorf("a person without a role gets no report")
	}

	// The report can be sent at once to look at it.
	f.mails = nil
	boss := f.actor("boss@x.de")
	if err := f.svc.SendReportNow(f.ctx, "mail", boss.User); err != nil {
		t.Fatal(err)
	}
	if m := f.mailTo()["boss@x.de"]; !strings.Contains(m, "Instance") {
		t.Errorf("SendReportNow sends the report: %s", m)
	}
}

func TestInstanceAdminsAreToldOfDraftsOnlyWhenTheSpaceHasNoAdminOfItsOwn(t *testing.T) {
	f := newFlow(t)
	ops, err := f.spaces.CreateTeam(f.ctx, spaces.CreateParams{Slug: "ops", Name: "Operations", RequireApproval: true, DefaultRole: authz.Reader})
	if err != nil {
		t.Fatal(err)
	}
	_ = f.actor("boss@x.de")
	second := f.actor("boss2@x.de")
	if err := f.users.SetInstanceAdmin(f.ctx, second.User.ID, true); err != nil {
		t.Fatal(err)
	}
	_ = f.member(ops, f.actor("cora@x.de"), authz.Curator)
	author := f.member(ops, f.actor("anna@x.de"), authz.Author)
	f.choose("mail", true, "", "draft_waiting")
	n := 0
	draft := func() map[string]string {
		t.Helper()
		f.mails = nil
		n++
		if _, err := f.docs.Store(f.ctx, author, docs.StoreParams{SpaceID: ops.ID, Title: fmt.Sprintf("Entwurf %d", n), Content: fmt.Sprintf("text %d", n), Force: true}); err != nil {
			t.Fatal(err)
		}
		f.run()
		return f.mailTo()
	}
	told := func(m map[string]string, who ...string) {
		t.Helper()
		if len(m) != len(who) {
			t.Fatalf("told %v, want %v", keys(m), who)
		}
		for _, w := range who {
			if m[w] == "" {
				t.Fatalf("%s is not told: %v", w, keys(m))
			}
		}
	}

	// No admin of the space: all instance admins are told, with the curator, and the mail says why.
	m := draft()
	told(m, "boss@x.de", "boss2@x.de", "cora@x.de")
	if !strings.Contains(m["boss@x.de"], "no admin of its own") || strings.Contains(m["cora@x.de"], "no admin of its own") {
		t.Errorf("the instance admin is told why, the curator is not: %s", m["boss@x.de"])
	}

	// An admin of the space: the instance admins are not told any more, the admin and the curator are.
	ada := f.member(ops, f.actor("ada@x.de"), authz.Admin)
	told(draft(), "ada@x.de", "cora@x.de")

	// Several admins of the space are all told.
	ada2 := f.member(ops, f.actor("ada2@x.de"), authz.Admin)
	told(draft(), "ada@x.de", "ada2@x.de", "cora@x.de")

	// A locked admin is no admin: the instance admins are told again.
	if err := f.users.SetActive(f.ctx, ada.User.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := f.users.SetActive(f.ctx, ada2.User.ID, false); err != nil {
		t.Fatal(err)
	}
	f.checker.InvalidateAll()
	told(draft(), "boss@x.de", "boss2@x.de", "cora@x.de")

	// An instance admin who is curator of the space by an entry of their own is told like any curator, even when the
	// space has an admin.
	if err := f.users.SetActive(f.ctx, ada.User.ID, true); err != nil {
		t.Fatal(err)
	}
	f.checker.InvalidateAll()
	boss := f.actor("boss@x.de")
	if err := f.spaces.SetMember(f.ctx, ops.ID, spaces.PrincipalUser, boss.User.ID, authz.Curator, boss.User.ID); err != nil {
		t.Fatal(err)
	}
	told(draft(), "ada@x.de", "boss@x.de", "cora@x.de")
}

func TestReportSaysHowTheServerIsAndIsSentForALicenceThatEnds(t *testing.T) {
	f := newFlow(t)
	ops, err := f.spaces.CreateTeam(f.ctx, spaces.CreateParams{Slug: "ops", Name: "Operations", DefaultRole: authz.Reader})
	if err != nil {
		t.Fatal(err)
	}
	_ = f.actor("boss@x.de")
	_ = f.member(ops, f.actor("cora@x.de"), authz.Curator)
	// Nothing happened: the accounts are old.
	if _, err := f.pool.Exec(f.ctx, `UPDATE users SET created_at = now() - interval '10 days'`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(2 * time.Hour).UTC()
	info := notify.SystemInfo{
		Sections: notify.SectionsInfo{Model: "bge-m3", Total: 732, Pending: 100},
		Tasks: []notify.TaskRun{{Name: "reembed", LastRun: now.Add(-3 * time.Minute)}, {Name: "audit_retention"},
			{Name: "notifications", LastRun: now.Add(-time.Minute), Err: "smtp: connection refused"}},
	}
	far := now.AddDate(0, 0, 200)
	info.Licence = &notify.LicenceStatus{Status: "valid", Valid: true, Summary: "Pro edition, licensed to Example GmbH", Expires: &far}
	f.svc.SetSystem(func(context.Context) (notify.SystemInfo, error) { return info, nil })

	f.clock = 2 * time.Hour
	at := now.Add(-time.Minute).Format("15:04")
	yes := true
	if _, _, err := f.svc.SetSetting(f.ctx, "mail", notify.Patch{Report: &yes, ReportAt: &at}, uuid.New()); err != nil {
		t.Fatal(err)
	}
	again := func() {
		t.Helper()
		f.mails = nil
		if _, err := f.pool.Exec(f.ctx, `UPDATE notification_settings SET report_last = now() - interval '2 days' WHERE connection = 'mail'`); err != nil {
			t.Fatal(err)
		}
		f.run()
	}

	// The state of the server is no reason to send the report: with nothing to say it is not sent.
	again()
	if m := f.mailTo(); len(m) != 0 {
		t.Fatalf("a report with only the state of the server is not sent: %v", keys(m))
	}

	// A licence that ends within 14 days is a reason; the mail says how the server is.
	soon := now.AddDate(0, 0, 10)
	info.Licence = &notify.LicenceStatus{Status: "valid", Valid: true, Summary: "Pro edition, licensed to Example GmbH", Expires: &soon}
	again()
	m := f.mailTo()
	if len(m) != 1 || m["boss@x.de"] == "" {
		t.Fatalf("only the instance admin gets it: %v", keys(m))
	}
	for _, want := range []string{"System", "Indexing", "632 of 732 sections embedded", "100 new waiting", "Background tasks, last run", "reembed: ",
		"audit_retention: has not run yet", "failed: smtp: connection refused", "Licence", "licensed to Example GmbH", "The term ends on", "in 10 days"} {
		if !strings.Contains(m["boss@x.de"], want) {
			t.Errorf("the report lacks %q: %s", want, m["boss@x.de"])
		}
	}

	// A licence that does not apply any more is a reason too.
	info.Licence = &notify.LicenceStatus{Status: "expired", Valid: false, Summary: "Licence expired; the instance runs as Community"}
	again()
	if m := f.mailTo(); !strings.Contains(m["boss@x.de"], "Licence expired") {
		t.Errorf("an expired licence is a reason to send: %v", keys(m))
	}

	// Far from its end it is only information, which a connection set to send empty reports includes.
	info.Licence = &notify.LicenceStatus{Status: "valid", Valid: true, Summary: "Pro edition, licensed to Example GmbH", Expires: &far}
	if _, _, err := f.svc.SetSetting(f.ctx, "mail", notify.Patch{ReportEmpty: &yes}, uuid.New()); err != nil {
		t.Fatal(err)
	}
	again()
	m = f.mailTo()
	if !strings.Contains(m["boss@x.de"], "Nothing to report for this period.") || !strings.Contains(m["boss@x.de"], "Valid until") || !strings.Contains(m["boss@x.de"], "Indexing") {
		t.Errorf("an empty report still says how the server is: %v", m["boss@x.de"])
	}
	// The part about the server is for instance admins only.
	if strings.Contains(m["cora@x.de"], "Indexing") || strings.Contains(m["cora@x.de"], "Licence") {
		t.Errorf("the curator is told nothing about the server: %s", m["cora@x.de"])
	}
}

func TestWhatAPersonSwitchedOffIsNotSent(t *testing.T) {
	f := newFlow(t)
	ops, err := f.spaces.CreateTeam(f.ctx, spaces.CreateParams{Slug: "ops", Name: "Operations", RequireApproval: true, DefaultRole: authz.Reader})
	if err != nil {
		t.Fatal(err)
	}
	hr, err := f.spaces.CreateTeam(f.ctx, spaces.CreateParams{Slug: "hr", Name: "Personal", RequireApproval: true, DefaultRole: authz.Reader})
	if err != nil {
		t.Fatal(err)
	}
	boss := f.actor("boss@x.de")
	cora := f.member(ops, f.actor("cora@x.de"), authz.Curator)
	cora = f.member(hr, cora, authz.Curator)
	ada := f.member(ops, f.actor("ada@x.de"), authz.Admin)
	author := f.member(ops, f.actor("anna@x.de"), authz.Author)
	author = f.member(hr, author, authz.Author)
	f.choose("mail", true, "", "draft_waiting", "draft_approved", "member_changed", "instance_admin_changed")
	n := 0
	draft := func(sp spaces.Space) map[string]string {
		t.Helper()
		f.mails = nil
		n++
		if _, err := f.docs.Store(f.ctx, author, docs.StoreParams{SpaceID: sp.ID, Title: fmt.Sprintf("Entwurf %d", n), Content: fmt.Sprintf("text %d", n), Force: true}); err != nil {
			t.Fatal(err)
		}
		f.run()
		return f.mailTo()
	}
	told := func(m map[string]string, who ...string) {
		t.Helper()
		if len(m) != len(who) {
			t.Fatalf("told %v, want %v", keys(m), who)
		}
		for _, w := range who {
			if m[w] == "" {
				t.Fatalf("%s is not told: %v", w, keys(m))
			}
		}
	}
	off := func(u users.User, kind string, space *uuid.UUID) {
		t.Helper()
		if err := f.svc.SetChoice(f.ctx, u.ID, notify.Choice{Kind: kind, Space: space}); err != nil {
			t.Fatal(err)
		}
	}

	// Nothing chosen: as the roles say. Ada is the admin of Operations, the instance admin is not told.
	told(draft(ops), "ada@x.de", "cora@x.de")

	// One space off, for waiting drafts only: Cora is still told in the other space.
	off(cora.User, string(notify.DraftWaiting), &ops.ID)
	told(draft(ops), "ada@x.de")
	told(draft(hr), "boss@x.de", "cora@x.de") // Personal has no admin of its own: the instance admin is told too

	// The only admin of a space switched it off: she does not count as the admin who sees the draft, so the
	// instance admin is told until somebody is named (the fallback is decided after the choices).
	off(ada.User, string(notify.DraftWaiting), nil)
	told(draft(ops), "boss@x.de")
	if err := f.svc.ClearChoice(f.ctx, ada.User.ID, notify.Choice{Kind: string(notify.DraftWaiting)}); err != nil {
		t.Fatal(err)
	}
	told(draft(ops), "ada@x.de")

	// A kind off, and everything off; the notice about the instance admin right is never switched off.
	off(cora.User, string(notify.DraftWaiting), nil)
	off(cora.User, notify.ChoiceAll, nil)
	told(draft(hr), "boss@x.de")
	f.mails = nil
	by := boss.User.ID
	if err := f.svc.Emit(f.ctx, f.pool, notify.Event{Kind: notify.InstanceAdminChanged, RecipientID: &cora.User.ID, ActorID: &by}); err != nil {
		t.Fatal(err)
	}
	f.run()
	if m := f.mailTo(); m["cora@x.de"] == "" {
		t.Errorf("the notice about the instance admin right reaches a person who switched everything off: %v", keys(m))
	}

	// A choice takes effect at once, also for a notice that waits (here in a digest).
	f.choose("mail", true, "digest", "draft_waiting")
	if err := f.svc.ClearChoice(f.ctx, cora.User.ID, notify.Choice{Kind: notify.ChoiceAll}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.ClearChoice(f.ctx, cora.User.ID, notify.Choice{Kind: string(notify.DraftWaiting)}); err != nil {
		t.Fatal(err)
	}
	f.mails = nil
	n++
	if _, err := f.docs.Store(f.ctx, author, docs.StoreParams{SpaceID: hr.ID, Title: fmt.Sprintf("Entwurf %d", n), Content: "wartet im Digest", Force: true}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Run(f.ctx); err != nil { // routed, waits for the time of the digest
		t.Fatal(err)
	}
	off(cora.User, string(notify.DraftWaiting), &hr.ID)
	f.run()
	if m := f.mailTo(); m["cora@x.de"] != "" {
		t.Errorf("a choice made while the notice waited was not respected: %v", keys(m))
	}
	if c := f.count(`SELECT count(*) FROM notification_deliveries WHERE recipient_id = $1 AND status = 'pending'`, cora.User.ID); c != 0 {
		t.Errorf("the delivery of a notice that was switched off is dropped: %d", c)
	}

	// The daily report is switched off as a whole, and only so.
	f.clock = 2 * time.Hour
	at := time.Now().Add(f.clock).Add(-time.Minute).UTC().Format("15:04")
	yes := true
	if _, _, err := f.svc.SetSetting(f.ctx, "mail", notify.Patch{Report: &yes, ReportAt: &at}, uuid.New()); err != nil {
		t.Fatal(err)
	}
	report := func() map[string]string {
		t.Helper()
		f.mails = nil
		if _, err := f.pool.Exec(f.ctx, `UPDATE notification_settings SET report_last = now() - interval '2 days' WHERE connection = 'mail'`); err != nil {
			t.Fatal(err)
		}
		f.run()
		return f.mailTo()
	}
	if m := report(); m["cora@x.de"] == "" || m["boss@x.de"] == "" {
		t.Fatalf("the report goes to the curator and the instance admin: %v", keys(m))
	}
	off(cora.User, string(notify.DailyReport), nil)
	if m := report(); m["cora@x.de"] != "" || m["boss@x.de"] == "" {
		t.Errorf("a person who switched the report off does not get it: %v", keys(m))
	}

	// What can be chosen is checked, and only the people are counted.
	if err := f.svc.SetChoice(f.ctx, cora.User.ID, notify.Choice{Kind: string(notify.InstanceAdminChanged)}); !errors.Is(err, notify.ErrFloor) {
		t.Errorf("the notice about the admin right has a floor: %v", err)
	}
	if err := f.svc.SetChoice(f.ctx, cora.User.ID, notify.Choice{Kind: "nonsense"}); err == nil {
		t.Errorf("an unknown kind is refused")
	}
	if err := f.svc.SetChoice(f.ctx, cora.User.ID, notify.Choice{Kind: string(notify.DraftApproved), Space: &ops.ID}); err == nil {
		t.Errorf("a space can be chosen only for waiting drafts")
	}
	if p, _ := f.svc.ChoiceStats(f.ctx); p != 1 {
		t.Errorf("one person has choices: %d", p)
	}
	if err := f.svc.ResetChoices(f.ctx, cora.User.ID); err != nil {
		t.Fatal(err)
	}
	if cs, _ := f.svc.Choices(f.ctx, cora.User.ID); len(cs) != 0 {
		t.Errorf("reset removes all choices: %v", cs)
	}
}

func TestTheMailSaysHowToChooseOnlyWhenTheEditionLetsPeopleChoose(t *testing.T) {
	f := newFlow(t)
	ops, _ := f.spaces.CreateTeam(f.ctx, spaces.CreateParams{Slug: "ops", Name: "Operations", RequireApproval: true, DefaultRole: authz.Reader})
	_ = f.member(ops, f.actor("cora@x.de"), authz.Curator)
	author := f.member(ops, f.actor("anna@x.de"), authz.Author)
	f.choose("mail", true, "", "draft_waiting")
	send := func(title string) string {
		t.Helper()
		f.mails = nil
		if _, err := f.docs.Store(f.ctx, author, docs.StoreParams{SpaceID: ops.ID, Title: title, Content: "text " + title, Force: true}); err != nil {
			t.Fatal(err)
		}
		f.run()
		return f.mailTo()["cora@x.de"]
	}
	if m := send("Eins"); m == "" || strings.Contains(m, "Show my notification settings") {
		t.Errorf("without the feature the mail has no such line: %s", m)
	}
	f.mu.Lock()
	f.choices = true
	f.mu.Unlock()
	if m := send("Zwei"); !strings.Contains(m, "Show my notification settings") {
		t.Errorf("with the feature the mail says how to choose: %s", m)
	}
}

func TestReportSaysHowMuchRoomAtriumTakesAndLeaves(t *testing.T) {
	f := newFlow(t)
	ops, err := f.spaces.CreateTeam(f.ctx, spaces.CreateParams{Slug: "ops", Name: "Operations", DefaultRole: authz.Reader})
	if err != nil {
		t.Fatal(err)
	}
	_ = f.actor("boss@x.de")
	_ = f.member(ops, f.actor("cora@x.de"), authz.Curator)
	if _, err := f.pool.Exec(f.ctx, `UPDATE users SET created_at = now() - interval '10 days'`); err != nil {
		t.Fatal(err)
	}
	const gb = int64(1) << 30
	st := &notify.StorageInfo{
		DatabaseBytes:   5*gb + gb/2,
		Largest:         []notify.TableSize{{Name: "chunks", Bytes: 3 * gb}, {Name: "audit_log", Bytes: gb}, {Name: "documents", Bytes: gb / 4}},
		Disks:           []notify.DiskSpace{{Path: "/", Total: uint64(160 * gb), Free: uint64(40 * gb)}},
		WarnFreePercent: 15, WarnFreeBytes: uint64(2 * gb),
	}
	info := notify.SystemInfo{Storage: st}
	f.svc.SetSystem(func(context.Context) (notify.SystemInfo, error) { return info, nil })
	f.clock = 2 * time.Hour
	at := time.Now().Add(2*time.Hour - time.Minute).UTC().Format("15:04")
	yes := true
	if _, _, err := f.svc.SetSetting(f.ctx, "mail", notify.Patch{Report: &yes, ReportAt: &at}, uuid.New()); err != nil {
		t.Fatal(err)
	}
	again := func() map[string]string {
		t.Helper()
		f.mails = nil
		if _, err := f.pool.Exec(f.ctx, `UPDATE notification_settings SET report_last = now() - interval '2 days' WHERE connection = 'mail'`); err != nil {
			t.Fatal(err)
		}
		f.run()
		return f.mailTo()
	}

	// Plenty of room is information only: with nothing else to say the report is not sent.
	if m := again(); len(m) != 0 {
		t.Fatalf("room that is left is no reason to send the report: %v", keys(m))
	}

	// A connection that sends empty reports shows what Atrium takes and what is left.
	if _, _, err := f.svc.SetSetting(f.ctx, "mail", notify.Patch{ReportEmpty: &yes}, uuid.New()); err != nil {
		t.Fatal(err)
	}
	m := again()
	for _, want := range []string{"Database size: 5.5 GB", "5.5 GB", "Largest tables: chunks 3.0 GB, audit_log 1.0 GB, documents 256.0 MB",
		"Disk space (server)", "/: 40.0 GB of 160.0 GB free (25 %)"} {
		if !strings.Contains(m["boss@x.de"], want) {
			t.Errorf("the report lacks %q: %s", want, m["boss@x.de"])
		}
	}
	if strings.Contains(m["boss@x.de"], "running low") {
		t.Errorf("40 of 160 GB is not low: %s", m["boss@x.de"])
	}
	if strings.Contains(m["cora@x.de"], "Database size") || strings.Contains(m["cora@x.de"], "Disk space") {
		t.Errorf("the curator is told nothing about the room: %s", m["cora@x.de"])
	}
	if strings.Contains(m["boss@x.de"], "Maintenance") {
		t.Errorf("nothing to rebuild, but the report points at the maintenance: %s", m["boss@x.de"])
	}
	// Tables or indexes that could be rebuilt are a hint, never a reason to send the report.
	info.Maintenance = &notify.MaintenanceHint{Objects: 3, Gain: 187 << 20}
	if _, _, err := f.svc.SetSetting(f.ctx, "mail", notify.Patch{ReportEmpty: new(bool)}, uuid.New()); err != nil {
		t.Fatal(err)
	}
	if m := again(); len(m) != 0 {
		t.Fatalf("a hint about the maintenance is no reason to send the report: %v", keys(m))
	}
	if _, _, err := f.svc.SetSetting(f.ctx, "mail", notify.Patch{ReportEmpty: &yes}, uuid.New()); err != nil {
		t.Fatal(err)
	}
	m = again()
	for _, want := range []string{"Maintenance", "3 tables or indexes take much more room than their rows justify, up to 187.0 MB", "maintenance plan"} {
		if !strings.Contains(m["boss@x.de"], want) {
			t.Errorf("the report lacks %q: %s", want, m["boss@x.de"])
		}
	}
	if strings.Contains(m["cora@x.de"], "Maintenance") {
		t.Errorf("the curator is told about the maintenance: %s", m["cora@x.de"])
	}
	info.Maintenance = nil
	if _, _, err := f.svc.SetSetting(f.ctx, "mail", notify.Patch{ReportEmpty: new(bool)}, uuid.New()); err != nil {
		t.Fatal(err)
	}

	// Less than the share free is a reason to send, and the mail says which disk.
	st.Disks = []notify.DiskSpace{{Path: "/", Total: uint64(160 * gb), Free: uint64(10 * gb)}, {Path: "/pgdata", Total: uint64(500 * gb), Free: uint64(300 * gb)}}
	m = again()
	if !strings.Contains(m["boss@x.de"], "/: 10.0 GB of 160.0 GB free (6 %), running low") || strings.Contains(m["boss@x.de"], "/pgdata: 300.0 GB of 500.0 GB free (60 %), running low") {
		t.Errorf("only the disk that runs low is called low: %v", m["boss@x.de"])
	}
	if !strings.Contains(m["boss@x.de"], "/pgdata: 300.0 GB of 500.0 GB free (60 %)") {
		t.Errorf("every disk is listed: %v", m["boss@x.de"])
	}

	// Less than the size free is a reason too, even on a big disk and with the share not checked.
	st.WarnFreePercent = 0
	st.Disks = []notify.DiskSpace{{Path: "/", Total: uint64(1000 * gb), Free: uint64(gb + gb/2)}}
	m = again()
	if !strings.Contains(m["boss@x.de"], "/: 1.5 GB of 1000.0 GB free (less than 1 %), running low") {
		t.Errorf("1.5 GB left is low by size: %v", m["boss@x.de"])
	}

	// With both checks off nothing is low.
	st.WarnFreeBytes = 0
	if m = again(); len(m) != 0 {
		t.Errorf("with both warnings off the room is information only: %v", keys(m))
	}

	// How the size changed over the days the server has a record of; without a record nothing is said.
	if _, _, err := f.svc.SetSetting(f.ctx, "mail", notify.Patch{ReportEmpty: &yes}, uuid.New()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		g    *notify.DatabaseGrowth
		want string
	}{
		{&notify.DatabaseGrowth{Bytes: gb / 2, Days: 7}, "Database size: 5.5 GB, +512.0 MB in 7 days"},
		{&notify.DatabaseGrowth{Bytes: -gb, Days: 3}, "Database size: 5.5 GB, -1.0 GB in 3 days"},
		{&notify.DatabaseGrowth{Bytes: 0, Days: 1}, "Database size: 5.5 GB, unchanged in 1 day"},
		{nil, "Database size: 5.5 GB\r\n"},
	} {
		st.Growth = c.g
		if m = again(); !strings.Contains(m["boss@x.de"], c.want) {
			t.Errorf("the report lacks %q: %s", c.want, m["boss@x.de"])
		}
	}
	st.Growth = nil

	// A disk that cannot be read and a database size that cannot be read are said so, and are no reason to send.
	st.Disks = []notify.DiskSpace{{Path: "/gone", Err: "no such file or directory"}}
	st.DatabaseErr = "permission denied"
	if _, _, err := f.svc.SetSetting(f.ctx, "mail", notify.Patch{ReportEmpty: &yes}, uuid.New()); err != nil {
		t.Fatal(err)
	}
	m = again()
	for _, want := range []string{"Database size", "could not be read: permission denied", "/gone: cannot be read (no such file or directory)"} {
		if !strings.Contains(m["boss@x.de"], want) {
			t.Errorf("the report lacks %q: %s", want, m["boss@x.de"])
		}
	}
}
