package notify

import (
	"fmt"
	"html/template"
	"strings"
)

// statusCard is the state of every check, shown in a mail about a health change: how many are ok as a
// bar, and each check with its state and detail.
type statusCard struct {
	OK, Total int
	Percent   int
	Failing   bool
	Rows      []CheckResult
}

func (s *Service) statusCard(ds []delivery) *statusCard {
	for _, d := range ds {
		if d.kind != HealthChanged {
			continue
		}
		rows := s.statusSnapshot()
		if len(rows) == 0 {
			return nil
		}
		c := &statusCard{Total: len(rows), Rows: rows}
		for _, r := range rows {
			if r.OK {
				c.OK++
			}
		}
		c.Percent = c.OK * 100 / c.Total
		c.Failing = c.OK < c.Total
		return c
	}
	return nil
}

func (c *statusCard) text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "\r\nSystem status: %d of %d checks ok\r\n", c.OK, c.Total)
	for _, r := range c.Rows {
		state := "ok     "
		if !r.OK {
			state = "FAILING"
		}
		b.WriteString("  " + state + " " + r.Name)
		if r.Detail != "" {
			b.WriteString(": " + r.Detail)
		}
		b.WriteString("\r\n")
	}
	return b.String()
}

// htmlMail is the HTML part. It is made for mail programs: tables, inline styles, no scripts, no images
// that could be blocked, light colours, and a layout that holds from a phone to a desktop. The colours are
// those of Atrium (navy and amber). Everything a person wrote is escaped by the template.
var htmlMail = template.Must(template.New("mail").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="color-scheme" content="light"><title>{{.Instance}}</title></head>
<body style="margin:0;padding:0;background:#eef1f5;">
<div style="display:none;max-height:0;overflow:hidden;opacity:0;color:#eef1f5;">{{.Preheader}}</div>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="background:#eef1f5;"><tr><td align="center" style="padding:28px 12px;">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="max-width:600px;font-family:'Segoe UI',Helvetica,Arial,sans-serif;color:#1c1c1c;">
<tr><td style="background:#1b3358;border-radius:10px 10px 0 0;padding:18px 24px;">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0"><tr>
<td style="font-size:22px;font-weight:700;color:#f4f6fa;letter-spacing:.2px;"><span style="color:#f2b441;">&#9679;</span>&nbsp; {{.Product}}</td>
<td align="right" style="font-size:13px;color:#c8d2e4;">{{.Instance}}</td></tr></table></td></tr>
<tr><td style="background:#ffffff;border-radius:0 0 10px 10px;border:1px solid #dde2ea;border-top:0;">
{{range $i, $sec := .Sections}}{{if $i}}<div style="border-top:1px solid #e6e9ef;margin:0 24px;"></div>{{end}}
<table role="presentation" width="100%" cellpadding="0" cellspacing="0">{{if .Rights}}<tr><td style="background:{{.Accent}};padding:22px 24px 20px 24px;">
<div style="font-size:11px;font-weight:700;letter-spacing:1.4px;text-transform:uppercase;color:#ffffff;">{{.Badge}}&nbsp; &middot; &nbsp;about access, not about content</div>
<div style="font-size:23px;line-height:1.3;font-weight:700;color:#ffffff;margin-top:9px;">{{.Heading}}</div>
{{if .Space}}<div style="font-size:14px;color:#ffffff;margin-top:6px;">Space &middot; <b>{{.Space}}</b></div>{{end}}
</td></tr>
{{with .Rights}}{{if or .From .To}}<tr><td style="padding:20px 24px 0 24px;">
{{if .From}}<span style="display:inline-block;border:1px solid #c9ced8;color:#5b6472;border-radius:6px;padding:5px 12px;font-size:14px;font-weight:600;">{{.From}}</span>{{end}}{{if and .From .To}}<span style="font-size:18px;color:#5b6472;">&nbsp;&rarr;&nbsp;</span>{{end}}{{if .To}}<span style="display:inline-block;background:{{$sec.Accent}};color:#ffffff;border-radius:6px;padding:5px 12px;font-size:14px;font-weight:700;">{{.To}}</span>{{end}}
</td></tr>{{end}}
<tr><td style="padding:12px 24px 4px 24px;font-size:14px;line-height:1.5;color:#1c1c1c;">{{.Meaning}}</td></tr>{{end}}
{{else}}<tr><td style="padding:24px 24px 8px 24px;">
<span style="display:inline-block;background:{{.Accent}};color:#ffffff;border-radius:999px;padding:3px 11px;font-size:11px;font-weight:700;letter-spacing:.6px;text-transform:uppercase;">{{.Badge}}</span>
<div style="font-size:21px;line-height:1.3;font-weight:600;color:#1b3358;margin-top:10px;">{{.Heading}}</div>
{{if .Space}}<div style="font-size:14px;color:#5b6472;margin-top:4px;">Space &middot; <b style="color:#1c1c1c;">{{.Space}}</b></div>{{end}}
{{if .Window}}<div style="font-size:13px;color:#5b6472;margin-top:4px;">{{.Window}}</div>{{end}}
</td></tr>{{end}}
{{if .Report}}<tr><td style="padding:8px 24px 0 24px;">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="border-top:1px solid #eef0f3;">
{{range .Report}}{{if .Head}}<tr><td colspan="2" style="padding:18px 0 6px 0;font-size:11px;font-weight:700;letter-spacing:.6px;text-transform:uppercase;color:#7a8494;border-bottom:1px solid #eef0f3;">{{.Label}}</td></tr>
{{else}}<tr><td style="padding:10px 0;font-size:14px;color:#5b6472;border-bottom:1px solid #eef0f3;width:42%;" valign="top">{{.Label}}</td>
<td style="padding:10px 0;font-size:14px;font-weight:600;border-bottom:1px solid #eef0f3;color:{{if .Alert}}#b7791f{{else}}#1c1c1c{{end}};" valign="top">{{.Value}}{{range .Lines}}<div style="font-weight:400;font-size:13px;line-height:1.5;">{{.}}</div>{{end}}</td></tr>
{{end}}{{end}}</table></td></tr>{{end}}
{{if .Note}}<tr><td style="padding:12px 24px 0 24px;font-size:14px;color:#5b6472;">{{.Note}}</td></tr>{{end}}
{{range .Items}}<tr><td style="padding:8px 24px 0 24px;">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="background:#f6f7f9;border-left:4px solid {{$sec.Accent}};border-radius:6px;"><tr><td style="padding:12px 14px;">
{{if .Title}}<div style="font-size:16px;line-height:1.35;font-weight:600;color:#1c1c1c;">{{.Title}}</div>{{end}}
<table role="presentation" cellpadding="0" cellspacing="0" style="{{if .Title}}margin-top:8px;{{end}}font-size:13px;line-height:1.5;">
{{if and .Person (not .Self)}}<tr><td style="color:#7a8494;padding-right:12px;">Person</td><td style="color:#1c1c1c;"><b>{{.Person}}</b></td></tr>{{end}}
{{if .Type}}<tr><td style="color:#7a8494;padding-right:12px;">Type</td><td style="color:#1c1c1c;">{{.Type}}</td></tr>{{end}}
{{if .Author}}<tr><td style="color:#7a8494;padding-right:12px;">Author</td><td style="color:#1c1c1c;">{{.Author}}</td></tr>{{end}}
{{if .ActorName}}<tr><td style="color:#7a8494;padding-right:12px;">{{.ActorLabel}}</td><td style="color:#1c1c1c;">{{.ActorName}}</td></tr>{{end}}
{{if .Date}}<tr><td style="color:#7a8494;padding-right:12px;">When</td><td style="color:#1c1c1c;">{{.Date}}{{if .Age}} <span style="color:#7a8494;">&middot; {{.Age}}</span>{{end}}</td></tr>{{end}}
</table>
{{if .Note}}<div style="margin-top:10px;padding:8px 10px;background:#ffffff;border:1px solid #e1e5ec;border-radius:6px;font-size:13px;line-height:1.5;color:#1c1c1c;"><span style="color:#7a8494;">Note</span><br>{{.Note}}</div>{{end}}
</td></tr></table></td></tr>{{end}}
{{if .More}}<tr><td style="padding:10px 24px 0 24px;font-size:13px;color:#5b6472;">and {{.More}} more</td></tr>{{end}}
{{with .Rights}}{{if .Warn}}<tr><td style="padding:14px 24px 0 24px;"><table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="border:1px dashed #c9ced8;border-radius:8px;"><tr><td style="padding:10px 14px;font-size:13px;line-height:1.5;color:#5b6472;">{{.Warn}}</td></tr></table></td></tr>{{end}}{{end}}
{{if .Prompt}}<tr><td style="padding:16px 24px 24px 24px;">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="background:#fff8e6;border:1px solid #f1dc9f;border-radius:8px;"><tr><td style="padding:11px 14px;font-size:13px;color:#5b6472;">Ask your assistant<div style="font-size:15px;color:#1b3358;font-weight:600;margin-top:3px;">&ldquo;{{.Prompt}}&rdquo;</div></td></tr></table>
</td></tr>{{else}}<tr><td style="padding-bottom:16px;"></td></tr>{{end}}
</table>{{end}}
{{with .Status}}<div style="border-top:1px solid #e6e9ef;margin:0 24px;"></div>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0"><tr><td style="padding:20px 24px 24px 24px;">
<div style="border:1px solid #dde2ea;border-radius:10px;padding:16px 18px;">
<div style="font-size:12px;font-weight:700;letter-spacing:.6px;text-transform:uppercase;color:#7a8494;">System status</div>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="margin-top:8px;"><tr>
<td style="font-size:30px;font-weight:700;color:{{if .Failing}}#c62828{{else}}#2e7d32{{end}};">{{.Percent}}&nbsp;%</td>
<td align="right" valign="bottom" style="font-size:13px;color:#5b6472;">{{.OK}} of {{.Total}} checks ok</td></tr></table>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="margin-top:8px;"><tr>
{{if .Percent}}<td width="{{.Percent}}%" style="height:6px;line-height:6px;font-size:0;background:{{if .Failing}}#c62828{{else}}#2e7d32{{end}};border-radius:3px;">&nbsp;</td>{{end}}
<td style="height:6px;line-height:6px;font-size:0;background:#e3e6ea;border-radius:3px;">&nbsp;</td></tr></table>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="margin-top:12px;">
{{range .Rows}}<tr><td style="padding:8px 0;font-size:14px;border-top:1px solid #eef0f3;"><span style="color:{{if .OK}}#2e7d32{{else}}#c62828{{end}};">&#9679;</span>&nbsp; {{.Name}}{{if .Detail}}<div style="font-size:12px;line-height:1.4;color:#5b6472;margin-left:18px;">{{.Detail}}</div>{{end}}</td>
<td align="right" valign="top" style="padding:8px 0;font-size:13px;font-weight:700;color:{{if .OK}}#2e7d32{{else}}#c62828{{end}};border-top:1px solid #eef0f3;">{{if .OK}}ok{{else}}failing{{end}}</td></tr>
{{end}}</table>
</div></td></tr></table>{{end}}
</td></tr>
<tr><td style="padding:16px 8px 0 8px;font-size:12px;line-height:1.6;color:#7a8494;text-align:center;">
{{range .Reasons}}{{.}}<br>{{end}}{{.Instance}} &middot; {{.Product}} Tablinum</td></tr>
</table></td></tr></table></body></html>
`))

// reportRow is one line of a daily report: what it is about and its figure. An alert is something that needs a
// look (a draft that waits, a failing check); the rest is for information.
type reportRow struct {
	Label string
	Value string
	Alert bool
	// Lines are several lines under one label, in place of Value.
	Lines []string
	// Head is a heading between rows, not a figure.
	Head bool
	// Context marks a row that is only there for information: a report that holds nothing else is not sent.
	Context bool
}
