package notify

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMailPreview writes sample mails as HTML files into the folder named by ATRIUM_MAIL_PREVIEW, to look at
// them in a browser while the template is worked on. It checks the template renders without a database.
func TestMailPreview(t *testing.T) {
	s := &Service{opt: Options{Instance: "Atrium Behringer"}, now: func() time.Time { return time.Date(2026, 11, 28, 16, 0, 0, 0, time.UTC) }}
	at := time.Date(2026, 11, 28, 13, 59, 2, 0, time.UTC)
	waiting := section{Badge: "Review needed", Accent: "#b7791f", Heading: "3 drafts wait for review.", Space: "Test Bereich",
		Prompt: "Which drafts are waiting for review in Test Bereich?", Reason: "You are told because you can review drafts in this space.",
		Items: []mailItem{
			{item: item{Title: "Arbeitsplatzbeleuchtung", Type: "Documentation", Author: "Andreas Behringer (sk.behringer@gmail.com)", Actor: "x", When: at}, Age: "2 h ago", Date: "28 Nov 2026, 13:59 UTC"},
			{item: item{Title: "Musterinventar <script>alert(1)</script>", Type: "Skill", Author: "Anna Example (anna@example.org)", When: at}, Age: "2 h ago", Date: "28 Nov 2026, 13:59 UTC"},
			{item: item{Title: "Besprechungsraum Lüftung", Type: "Rule", Author: "Anna Example (anna@example.org)", When: at}, Age: "2 h ago", Date: "28 Nov 2026, 13:59 UTC"},
		}}
	returned := section{Badge: "Returned for revision", Accent: "#c2410c", Heading: "1 of your drafts was returned to you with a note.", Space: "Test Bereich",
		Prompt: "What happened to my drafts?", Reason: "You are told because you wrote the draft.",
		Items: []mailItem{{item: item{Title: "Dokumentenablage", Type: "Documentation", Author: "Anna Example (anna@example.org)", Note: "Please add the source of the figures and split the second paragraph.", When: at},
			ActorLabel: "Returned by", ActorName: "Andreas Behringer (andreas@example.org)", Age: "just now", Date: "28 Nov 2026, 13:59 UTC"}}}
	health := section{Badge: "System health", Accent: "#c62828", Heading: "The health check embedder is failing. Ask your assistant for the system health.",
		Prompt: "Show me the system health.", Reason: "You are told because you are an instance admin."}
	card := &statusCard{OK: 5, Total: 6, Percent: 83, Failing: true, Rows: []CheckResult{
		{Name: "database", OK: true}, {Name: "embedder", OK: false, Detail: "dial tcp 10.0.0.5:8080: connect: connection refused"},
		{Name: "embeddings", OK: true, Detail: "all 729 sections embedded with BAAI/bge-m3"}, {Name: "edition", OK: true, Detail: "pro edition, licence valid"},
		{Name: "notifications", OK: true, Detail: "1 of 1 connections on, 0 notices waiting"}, {Name: "tls_certificate", OK: true}}}
	rights := func(kind Kind, detail string, space string, items ...item) section {
		lk := lookOf(kind, space)
		sec := section{Badge: lk.Badge, Accent: lk.Accent, Space: space, Prompt: lk.Prompt, Reason: lk.Reason}
		for _, it := range items {
			it.When = at
			mi := mailItem{item: it, Age: "just now", Date: "28 Nov 2026, 13:59 UTC", ActorLabel: lk.Actor, ActorName: it.Actor}
			sec.Items = append(sec.Items, mi)
		}
		sec.applyRights(delivery{kind: kind, detail: detail, count: len(items)}, space)
		return sec
	}
	by := "Andreas Behringer (andreas@example.org)"
	changed := rights(MemberChanged, "changed reader admin", "Operations", item{Actor: by, Self: true})
	added := rights(MemberChanged, "added author", "Operations", item{Actor: by, Self: true})
	removed := rights(MemberChanged, "removed curator", "Operations", item{Actor: by, Self: true})
	grantedSelf := rights(InstanceAdminChanged, "granted", "", item{Actor: by, Person: "Anna Example (anna@example.org)", Self: true})
	grantedOther := rights(InstanceAdminChanged, "granted", "", item{Actor: by, Person: "Anna Example (anna@example.org)"})
	revokedOther := rights(InstanceAdminChanged, "revoked", "", item{Actor: by, Person: "Ben Beispiel (ben@example.org)"})
	lkr := lookOf(DailyReport, "")
	win := "27 Nov 07:00 to 28 Nov 07:00 UTC"
	instance := section{Badge: lkr.Badge, Accent: lkr.Accent, Heading: "Instance", Window: win, Prompt: "Which drafts are waiting for review, and how is the system?",
		Reason: "You get this report because you are an instance admin.", Report: []reportRow{
			{Label: "Knowledge entries", Value: "6 new, 2 changed, 1 archived", Alert: false}, {Label: "Skills", Value: "1 saved, 1 published", Alert: false},
			{Label: "Waiting for review", Value: "3 drafts, the oldest for 2 days", Alert: true}, {Label: "Decisions", Value: "4 approved, 1 returned", Alert: false},
			{Label: "Review date passed", Value: "5 entries", Alert: true}, {Label: "New accounts", Value: "2", Alert: false}, {Label: "Roles changed", Value: "3", Alert: false},
			{Label: "Failing health checks", Value: "embedder", Alert: true}, {Label: "Space nearly full", Value: "Operations: text 86 %", Alert: true},
			{Label: "System", Head: true}, {Label: "Indexing", Value: "632 of 732 sections embedded (86 %), 100 new waiting", Context: true},
			{Label: "Background tasks, last run", Lines: []string{"audit_retention: 28 Nov 03:12 UTC", "index_pending: 28 Nov 21:44 UTC", "notifications: 28 Nov 21:44 UTC, failed: smtp: connection refused"}, Context: true, Alert: true},
			{Label: "Licence", Value: "Pro edition, licensed to Example GmbH. The term ends on 10 Dec 2026 (in 12 days).", Alert: true}}}
	spaceRep := section{Badge: lkr.Badge, Accent: lkr.Accent, Heading: "Operations", Window: win, Prompt: "Which drafts are waiting for review in Operations?",
		Reason: "You get this report because you review drafts in this space.", Report: []reportRow{
			{Label: "Waiting for review", Value: "1 draft, the oldest for 5 h", Alert: true}, {Label: "Decisions", Value: "2 approved", Alert: false}}}
	quiet := section{Badge: lkr.Badge, Accent: lkr.Accent, Heading: "Personal", Window: win, Note: "Nothing to report for this period.",
		Reason: "You get this report because you administer this space."}
	cases := map[string]struct {
		secs []section
		card *statusCard
	}{
		"waiting":         {[]section{waiting}, nil},
		"returned":        {[]section{returned}, nil},
		"health":          {[]section{health}, card},
		"combined":        {[]section{waiting, returned}, nil},
		"report-instance": {[]section{instance}, nil},
		"report-spaces":   {[]section{spaceRep, quiet}, nil},
		"role-changed":    {[]section{changed}, nil},
		"role-added":      {[]section{added}, nil},
		"role-removed":    {[]section{removed}, nil},
		"admin-self":      {[]section{grantedSelf}, nil},
		"admin-granted":   {[]section{grantedOther}, nil},
		"admin-revoked":   {[]section{revokedOther}, nil},
	}
	dir := os.Getenv("ATRIUM_MAIL_PREVIEW")
	for name, c := range cases {
		text, html := s.mailBodies(c.secs, c.card, "Atrium")
		if html == "" || !strings.Contains(html, c.secs[0].Heading) {
			t.Errorf("%s: the HTML part is missing or lacks the heading", name)
		}
		if strings.Contains(html, "<script>") || strings.Contains(html, "ZgotmplZ") {
			t.Errorf("%s: a title is not escaped or a colour was refused: %s", name, html)
		}
		if dir != "" {
			_ = os.WriteFile(filepath.Join(dir, name+".html"), []byte(html), 0o644)
			_ = os.WriteFile(filepath.Join(dir, name+".txt"), []byte(text), 0o644)
		}
	}
}
