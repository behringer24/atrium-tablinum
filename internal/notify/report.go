package notify

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/behringer24/atrium-tablinum/internal/authz"
	"github.com/behringer24/atrium-tablinum/internal/quota"
	"github.com/behringer24/atrium-tablinum/internal/spaces"
	"github.com/behringer24/atrium-tablinum/internal/users"
)

// DailyReport is the kind of a delivery that carries the daily report. It is no event: nobody emits it, the
// delivery task makes it once a day for each person a report is due for.
const DailyReport Kind = "daily_report"

const (
	// reportWindow is the period a report covers, ending at its time of the day.
	reportWindow = 24 * time.Hour
	// storageWarn is the share of a limit from which a report warns about a space.
	storageWarn = 80
)

// errNothingToReport marks a report that has nothing in it for the person and is not to be sent.
var errNothingToReport = errors.New("nothing to report")

// QuotaReader is what the report reads to warn about spaces that are nearly full; the quota store satisfies it.
type QuotaReader interface {
	Resolve(ctx context.Context, sp spaces.Space) (quota.Resolved, error)
	Usage(ctx context.Context, space uuid.UUID) (quota.Usage, error)
}

// SetQuota hands over the store that is asked for the limits and the use of a space. Without it a report says
// nothing about storage.
func (s *Service) SetQuota(q QuotaReader) {
	s.mu.Lock()
	s.quota = q
	s.mu.Unlock()
}

// slotToday is the time of the day (UTC) a report is due, on the day of now.
func slotToday(now time.Time, at string) time.Time {
	now = now.UTC()
	var h, m int
	_, _ = fmt.Sscanf(at, "%d:%d", &h, &m)
	return time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, time.UTC)
}

// reports hands the report of today to the delivery task once its time has come, for every mail connection that
// has it switched on. The slot is claimed in the database, so that a report is made once a day also when several
// instances run, and a server that was down at the time makes it when it is back (the same day).
func (s *Service) reports(ctx context.Context) error {
	settings, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	now := s.now().UTC()
	for _, c := range s.inUse() {
		st := settings[c.Name]
		if c.Type != "smtp" || !st.ReportEnabled {
			continue
		}
		due := slotToday(now, st.ReportAt)
		if now.Before(due) {
			continue
		}
		tag, err := s.pool.Exec(ctx, `UPDATE notification_settings SET report_last = $2
			WHERE connection = $1 AND report_enabled AND (report_last IS NULL OR report_last < $2)`, c.Name, due)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			continue
		}
		if err := s.planReport(ctx, c, due); err != nil {
			return err
		}
	}
	return nil
}

// planReport makes a delivery for everybody a report can be for: the instance admins and everybody who is a
// curator or admin of a team space. What is in the report is worked out when it is sent, with the rights of that
// moment; a person whose role ended in between gets nothing.
func (s *Service) planReport(ctx context.Context, c Connection, due time.Time) error {
	all, err := s.users.List(ctx)
	if err != nil {
		return err
	}
	team, err := s.spaces.ListAllTeam(ctx)
	if err != nil {
		return err
	}
	ppl := &people{all: all, roles: map[uuid.UUID]authz.Roles{}}
	ids := make([]uuid.UUID, 0, len(all))
	for _, u := range all {
		ids = append(ids, u.ID)
	}
	choices, err := s.choicesOf(ctx, ids)
	if err != nil {
		return err
	}
	for _, u := range all {
		if !u.Active || u.IsService() || u.Email == "" || choices.off(u.ID, DailyReport, nil) {
			continue
		}
		roles, err := ppl.rolesOf(ctx, s, u)
		if err != nil {
			return err
		}
		if !u.InstanceAdmin && !reportsAny(roles, team) {
			continue
		}
		if _, err := s.pool.Exec(ctx, `INSERT INTO notification_deliveries (connection, kind, space_id, recipient_id, detail, send_after)
			VALUES ($1, $2, $3, $4, $5, now())`, c.Name, string(DailyReport), uuid.Nil, u.ID, due.Format(time.RFC3339)); err != nil {
			return err
		}
	}
	return nil
}

func reportsAny(roles authz.Roles, team []spaces.Space) bool {
	for _, sp := range team {
		if !sp.Archived && roles.Can(sp.ID, authz.Curator) {
			return true
		}
	}
	return false
}

// sendReportTo makes and sends the report of a delivery. It returns errNothingToReport when the report is empty
// and the connection is not set to send empty reports.
func (s *Service) sendReportTo(ctx context.Context, c Connection, to uuid.UUID, d delivery, sendEmpty bool) error {
	u, err := s.users.Get(ctx, to)
	if err != nil || !u.Active || u.IsService() || u.Email == "" {
		return &permanentError{"the recipient is no longer an active account"}
	}
	end, err := time.Parse(time.RFC3339, d.detail)
	if err != nil {
		return &permanentError{"the report has no valid time"}
	}
	msg, err := s.reportMail(ctx, c, u, end, sendEmpty)
	if err != nil {
		return err
	}
	return s.mail(ctx, c, u.Email, msg)
}

// SendReportNow sends the report of the last 24 hours to the user at once, also when it is empty. An instance admin
// uses it to see what the report looks like and to test a mail connection.
func (s *Service) SendReportNow(ctx context.Context, connection string, u users.User) error {
	c, ok := s.connection(connection)
	if !ok {
		return ErrUnknownConnection
	}
	if c.Type != "smtp" {
		return errors.New("the daily report goes by mail: choose an SMTP connection")
	}
	msg, err := s.reportMail(ctx, c, u, s.now().UTC(), true)
	if err != nil {
		return err
	}
	return s.mail(ctx, c, u.Email, msg)
}

func (s *Service) reportMail(ctx context.Context, c Connection, u users.User, end time.Time, sendEmpty bool) ([]byte, error) {
	secs, content, err := s.reportSections(ctx, u, end, sendEmpty)
	if err != nil {
		return nil, err
	}
	if len(secs) == 0 || (!content && !sendEmpty) {
		return nil, errNothingToReport
	}
	subject := s.opt.Instance + ": Daily report, " + end.Format("2 Jan 2006")
	if !content {
		subject += " (nothing to report)"
	}
	text, html := s.mailBodies(secs, nil, "Atrium")
	return buildMail(s.now(), s.opt.Instance, c.From, u.Email, subject, text, html), nil
}

// reportSections works out what the report holds for a person, with their rights now: the instance admins get
// the figures of the instance, the others one section for each team space they administer or curate. The
// figures are counts: no title, no text, no name of a person. content says whether there is anything in it.
func (s *Service) reportSections(ctx context.Context, u users.User, end time.Time, sendEmpty bool) (secs []section, content bool, err error) {
	roles, err := s.checker.EffectiveRoles(ctx, u)
	if err != nil {
		return nil, false, err
	}
	team, err := s.spaces.ListAllTeam(ctx)
	if err != nil {
		return nil, false, err
	}
	from := end.Add(-reportWindow)
	window := from.Format("2 Jan 15:04") + " to " + end.Format("2 Jan 15:04") + " UTC"
	var all []section
	if u.InstanceAdmin {
		sec, err := s.instanceSection(ctx, team, from, end)
		if err != nil {
			return nil, false, err
		}
		sec.Window = window
		all = append(all, sec)
	} else {
		for _, sp := range team {
			if sp.Archived || !roles.Can(sp.ID, authz.Curator) {
				continue
			}
			sec, err := s.spaceSection(ctx, sp, roles.Can(sp.ID, authz.Admin), from, end)
			if err != nil {
				return nil, false, err
			}
			sec.Window = window
			all = append(all, sec)
		}
	}
	for _, sec := range all {
		switch {
		case hasContent(sec.Report):
			content = true
			secs = append(secs, sec)
		case sendEmpty:
			sec.Note = "Nothing to report for this period."
			secs = append(secs, sec)
		}
	}
	return secs, content, nil
}

// ---- the figures ----------------------------------------------------------------------------

// counts returns how often each audit action happened in the window, in team spaces or instance-wide (space
// nil). Personal spaces are left out: what happens there is nobody else's business, not even as a number.
func (s *Service) counts(ctx context.Context, from, to time.Time, space *uuid.UUID) (map[string]int, error) {
	rows, err := s.pool.Query(ctx, `SELECT a.action, count(*) FROM audit_log a LEFT JOIN spaces sp ON sp.id = a.space_id
		WHERE a.ts >= $1 AND a.ts < $2 AND (sp.id IS NULL OR sp.type = 'team') AND ($3::uuid IS NULL OR a.space_id = $3)
		GROUP BY a.action`, from, to, space)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var action string
		var n int
		if err := rows.Scan(&action, &n); err != nil {
			return nil, err
		}
		out[action] = n
	}
	return out, rows.Err()
}

// waiting counts the drafts of entries and skills that wait for a review in team spaces, and how long the oldest
// has waited.
func (s *Service) waiting(ctx context.Context, space *uuid.UUID) (n int, oldest time.Duration, err error) {
	var a, b int
	var oa, ob float64
	if err = s.pool.QueryRow(ctx, `SELECT count(*), COALESCE(EXTRACT(EPOCH FROM now() - min(d.updated_at)), 0)
		FROM documents d JOIN spaces sp ON sp.id = d.space_id
		WHERE d.kind = 'knowledge' AND d.status = 'draft' AND sp.type = 'team' AND sp.status = 'active'
		  AND ($1::uuid IS NULL OR d.space_id = $1)`, space).Scan(&a, &oa); err != nil {
		return 0, 0, err
	}
	if err = s.pool.QueryRow(ctx, `SELECT count(*), COALESCE(EXTRACT(EPOCH FROM now() - min(v.created_at)), 0)
		FROM skill_versions v JOIN skills k ON k.id = v.skill_id JOIN spaces sp ON sp.id = k.space_id
		WHERE v.status = 'draft' AND sp.type = 'team' AND sp.status = 'active'
		  AND ($1::uuid IS NULL OR k.space_id = $1)`, space).Scan(&b, &ob); err != nil {
		return 0, 0, err
	}
	if ob > oa {
		oa = ob
	}
	return a + b, time.Duration(oa * float64(time.Second)), nil
}

// overdue counts the approved entries whose review date has passed.
func (s *Service) overdue(ctx context.Context, space *uuid.UUID) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM documents d JOIN spaces sp ON sp.id = d.space_id
		WHERE d.kind = 'knowledge' AND d.status = 'approved' AND d.review_due_at < now() AND sp.type = 'team' AND sp.status = 'active'
		  AND ($1::uuid IS NULL OR d.space_id = $1)`, space).Scan(&n)
	return n, err
}

func (s *Service) countBetween(ctx context.Context, sql string, from, to time.Time) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, sql, from, to).Scan(&n)
	return n, err
}

type tally struct {
	n     int
	label string
}

// list joins the counts that are not zero ("3 new, 1 archived"); it is empty when all are zero.
func list(ts ...tally) string {
	var out []string
	for _, t := range ts {
		if t.n > 0 {
			out = append(out, fmt.Sprintf("%d %s", t.n, t.label))
		}
	}
	return strings.Join(out, ", ")
}

func days(d time.Duration) string {
	switch {
	case d < time.Hour:
		return "less than an hour"
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

// rows adds a row when it has a value.
func addRow(rows []reportRow, label, value string, alert bool) []reportRow {
	if value == "" {
		return rows
	}
	return append(rows, reportRow{Label: label, Value: value, Alert: alert})
}

// activityRows are the figures of the changes in the window, for the instance or for one space.
func activityRows(rows []reportRow, c map[string]int) []reportRow {
	rows = addRow(rows, "Knowledge entries", list(tally{c["store"], "new"}, tally{c["update"], "changed"}, tally{c["archive"], "archived"}, tally{c["delete"], "deleted"}), false)
	rows = addRow(rows, "Skills", list(tally{c["skill_save"], "saved"}, tally{c["skill_publish"], "published"}, tally{c["skill_archive"], "archived"}, tally{c["skill_delete"], "deleted"}), false)
	return rows
}

func reviewRows(rows []reportRow, c map[string]int, waiting int, oldest time.Duration, overdue int) []reportRow {
	if waiting > 0 {
		rows = addRow(rows, "Waiting for review", fmt.Sprintf("%d %s, the oldest for %s", waiting, plural(waiting, "draft", "drafts"), days(oldest)), true)
	}
	rows = addRow(rows, "Decisions", list(tally{c["approve"] + c["skill_approve"], "approved"}, tally{c["reject"] + c["skill_reject"], "returned"}), false)
	if overdue > 0 {
		rows = addRow(rows, "Review date passed", fmt.Sprintf("%d %s", overdue, plural(overdue, "entry", "entries")), true)
	}
	return rows
}

// storageRows warns about the spaces that use more than storageWarn percent of a limit.
func (s *Service) storageRows(ctx context.Context, rows []reportRow, team []spaces.Space) []reportRow {
	s.mu.Lock()
	q := s.quota
	s.mu.Unlock()
	if q == nil {
		return rows
	}
	for _, sp := range team {
		if sp.Archived {
			continue
		}
		lim, err := q.Resolve(ctx, sp)
		if err != nil {
			continue
		}
		use, err := q.Usage(ctx, sp.ID)
		if err != nil {
			continue
		}
		var hit []string
		check := func(name string, used, limit int64) {
			if limit > 0 && used*100/limit >= storageWarn {
				hit = append(hit, fmt.Sprintf("%s %d %%", name, used*100/limit))
			}
		}
		check("entries", int64(use.Documents), int64(lim.Documents))
		check("text", use.Bytes, lim.Bytes)
		check("skills", int64(use.Skills), int64(lim.Skills))
		check("skill files", use.SkillBytes, lim.SkillBytes)
		if len(hit) > 0 {
			rows = addRow(rows, "Space nearly full", sp.Name+": "+strings.Join(hit, ", "), true)
		}
	}
	return rows
}

// hasContent says whether a report has a figure that is a reason to send it. Rows that are only for information
// (the state of the server) are not.
func hasContent(rows []reportRow) bool {
	for _, r := range rows {
		if !r.Head && !r.Context {
			return true
		}
	}
	return false
}

func (s *Service) instanceSection(ctx context.Context, team []spaces.Space, from, to time.Time) (section, error) {
	c, err := s.counts(ctx, from, to, nil)
	if err != nil {
		return section{}, err
	}
	n, oldest, err := s.waiting(ctx, nil)
	if err != nil {
		return section{}, err
	}
	over, err := s.overdue(ctx, nil)
	if err != nil {
		return section{}, err
	}
	var rows []reportRow
	rows = activityRows(rows, c)
	rows = reviewRows(rows, c, n, oldest, over)
	newUsers, err := s.countBetween(ctx, `SELECT count(*) FROM users WHERE kind = 'person' AND created_at >= $1 AND created_at < $2`, from, to)
	if err != nil {
		return section{}, err
	}
	rows = addRow(rows, "New accounts", numberIf(newUsers), false)
	roleChanges := c["space_add_member"] + c["space_remove_member"] + c["admin_grant_instance_admin"] + c["admin_revoke_instance_admin"]
	rows = addRow(rows, "Roles changed", numberIf(roleChanges), false)
	rows = addRow(rows, "Spaces", list(tally{c["admin_create_space"], "created"}, tally{c["admin_archive_space"], "archived"}, tally{c["admin_delete_space"], "deleted"}), false)
	var failing []string
	for _, r := range s.statusSnapshot() {
		if !r.OK {
			failing = append(failing, r.Name)
		}
	}
	rows = addRow(rows, "Failing health checks", strings.Join(failing, ", "), true)
	changes, err := s.countBetween(ctx, `SELECT count(*) FROM notification_events WHERE kind = 'health_changed' AND created_at >= $1 AND created_at < $2`, from, to)
	if err != nil {
		return section{}, err
	}
	rows = addRow(rows, "Health changes", numberIf(changes), false)
	failed, err := s.countBetween(ctx, `SELECT count(*) FROM notification_deliveries WHERE status = 'failed' AND created_at >= $1 AND created_at < $2`, from, to)
	if err != nil {
		return section{}, err
	}
	rows = addRow(rows, "Notices given up", numberIf(failed), true)
	rows = s.storageRows(ctx, rows, team)
	rows = append(rows, s.systemRows(ctx, to)...)
	lk := lookOf(DailyReport, "")
	return section{Badge: lk.Badge, Accent: lk.Accent, Heading: "Instance", Report: rows, Prompt: "Which drafts are waiting for review, and how is the system?",
		Reason: "You get this report because you are an instance admin."}, nil
}

func numberIf(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprint(n)
}

// spaceSection is the report on one team space. An admin sees what happened in it; a curator only what concerns the review.
func (s *Service) spaceSection(ctx context.Context, sp spaces.Space, admin bool, from, to time.Time) (section, error) {
	id := sp.ID
	c, err := s.counts(ctx, from, to, &id)
	if err != nil {
		return section{}, err
	}
	n, oldest, err := s.waiting(ctx, &id)
	if err != nil {
		return section{}, err
	}
	over, err := s.overdue(ctx, &id)
	if err != nil {
		return section{}, err
	}
	var rows []reportRow
	if admin {
		rows = activityRows(rows, c)
	}
	rows = reviewRows(rows, c, n, oldest, over)
	reason := "You get this report because you review drafts in this space."
	if admin {
		rows = addRow(rows, "Members changed", numberIf(c["space_add_member"]+c["space_remove_member"]), false)
		rows = s.storageRows(ctx, rows, []spaces.Space{sp})
		reason = "You get this report because you administer this space."
	}
	lk := lookOf(DailyReport, sp.Name)
	return section{Badge: lk.Badge, Accent: lk.Accent, Heading: sp.Name, Report: rows,
		Prompt: "Which drafts are waiting for review in " + sp.Name + "?", Reason: reason}, nil
}
