package notify

import (
	"bytes"
	"context"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/users"
)

// kindTest is the notice of admin_notifications action=test. It is no event of Kinds.
const kindTest Kind = "test"

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// line is the sentence for one delivery. space is "" when the space is not named. It says that something
// waits and never what it is: it is the whole text of a web hook, whose readers are a channel, and the
// heading of a mail, which lists below what waits (see item).
func line(d delivery, space string) string {
	in := ""
	if space != "" {
		in = " in the space " + space
	}
	switch d.kind {
	case DraftWaiting:
		return fmt.Sprintf("%d %s for review%s.", d.count, plural(d.count, "draft waits", "drafts wait"), in)
	case DraftApproved:
		return fmt.Sprintf("%d of your %s approved%s.", d.count, plural(d.count, "drafts was", "drafts were"), in)
	case DraftReturned:
		return fmt.Sprintf("%d of your %s returned to you with a note%s.", d.count, plural(d.count, "drafts was", "drafts were"), in)
	case ReviewDue:
		return fmt.Sprintf("%d %s reached the review date%s.", d.count, plural(d.count, "entry has", "entries have"), in)
	case ItemReceived:
		return fmt.Sprintf("%d %s for you to review.", d.count, plural(d.count, "item was sent to your personal space and waits", "items were sent to your personal space and wait"))
	case HealthChanged:
		name, state, _ := strings.Cut(d.detail, " ")
		if state == "ok" {
			return fmt.Sprintf("The health check %s is ok again.", name)
		}
		return fmt.Sprintf("The health check %s is failing. Ask your assistant for the system health.", name)
	case TaskFailed:
		name, state, _ := strings.Cut(d.detail, " ")
		state, reason, _ := strings.Cut(state, ": ")
		if reason != "" {
			reason = ": " + reason
		}
		switch state {
		case "ok":
			return fmt.Sprintf("The background task %s works again.", name)
		case "held":
			return fmt.Sprintf("The background task %s is held and waits for a decision%s.", name, reason)
		}
		return fmt.Sprintf("The background task %s failed%s.", name, reason)
	case MemberChanged:
		if space != "" {
			return fmt.Sprintf("%d %s in the space %s.", d.count, plural(d.count, "membership changed", "memberships changed"), space)
		}
		return fmt.Sprintf("%d %s in a team space.", d.count, plural(d.count, "membership changed", "memberships changed"))
	case InstanceAdminChanged:
		return "The instance admin rights changed. Ask your assistant who the instance admins are."
	case kindTest:
		return "This is a test notice. Nothing is wrong."
	}
	return "Something changed."
}

// spaceName returns the name of the space of a delivery, "" if there is none.
func (s *Service) spaceName(ctx context.Context, id uuid.UUID) string {
	if id == uuid.Nil || s.spaces == nil {
		return ""
	}
	sp, err := s.spaces.GetByID(ctx, id)
	if err != nil || sp.Type == "personal" {
		return ""
	}
	return sp.Name
}

// item is what one event of a mail is about, looked up when the message is made. A mail goes to one person
// who may see what it names: a curator or admin of the space, the author, the owner of the personal space.
// A web hook never gets this: its readers are a channel, not a person.
type item struct {
	Title  string
	Type   string // the knowledge type, or "Skill"
	Author string
	Actor  string    // who caused the event
	Note   string    // the note of a decision
	When   time.Time // when it happened
	Gone   bool      // the entry no longer exists
	// Person is the one a change of rights is about; Self is true when that is the person the mail goes to.
	Person string
	Self   bool
}

const (
	maxTitle = 160
	maxNote  = 400
)

func shorten(v string, n int) string {
	v = strings.Join(strings.Fields(v), " ")
	if r := []rune(v); len(r) > n {
		return string(r[:n]) + "…"
	}
	return v
}

// person is the name of an account for a mail: the display name and the address.
func person(u users.User) string {
	if u.DisplayName != "" && u.Email != "" {
		return u.DisplayName + " (" + u.Email + ")"
	}
	if u.DisplayName != "" {
		return u.DisplayName
	}
	return u.Email
}

func (s *Service) personName(ctx context.Context, id *uuid.UUID) string {
	if id == nil {
		return ""
	}
	u, err := s.users.Get(ctx, *id)
	if err != nil {
		return ""
	}
	return person(u)
}

// items looks up what the events of a delivery are about, in the order they happened.
func (s *Service) items(ctx context.Context, d delivery) []item {
	if len(d.events) == 0 || d.kind == HealthChanged || d.kind == TaskFailed || d.kind == kindTest {
		return nil
	}
	rows, err := s.pool.Query(ctx, `SELECT subject_id, subject_kind, actor_id, created_at, recipient_id FROM notification_events
		WHERE id = ANY($1) ORDER BY created_at, id`, d.events)
	if err != nil {
		return nil
	}
	type ref struct {
		subject *uuid.UUID
		kind    string
		actor   *uuid.UUID
		when    time.Time
		about   *uuid.UUID
	}
	var refs []ref
	for rows.Next() {
		var r ref
		if err := rows.Scan(&r.subject, &r.kind, &r.actor, &r.when, &r.about); err != nil {
			rows.Close()
			return nil
		}
		refs = append(refs, r)
	}
	rows.Close()
	var out []item
	for _, r := range refs {
		if d.kind == MemberChanged || d.kind == InstanceAdminChanged {
			it := item{Actor: s.personName(ctx, r.actor), When: r.when, Person: s.personName(ctx, r.about)}
			it.Self = r.about != nil && *r.about == d.recipient
			out = append(out, it)
			continue
		}
		if r.subject == nil {
			continue
		}
		it := item{Actor: s.personName(ctx, r.actor), When: r.when}
		var author *uuid.UUID
		var typ, note *string
		var err error
		if r.kind == "skill" {
			it.Type = "Skill"
			err = s.pool.QueryRow(ctx, `SELECT s.name, v.created_by, v.review_note FROM skills s
				JOIN LATERAL (SELECT created_by, review_note FROM skill_versions WHERE skill_id = s.id ORDER BY version DESC LIMIT 1) v ON true
				WHERE s.id = $1`, *r.subject).Scan(&it.Title, &author, &note)
		} else {
			err = s.pool.QueryRow(ctx, `SELECT title, author_id, knowledge_type, review_note FROM documents WHERE id = $1`,
				*r.subject).Scan(&it.Title, &author, &typ, &note)
			if typ != nil && *typ != "" {
				it.Type = strings.ToUpper((*typ)[:1]) + (*typ)[1:]
			}
		}
		if err != nil {
			it = item{Actor: it.Actor, When: it.When, Title: "an entry that no longer exists", Gone: true}
		} else if d.kind == ReviewDue {
			// The date that matters is the review date, not the day the notice was made.
			var due *time.Time
			if s.pool.QueryRow(ctx, `SELECT review_due_at FROM documents WHERE id = $1`, *r.subject).Scan(&due) == nil && due != nil {
				it.When = *due
			}
		}
		it.Title = shorten(it.Title, maxTitle)
		it.Author = s.personName(ctx, author)
		if note != nil && (d.kind == DraftReturned || d.kind == DraftApproved) {
			it.Note = shorten(*note, maxNote)
		}
		out = append(out, it)
	}
	return out
}

// look is how a kind of notice appears: a badge, an accent colour, who did what, why the person is told and
// what to ask the assistant. The assistant is the way in, since there is no page to link to.
type look struct {
	Badge  string
	Accent string // a hex colour
	Actor  string // what the person who caused the event did
	Reason string
	Prompt string
}

func lookOf(k Kind, space string) look {
	switch k {
	case DraftWaiting:
		p := "Which drafts are waiting for my review?"
		if space != "" {
			p = "Which drafts are waiting for review in " + space + "?"
		}
		return look{"Review needed", "#b7791f", "Submitted by", "You are told because you can review drafts in this space.", p}
	case DraftApproved:
		return look{"Approved", "#2e7d32", "Approved by", "You are told because you wrote the draft.", "What happened to my drafts?"}
	case DraftReturned:
		return look{"Returned for revision", "#c2410c", "Returned by", "You are told because you wrote the draft.", "What happened to my drafts?"}
	case ReviewDue:
		p := "Which entries are due for review?"
		if space != "" {
			p = "Which entries in " + space + " are due for review?"
		}
		return look{"Review due", "#8a6d1c", "", "You are told because you are responsible for the entry, or you can review entries in its space.", p}
	case ItemReceived:
		return look{"Received", "#2563a8", "Sent by", "You are told because it was sent to your personal space.", "What was sent to my personal space?"}
	case HealthChanged:
		return look{"System health", "#c62828", "By", "You are told because you are an instance admin.", "Show me the system health."}
	case TaskFailed:
		return look{"Background task", "#c62828", "By", "You are told because you are an instance admin, or an admin of the collection the task keeps up to date.", "What is wrong with the background tasks?"}
	case DailyReport:
		return look{"Daily report", "#34607f", "", "", ""}
	case MemberChanged:
		return look{"Access change", "#5b2d8e", "Changed by", "You are told because your role in a space changed. A role says who may do what in the space; it is not about content.",
			"Which spaces can I use, and with what role?"}
	case InstanceAdminChanged:
		return look{"Admin rights", "#9b1c3c", "Changed by", "You are told because the right to administer this instance changed hands, and you hold it or it was yours.",
			"Who are the instance admins?"}
	}
	return look{"Test", "#1b3358", "By", "You are told because an instance admin sent a test notice.", ""}
}

// ago says how long ago something happened, roughly.
func ago(now, then time.Time) string {
	d := now.Sub(then)
	switch {
	case then.IsZero() || d < 0:
		return ""
	case d < 2*time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}

// section is one delivery as the mail shows it.
type section struct {
	Badge   string
	Accent  string
	Heading string
	Space   string
	Items   []mailItem
	More    int
	Prompt  string
	Reason  string
	// Report holds the figures of a daily report; Window names the period and Note says that there is nothing in it.
	Report []reportRow
	Window string
	Note   string
	// Rights is set for a change of roles or of the instance admin right: such a notice is about who may do
	// what, not about content, and the mail makes that the first thing to see.
	Rights *rightsView
}

// mailItem is an item with the facts a reader prioritises by, as text. A fact that is the same as another
// (the actor who is also the author) is left out.
type mailItem struct {
	item
	ActorLabel string // "Returned by"; empty, with the name, when the actor is the author
	ActorName  string
	Age        string
	Date       string
}

func (s *Service) section(ctx context.Context, d delivery) section {
	space := s.spaceName(ctx, d.space)
	if space == "" && d.kind == ItemReceived {
		space = "Your personal space"
	}
	lk := lookOf(d.kind, s.spaceName(ctx, d.space))
	heading := line(d, "")
	if d.kind == HealthChanged { // the box below says what to ask
		heading = strings.TrimSuffix(heading, " Ask your assistant for the system health.")
	}
	sec := section{Badge: lk.Badge, Accent: lk.Accent, Heading: heading, Space: space, Prompt: lk.Prompt, Reason: lk.Reason}
	if d.kind == DraftWaiting && d.recipient != uuid.Nil {
		// An instance admin who has no role of their own in the space is told because the space has no admin of
		// its own: say so, so that a mail that looks unexpected is understood.
		if u, err := s.users.Get(ctx, d.recipient); err == nil && u.InstanceAdmin {
			if ex, err := s.checker.ExplicitRoles(ctx, u); err == nil && !ex.Can(d.space, authz.Curator) {
				sec.Reason = "You are told because you are an instance admin and this space has no admin of its own. Name one (space_add_member) and you are no longer told of its drafts."
			}
		}
	}
	now := s.now()
	for _, it := range s.items(ctx, d) {
		mi := mailItem{item: it, Age: ago(now, it.When)}
		if !it.When.IsZero() {
			mi.Date = it.When.UTC().Format("2 Jan 2006, 15:04 UTC")
		}
		if it.Actor != "" && it.Actor != it.Author {
			mi.ActorLabel, mi.ActorName = lk.Actor, it.Actor
		}
		sec.Items = append(sec.Items, mi)
	}
	if len(sec.Items) > 0 && d.count > len(sec.Items) {
		sec.More = d.count - len(sec.Items)
	}
	if d.kind == MemberChanged || d.kind == InstanceAdminChanged {
		sec.applyRights(d, space)
	}
	return sec
}

func (sec section) text() string {
	var b strings.Builder
	b.WriteString(strings.ToUpper(sec.Badge) + "\r\n" + sec.Heading + "\r\n")
	if sec.Space != "" {
		b.WriteString("Space: " + sec.Space + "\r\n")
	}
	if sec.Window != "" {
		b.WriteString("Period: " + sec.Window + "\r\n")
	}
	for _, r := range sec.Report {
		switch {
		case r.Head:
			b.WriteString("\r\n\r\n  " + strings.ToUpper(r.Label))
		case len(r.Lines) > 0:
			b.WriteString("\r\n  " + r.Label + ":")
			if r.Value != "" {
				b.WriteString(" " + r.Value)
			}
			for _, l := range r.Lines {
				b.WriteString("\r\n    " + l)
			}
		default:
			b.WriteString("\r\n  " + r.Label + ": " + r.Value)
		}
	}
	if len(sec.Report) > 0 {
		b.WriteString("\r\n")
	}
	if sec.Note != "" {
		b.WriteString("\r\n" + sec.Note + "\r\n")
	}
	if r := sec.Rights; r != nil {
		b.WriteString("This is about access, not about content.\r\n")
		if r.From != "" || r.To != "" {
			b.WriteString("\r\n  Role: " + strings.TrimSpace(r.From+" -> "+r.To) + "\r\n")
		}
		b.WriteString("\r\n" + r.Meaning + "\r\n")
	}
	for _, it := range sec.Items {
		title := it.Title
		if title == "" {
			title = it.Person
		}
		if title == "" {
			title = "Change"
		}
		b.WriteString("\r\n  * " + title + "\r\n")
		var meta []string
		if it.Type != "" {
			meta = append(meta, it.Type)
		}
		if it.Author != "" {
			meta = append(meta, "Author: "+it.Author)
		}
		if it.ActorName != "" {
			meta = append(meta, it.ActorLabel+": "+it.ActorName)
		}
		if it.Date != "" {
			meta = append(meta, it.Date)
		}
		if len(meta) > 0 {
			b.WriteString("    " + strings.Join(meta, " | ") + "\r\n")
		}
		if it.Note != "" {
			b.WriteString("    Note: " + it.Note + "\r\n")
		}
	}
	if sec.More > 0 {
		fmt.Fprintf(&b, "\r\n  and %d more\r\n", sec.More)
	}
	if sec.Rights != nil && sec.Rights.Warn != "" {
		b.WriteString("\r\n" + sec.Rights.Warn + "\r\n")
	}
	if sec.Prompt != "" {
		b.WriteString("\r\nAsk your assistant: \"" + sec.Prompt + "\"\r\n")
	}
	return b.String()
}

// mailBodies renders the plain-text and the HTML part of a mail.
func (s *Service) mailBodies(secs []section, card *statusCard) (text, html string) {
	var t strings.Builder
	for i, sec := range secs {
		if i > 0 {
			t.WriteString("\r\n-----\r\n\r\n")
		}
		t.WriteString(sec.text())
	}
	if card != nil {
		t.WriteString(card.text())
	}
	t.WriteString("\r\n--\r\n" + s.productName() + "\r\n")
	rs := reasons(secs)
	if s.opt.PersonalChoices != nil && s.opt.PersonalChoices() {
		rs = append(rs, personalChoicesLine)
	}
	for _, r := range rs {
		t.WriteString(r + "\r\n")
	}
	var h bytes.Buffer
	data := struct {
		Instance, Product string
		Preheader         string
		Sections          []section
		Status            *statusCard
		Reasons           []string
	}{s.instance(), s.productName(), preheader(secs), secs, card, rs}
	if err := htmlMail.Execute(&h, data); err != nil {
		return t.String(), "" // the plain-text part alone
	}
	return t.String(), h.String()
}

// personalChoicesLine is the last line of a mail when people can choose what they are told.
const personalChoicesLine = "To change what you are told, ask your assistant: " + "\"Show my notification settings.\""

// reasons are the distinct reasons why the person is told, for the footer.
func reasons(secs []section) []string {
	var out []string
	seen := map[string]bool{}
	for _, sec := range secs {
		if sec.Reason != "" && !seen[sec.Reason] {
			seen[sec.Reason] = true
			out = append(out, sec.Reason)
		}
	}
	return out
}

// preheader is the line a mail program shows after the subject.
func preheader(secs []section) string {
	if len(secs) == 0 {
		return ""
	}
	if len(secs[0].Report) > 0 {
		p := secs[0].Heading + ": "
		shown := 0
		for _, r := range secs[0].Report {
			if r.Head || r.Context || shown == 2 {
				continue
			}
			i := shown
			shown++
			if i > 0 {
				p += "; "
			}
			p += r.Label + " " + r.Value
		}
		return p
	}
	if len(secs) == 1 && len(secs[0].Items) > 0 {
		p := secs[0].Heading
		if secs[0].Space != "" {
			p += " " + secs[0].Space + "."
		}
		return p
	}
	return secs[0].Heading
}

// mailMessage builds one message with a section for each delivery due for the person: what waits, with
// title, type, author and who caused it. The subject names the entry when the message is about one.
func (s *Service) mailMessage(ctx context.Context, c Connection, u users.User, ds []delivery) ([]byte, error) {
	secs := make([]section, 0, len(ds))
	for _, d := range ds {
		secs = append(secs, s.section(ctx, d))
	}
	subject := s.instance() + ": " + line(ds[0], "")
	switch {
	case len(ds) > 1:
		subject = fmt.Sprintf("%s: %d notices", s.instance(), len(ds))
	case secs[0].Rights != nil:
		subject = s.instance() + ": " + secs[0].Badge + " - " + secs[0].Heading
	case len(secs[0].Items) == 1 && !secs[0].Items[0].Gone:
		subject += " " + secs[0].Items[0].Title
	}
	text, html := s.mailBodies(secs, s.statusCard(ds))
	return buildMail(s.now(), s.instance(), c.From, u.Email, subject, text, html), nil
}

// buildMail is a message with a plain-text and an HTML part (the plain text alone when html is empty).
// Header values are cleaned of line breaks, so that nothing a person can write ends up as a header of its
// own.
func buildMail(now time.Time, instance, from, to, subject, text, html string) []byte {
	clean := func(v string) string {
		return strings.Join(strings.FieldsFunc(v, func(r rune) bool { return r == '\r' || r == '\n' }), " ")
	}
	var b bytes.Buffer
	domain := "localhost"
	if i := strings.LastIndex(from, "@"); i >= 0 {
		domain = strings.Trim(clean(from[i+1:]), "<> ")
	}
	boundary := "atrium-" + strings.ReplaceAll(uuid.NewString(), "-", "")
	fmt.Fprintf(&b, "From: %s\r\n", clean(from))
	fmt.Fprintf(&b, "To: %s\r\n", clean(to))
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", clean(subject)))
	fmt.Fprintf(&b, "Date: %s\r\n", now.Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Message-ID: <%s@%s>\r\n", uuid.NewString(), domain)
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Auto-Submitted: auto-generated\r\n")
	body := func(ctype, content string) {
		fmt.Fprintf(&b, "Content-Type: %s; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n", ctype)
		qp := quotedprintable.NewWriter(&b)
		_, _ = qp.Write([]byte(content))
		_ = qp.Close()
	}
	if html == "" {
		body("text/plain", text)
		return b.Bytes()
	}
	fmt.Fprintf(&b, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", boundary)
	fmt.Fprintf(&b, "--%s\r\n", boundary)
	body("text/plain", text)
	fmt.Fprintf(&b, "\r\n--%s\r\n", boundary)
	body("text/html", html)
	fmt.Fprintf(&b, "\r\n--%s--\r\n", boundary)
	return b.Bytes()
}
