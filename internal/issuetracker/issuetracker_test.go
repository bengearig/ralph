package issuetracker

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
)

type stubTracker struct{ cfg *config.Config }

func (stubTracker) Name() string                             { return "stub" }
func (stubTracker) ParseRef(string) (Ref, error)             { return Ref{}, nil }
func (stubTracker) Read(context.Context, Ref) (Issue, error) { return Issue{}, nil }
func (stubTracker) UpsertStatusComment(context.Context, Ref, string, string) error {
	return nil
}
func (stubTracker) Close(context.Context, Ref) error { return nil }

func cfgFor(provider string) *config.Config {
	return &config.Config{IssueTracker: config.IssueTrackerConfig{Provider: provider}}
}

func TestTextAndHash(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		issue Issue
		want  string
	}{
		{"title blank line body", Issue{Title: "T", Body: "B"}, "T\n\nB"},
		{"trimmed", Issue{Title: "  T", Body: "B \n\n"}, "T\n\nB"},
		{"empty body gives the title", Issue{Title: "T"}, "T"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := Text(tt.issue); got != tt.want {
				t.Errorf("Text = %q, want %q", got, tt.want)
			}
		})
	}

	const golden = "c467a8e4991deeb4a45eda82181eeb4bf23107e7798dd197cb5432cf9df3f268"
	h := Hash("T\n\nB")
	if h != golden || h != Hash("T\n\nB") {
		t.Errorf("Hash = %q, want %q", h, golden)
	}
	if h == Hash("T\n\nB2") {
		t.Error("a changed body did not change the hash")
	}
}

func TestRefString(t *testing.T) {
	t.Parallel()
	got := Ref{Provider: "github", Namespace: "octo", Repository: "repo", Number: 42}.String()
	if got != "octo/repo#42" {
		t.Errorf("String = %q", got)
	}
}

func TestNewReturnsNilForNone(t *testing.T) {
	t.Parallel()
	g := newRegistry()
	tr, err := g.open(cfgFor(config.IssueTrackerNone), nil)
	if tr != nil || err != nil {
		t.Errorf("got %v, %v; want nil, nil", tr, err)
	}
}

func TestNewUnknownProviderListsRegistered(t *testing.T) {
	t.Parallel()
	g := newRegistry()
	g.register("b-test", func(*config.Config, func(string) (string, bool)) (Tracker, error) { return stubTracker{}, nil })
	g.register("a-test", func(*config.Config, func(string) (string, bool)) (Tracker, error) { return stubTracker{}, nil })
	_, err := g.open(cfgFor("nope"), nil)
	if err == nil || !strings.Contains(err.Error(), `"nope"`) || !strings.Contains(err.Error(), "a-test, b-test") {
		t.Errorf("err = %v, want one naming nope and listing a-test, b-test", err)
	}
	if got := strings.Join(g.names(), ","); got != "a-test,b-test" {
		t.Errorf("names = %s", got)
	}
}

func TestNewPassesConfigAndEnv(t *testing.T) {
	t.Parallel()
	g := newRegistry()
	var gotCfg *config.Config
	var gotVal string
	g.register("passes", func(cfg *config.Config, env func(string) (string, bool)) (Tracker, error) {
		gotCfg = cfg
		gotVal, _ = env("TOKEN")
		return stubTracker{cfg: cfg}, nil
	})
	cfg := cfgFor("passes")
	tr, err := g.open(cfg, func(name string) (string, bool) { return "v-" + name, true })
	if err != nil {
		t.Fatal(err)
	}
	if tr == nil || gotCfg != cfg || gotVal != "v-TOKEN" {
		t.Errorf("tracker %v, cfg match %v, env value %q", tr, gotCfg == cfg, gotVal)
	}
}

func TestRegisterDuplicatePanics(t *testing.T) {
	t.Parallel()
	g := newRegistry()
	f := func(*config.Config, func(string) (string, bool)) (Tracker, error) { return stubTracker{}, nil }
	g.register("dup", f)
	defer func() {
		if recover() == nil {
			t.Error("expected a panic")
		}
	}()
	g.register("dup", f)
}

func TestRequireNamesSettingForNone(t *testing.T) {
	t.Parallel()
	_, err := Require(cfgFor(config.IssueTrackerNone), nil)
	if !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("err = %v, want one wrapping domain.ErrInvalid", err)
	}
	for _, want := range []string{"issue_tracker.provider", "github"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want it to mention %q", err, want)
		}
	}
}
