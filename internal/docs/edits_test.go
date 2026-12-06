package docs

import (
	"errors"
	"strings"
	"testing"

	"github.com/behringer24/atrium-tablinum/internal/ingest"
)

func TestApplyEdits(t *testing.T) {
	const text = "Alpha one.\n\nBeta two.\n\nGamma three."
	ok := []struct {
		name  string
		edits []Edit
		want  string
	}{
		{"one replacement", []Edit{{"Beta two.", "Beta 2."}}, "Alpha one.\n\nBeta 2.\n\nGamma three."},
		{"delete", []Edit{{"\n\nGamma three.", ""}}, "Alpha one.\n\nBeta two."},
		{"in order: the second sees the first", []Edit{{"Beta two.", "Beta and more."}, {"and more", "with more"}},
			"Alpha one.\n\nBeta with more.\n\nGamma three."},
		{"an insertion anchored on a unique piece", []Edit{{"Alpha one.\n", "Alpha one.\n\nInserted.\n"}},
			"Alpha one.\n\nInserted.\n\nBeta two.\n\nGamma three."},
		{"umlauts and line breaks are matched exactly", []Edit{{"one.\n\nBeta", "eins.\n\nBetä"}}, "Alpha eins.\n\nBetä two.\n\nGamma three."},
	}
	for _, c := range ok {
		got, err := ApplyEdits(text, c.edits)
		if err != nil || got != c.want {
			t.Errorf("%s: got %q, %v; want %q", c.name, got, err, c.want)
		}
	}

	bad := []struct {
		name    string
		content string
		edits   []Edit
		want    []string
	}{
		{"not found", text, []Edit{{"Beta two.", "x"}, {"Delta", "y"}}, []string{"edit 2", "does not occur", "Nothing was saved"}},
		{"found only before an earlier edit", text, []Edit{{"Beta two.", "x"}, {"Beta two.", "y"}}, []string{"edit 2", "does not occur"}},
		{"twice", text, []Edit{{"a t", "x"}}, []string{"edit 1", "occurs 2 times", "surrounding text"}},
		{"overlapping", "aaa", []Edit{{"aa", "b"}}, []string{"occurs 2 times"}},
		{"empty old text", text, []Edit{{"", "x"}}, []string{"edit 1 has no old text"}},
		{"too many", text, make([]Edit, MaxEdits+1), []string{"at most 100 edits"}},
	}
	for _, c := range bad {
		got, err := ApplyEdits(c.content, c.edits)
		if !errors.Is(err, ingest.ErrInvalid) || got != "" {
			t.Errorf("%s: got %q, %v; want an invalid-input error", c.name, got, err)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: message lacks %q: %v", c.name, w, err)
			}
		}
	}
}

func TestOccurrences(t *testing.T) {
	for _, c := range []struct {
		s, sub string
		want   int
	}{{"abc", "b", 1}, {"abc", "x", 0}, {"abab", "ab", 2}, {"aaaa", "aa", 3}, {"", "a", 0}} {
		if got := occurrences(c.s, c.sub); got != c.want {
			t.Errorf("occurrences(%q, %q) = %d, want %d", c.s, c.sub, got, c.want)
		}
	}
}
