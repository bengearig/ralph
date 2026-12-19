package pr

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bengearig/ralph/internal/config"
)

type fakeProvider struct{ c Coordinates }

func (fakeProvider) Name() string    { return "fake" }
func (fakeProvider) Validate() error { return nil }
func (fakeProvider) Create(context.Context, Request) (PullRequest, error) {
	return PullRequest{}, nil
}
func (fakeProvider) FindOpen(context.Context, string, string) (PullRequest, bool, error) {
	return PullRequest{}, false, nil
}

func fakeRegistration(c Coordinates) Registration {
	return Registration{
		Locate: func(*config.Config, string) (Coordinates, error) { return c, nil },
		New:    func(_ *config.Config, c Coordinates) Provider { return fakeProvider{c: c} },
		Link: func(ns, repo string, n int) string {
			return "https://example.test/" + ns + "/" + repo + "/" + string(rune('0'+n))
		},
	}
}

func cfgFor(provider string) *config.Config {
	return &config.Config{PR: config.PRConfig{Provider: provider}}
}

func mustPanic(t *testing.T, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Error("expected a panic")
		}
	}()
	f()
}

func TestRegistry(t *testing.T) {
	t.Parallel()
	Register("registry-b", fakeRegistration(Coordinates{Namespace: "ns", Repository: "repo"}))
	Register("registry-a", fakeRegistration(Coordinates{}))

	t.Run("open returns the provider with located coordinates", func(t *testing.T) {
		t.Parallel()
		p, err := Open(cfgFor("registry-b"), "https://example.test/ns/repo")
		if err != nil {
			t.Fatal(err)
		}
		if got := p.(fakeProvider).c; got != (Coordinates{Namespace: "ns", Repository: "repo"}) {
			t.Errorf("coordinates = %+v", got)
		}
	})

	t.Run("empty provider lists the registered names", func(t *testing.T) {
		t.Parallel()
		_, err := Open(cfgFor(""), "x")
		if err == nil || !strings.HasPrefix(err.Error(), "pr.provider is not set; set it to one of: ") || !strings.Contains(err.Error(), "registry-a, registry-b") {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("unknown provider lists the registered names", func(t *testing.T) {
		t.Parallel()
		_, err := Open(cfgFor("nope"), "x")
		if err == nil || !strings.Contains(err.Error(), `unknown pull request provider "nope" (registered: `) || !strings.Contains(err.Error(), "registry-a, registry-b") {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("duplicate name panics", func(t *testing.T) {
		t.Parallel()
		mustPanic(t, func() { Register("registry-a", fakeRegistration(Coordinates{})) })
	})

	t.Run("nil function panics", func(t *testing.T) {
		t.Parallel()
		good := fakeRegistration(Coordinates{})
		for name, r := range map[string]Registration{
			"locate": {New: good.New, Link: good.Link},
			"new":    {Locate: good.Locate, Link: good.Link},
			"link":   {Locate: good.Locate, New: good.New},
		} {
			mustPanic(t, func() { Register("registry-nil-"+name, r) })
		}
		if Names() == nil {
			t.Fatal("no names")
		}
		for _, n := range Names() {
			if strings.HasPrefix(n, "registry-nil-") {
				t.Errorf("%s was registered", n)
			}
		}
	})

	t.Run("locate error is returned and new is not called", func(t *testing.T) {
		t.Parallel()
		want := errors.New("cannot locate")
		var newCalls atomic.Int32
		Register("registry-locate-fails", Registration{
			Locate: func(*config.Config, string) (Coordinates, error) { return Coordinates{}, want },
			New: func(*config.Config, Coordinates) Provider {
				newCalls.Add(1)
				return fakeProvider{}
			},
			Link: func(string, string, int) string { return "" },
		})
		_, err := Open(cfgFor("registry-locate-fails"), "x")
		if !errors.Is(err, want) {
			t.Errorf("err = %v", err)
		}
		if newCalls.Load() != 0 {
			t.Error("New was called")
		}
	})

	t.Run("names are sorted", func(t *testing.T) {
		t.Parallel()
		names := Names()
		for i := 1; i < len(names); i++ {
			if names[i-1] > names[i] {
				t.Errorf("names not sorted: %v", names)
			}
		}
	})
}

func TestLink(t *testing.T) {
	t.Parallel()
	Register("link-fake", fakeRegistration(Coordinates{}))
	got, ok := Link("link-fake", "o", "r", 7)
	if !ok || got != "https://example.test/o/r/7" {
		t.Errorf("Link = %q, %v", got, ok)
	}
	if got, ok := Link("link-unregistered", "o", "r", 7); ok || got != "" {
		t.Errorf("Link = %q, %v; want false", got, ok)
	}
}
