package notify

import (
	"strings"
	"testing"
	"time"
)

// The header of a mail carries the short name, the footer the product name, and a short name that an instance
// admin changes later is the one used.
func TestMailNames(t *testing.T) {
	s := &Service{opt: Options{Instance: "From config", Product: "Atrium Tablinum"}, now: time.Now}
	secs := []section{{Badge: "DRAFT", Heading: "A draft waits"}}

	text, html := s.mailBodies(secs, nil)
	if !strings.Contains(html, "&nbsp; From config</td>") || strings.Contains(html, "&nbsp; Atrium Tablinum</td>") {
		t.Errorf("the header does not carry the short name: %s", html)
	}
	if !strings.Contains(html, "\nAtrium Tablinum</td></tr>") {
		t.Errorf("the footer does not carry the product name: %s", html)
	}
	if !strings.Contains(text, "\r\n--\r\nAtrium Tablinum\r\n") {
		t.Errorf("the text footer does not carry the product name: %q", text)
	}

	live := "Atrium Behringer"
	s.SetInstanceName(func() string { return live })
	if _, html = s.mailBodies(secs, nil); !strings.Contains(html, "&nbsp; Atrium Behringer</td>") {
		t.Errorf("the live short name is not used: %s", html)
	}
	live = ""
	if got := s.instance(); got != "From config" {
		t.Errorf("an empty live name must fall back to the configured one, got %q", got)
	}
	if got := (&Service{}).productName(); got != "Atrium Tablinum" {
		t.Errorf("default product name = %q", got)
	}
}
