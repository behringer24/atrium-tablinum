package edition

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

func TestCommunityDefault(t *testing.T) {
	r, err := Start(context.Background(), Env{})
	if err != nil {
		t.Fatal(err)
	}
	if r.Name() != Community || r.MaxUsers() != CommunityMaxUsers || CommunityMaxUsers != 8 {
		t.Errorf("community: %q, %d", r.Name(), r.MaxUsers())
	}
}

// A "license" section does not stop the start: it is ignored, and the log says so.
func TestCommunityIgnoresLicenseSection(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	r, err := Start(context.Background(), Env{HasSection: true, Log: log})
	if err != nil || r.Name() != Community || r.MaxUsers() != CommunityMaxUsers {
		t.Fatalf("a license section must be ignored: %v %v", r, err)
	}
	if out := buf.String(); !strings.Contains(out, "level=WARN") || !strings.Contains(out, "license") || !strings.Contains(out, "ignored") {
		t.Errorf("the log must say that the section is ignored, got %q", out)
	}
	buf.Reset()
	if _, err := Start(context.Background(), Env{Log: log}); err != nil || buf.Len() != 0 {
		t.Errorf("without a section nothing is logged: %v %q", err, buf.String())
	}
}

func TestRegisterReplacesDefault(t *testing.T) {
	old := start
	defer func() { start = old }()
	Register(func(context.Context, Env) (Running, error) { return fake{}, nil })
	r, err := Start(context.Background(), Env{HasSection: true})
	if err != nil || r.Name() != "pro" || r.MaxUsers() != 50 {
		t.Errorf("registered edition not used: %v %v", r, err)
	}
}

type fake struct{}

func (fake) Name() string  { return "pro" }
func (fake) MaxUsers() int { return 50 }

func TestNoCommandsByDefault(t *testing.T) {
	if len(CommandNames()) != 0 || LookupCommand("token") != nil {
		t.Errorf("the community edition has commands: %v", CommandNames())
	}
	RegisterCommand("probe", func(context.Context, CommandEnv) int { return 7 })
	t.Cleanup(func() { delete(commands, "probe") })
	RegisterStandaloneCommand("client", func(context.Context, CommandEnv) int { return 3 })
	t.Cleanup(func() { delete(commands, "client"); delete(standalone, "client") })
	if !IsStandalone("client") || IsStandalone("probe") {
		t.Error("standalone flag wrong")
	}
	if c := LookupCommand("probe"); c == nil || c(context.Background(), CommandEnv{}) != 7 {
		t.Error("a registered command is not found")
	}
	if names := CommandNames(); len(names) != 2 || names[0] != "client" || names[1] != "probe" {
		t.Errorf("names: %v", names)
	}
}

type checking struct{ fake }

func (checking) HealthChecks() []HealthCheck {
	return []HealthCheck{{Name: "probe", Check: func(context.Context) (string, error) { return "fine", nil }}}
}

func TestHealthChecks(t *testing.T) {
	if c := HealthChecks(community{}); len(c) != 0 {
		t.Errorf("the community edition adds checks: %v", c)
	}
	c := HealthChecks(checking{})
	if len(c) != 1 || c[0].Name != "probe" {
		t.Fatalf("checks of the edition: %v", c)
	}
	if d, err := c[0].Check(context.Background()); d != "fine" || err != nil {
		t.Errorf("check: %q %v", d, err)
	}
}
