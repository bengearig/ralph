package pr

import (
	"context"
	"errors"
	"fmt"
	"slices"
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
	reg := newRegistry()
	reg.register("registry-b", fakeRegistration(Coordinates{Namespace: "ns", Repository: "repo"}))
	reg.register("registry-a", fakeRegistration(Coordinates{}))

	t.Run("open returns the provider with located coordinates", func(t *testing.T) {
		t.Parallel()
		p, err := reg.open(cfgFor("registry-b"), "https://example.test/ns/repo")
		if err != nil {
			t.Fatal(err)
		}
		if got := p.(fakeProvider).c; got != (Coordinates{Namespace: "ns", Repository: "repo"}) {
			t.Errorf("coordinates = %+v", got)
		}
	})

	t.Run("empty provider lists the registered names", func(t *testing.T) {
		t.Parallel()
		_, err := reg.open(cfgFor(""), "x")
		if err == nil || !strings.HasPrefix(err.Error(), "pr.provider is not set; set it to one of: ") || !strings.Contains(err.Error(), "registry-a, registry-b") {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("unknown provider lists the registered names", func(t *testing.T) {
		t.Parallel()
		_, err := reg.open(cfgFor("nope"), "x")
		if err == nil || !strings.Contains(err.Error(), `unknown pull request provider "nope" (registered: `) || !strings.Contains(err.Error(), "registry-a, registry-b") {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("duplicate name panics", func(t *testing.T) {
		t.Parallel()
		mustPanic(t, func() { reg.register("registry-a", fakeRegistration(Coordinates{})) })
	})

	t.Run("nil function panics", func(t *testing.T) {
		t.Parallel()
		good := fakeRegistration(Coordinates{})
		for name, r := range map[string]Registration{
			"locate": {New: good.New, Link: good.Link},
			"new":    {Locate: good.Locate, Link: good.Link},
			"link":   {Locate: good.Locate, New: good.New},
		} {
			mustPanic(t, func() { reg.register("registry-nil-"+name, r) })
		}
		if reg.names() == nil {
			t.Fatal("no names")
		}
		for _, n := range reg.names() {
			if strings.HasPrefix(n, "registry-nil-") {
				t.Errorf("%s was registered", n)
			}
		}
	})

	t.Run("locate error is returned and new is not called", func(t *testing.T) {
		t.Parallel()
		want := errors.New("cannot locate")
		var newCalls atomic.Int32
		reg.register("registry-locate-fails", Registration{
			Locate: func(*config.Config, string) (Coordinates, error) { return Coordinates{}, want },
			New: func(*config.Config, Coordinates) Provider {
				newCalls.Add(1)
				return fakeProvider{}
			},
			Link: func(string, string, int) string { return "" },
		})
		_, err := reg.open(cfgFor("registry-locate-fails"), "x")
		if !errors.Is(err, want) {
			t.Errorf("err = %v", err)
		}
		if newCalls.Load() != 0 {
			t.Error("New was called")
		}
	})

	t.Run("names are sorted", func(t *testing.T) {
		t.Parallel()
		names := reg.names()
		for i := 1; i < len(names); i++ {
			if names[i-1] > names[i] {
				t.Errorf("names not sorted: %v", names)
			}
		}
	})
}

func TestLink(t *testing.T) {
	t.Parallel()
	reg := newRegistry()
	reg.register("link-fake", fakeRegistration(Coordinates{}))
	got, ok := reg.link("link-fake", "o", "r", 7)
	if !ok || got != "https://example.test/o/r/7" {
		t.Errorf("Link = %q, %v", got, ok)
	}
	if got, ok := reg.link("link-unregistered", "o", "r", 7); ok || got != "" {
		t.Errorf("Link = %q, %v; want false", got, ok)
	}
}

var defaultNames atomic.Int64

func TestDefaultRegistryDelegates(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("default-delegates-%d", defaultNames.Add(1))
	Register(name, fakeRegistration(Coordinates{Namespace: "ns", Repository: "repo"}))

	if !slices.Contains(Names(), name) {
		t.Errorf("Names() lacks %s", name)
	}
	p, err := Open(cfgFor(name), "https://example.test/ns/repo")
	if err != nil {
		t.Fatal(err)
	}
	if got := p.(fakeProvider).c; got != (Coordinates{Namespace: "ns", Repository: "repo"}) {
		t.Errorf("coordinates = %+v", got)
	}
	if got, ok := Link(name, "o", "r", 7); !ok || got != "https://example.test/o/r/7" {
		t.Errorf("Link = %q, %v", got, ok)
	}
}
