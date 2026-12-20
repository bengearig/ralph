package taskmanager

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
)

type stubProvider struct{ name string }

func (s stubProvider) Name() string  { return s.name }
func (stubProvider) Validate() error { return nil }
func (stubProvider) Create(context.Context, CardRequest) (Card, error) {
	return Card{}, nil
}
func (stubProvider) Update(context.Context, string, CardRequest) error { return nil }
func (stubProvider) SetStatus(context.Context, string, string) error   { return nil }

func cfgFor(provider string) *config.Config {
	return &config.Config{TaskManager: config.TaskManagerConfig{Provider: provider}}
}

func TestHashIsStableAndSensitive(t *testing.T) {
	t.Parallel()
	base := CardRequest{Kind: domain.KindTask, ID: "T-12", Title: "Title", Description: "Body", ParentKey: "PROJ-1", Status: "TODO"}
	first, second := base.Hash(), base.Hash()
	if first != second {
		t.Error("the same request hashed differently")
	}
	const golden = "f0a62421b21b5747028a35e071b647803a8d50857ab9d5eedb8874256de21660"
	if got := base.Hash(); got != golden {
		t.Errorf("golden digest = %s, want %s", got, golden)
	}
	changed := map[string]CardRequest{}
	for name, mutate := range map[string]func(*CardRequest){
		"kind":        func(r *CardRequest) { r.Kind = domain.KindMilestone },
		"id":          func(r *CardRequest) { r.ID = "T-13" },
		"title":       func(r *CardRequest) { r.Title = "Other" },
		"description": func(r *CardRequest) { r.Description = "Other" },
		"parent key":  func(r *CardRequest) { r.ParentKey = "PROJ-2" },
		"status":      func(r *CardRequest) { r.Status = "DONE" },
	} {
		r := base
		mutate(&r)
		changed[name] = r
	}
	for name, r := range changed {
		if r.Hash() == base.Hash() {
			t.Errorf("changing %s did not change the hash", name)
		}
	}
}

func TestNewReturnsNilForNone(t *testing.T) {
	t.Parallel()
	reg := newRegistry()
	p, err := reg.open(cfgFor(config.TaskManagerNone), nil)
	if p != nil || err != nil {
		t.Errorf("open = %v, %v; want nil, nil", p, err)
	}
}

func TestNewUnknownProviderListsRegistered(t *testing.T) {
	t.Parallel()
	reg := newRegistry()
	reg.register("registry-b", func(*config.Config, func(string) (string, bool)) (Provider, error) { return stubProvider{}, nil })
	reg.register("registry-a", func(*config.Config, func(string) (string, bool)) (Provider, error) { return stubProvider{}, nil })
	_, err := reg.open(cfgFor("x"), nil)
	if err == nil || !strings.Contains(err.Error(), `"x"`) || !strings.Contains(err.Error(), "registry-a, registry-b") {
		t.Errorf("err = %v, want one naming x and listing registry-a, registry-b", err)
	}
	if got := reg.names(); !slices.Equal(got, []string{"registry-a", "registry-b"}) {
		t.Errorf("names = %v", got)
	}
}

func TestNewPassesConfigAndEnv(t *testing.T) {
	t.Parallel()
	reg := newRegistry()
	cfg := cfgFor("registry-env")
	vars := map[string]string{"TOKEN": "secret"}
	boom := errors.New("factory failed")
	var gotCfg *config.Config
	var gotToken string
	var gotOK, gotMissing bool
	reg.register("registry-env", func(c *config.Config, env func(string) (string, bool)) (Provider, error) {
		gotCfg = c
		gotToken, gotOK = env("TOKEN")
		_, ok := env("MISSING")
		gotMissing = !ok
		return stubProvider{name: "env"}, nil
	})
	p, err := reg.open(cfg, func(n string) (string, bool) { v, ok := vars[n]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	if p == nil || p.Name() != "env" || gotCfg != cfg || gotToken != "secret" || !gotOK || !gotMissing {
		t.Errorf("provider = %v, cfg same = %v, token = %q/%v, missing = %v", p, gotCfg == cfg, gotToken, gotOK, gotMissing)
	}

	reg.register("registry-fail", func(*config.Config, func(string) (string, bool)) (Provider, error) { return nil, boom })
	if _, err := reg.open(cfgFor("registry-fail"), nil); !errors.Is(err, boom) {
		t.Errorf("err = %v, want the factory's error", err)
	}
}

func TestRegisterDuplicatePanics(t *testing.T) {
	t.Parallel()
	reg := newRegistry()
	f := func(*config.Config, func(string) (string, bool)) (Provider, error) { return stubProvider{}, nil }
	reg.register("registry-dup", f)
	defer func() {
		if recover() == nil {
			t.Error("expected a panic")
		}
	}()
	reg.register("registry-dup", f)
}

func TestHashIncludesStoreID(t *testing.T) {
	t.Parallel()
	base := CardRequest{Kind: domain.KindTask, ID: "T-12", Title: "Title", Description: "Body", ParentKey: "PROJ-1", Status: "TODO"}
	stamped := base
	stamped.StoreID = "ab"
	if base.Hash() == stamped.Hash() {
		t.Error("StoreID did not change the hash")
	}
	const golden = "c951e3103f200d4658789ace27edb047b3d392eead38477d19d6d6352fdc9dde"
	if got := stamped.Hash(); got != golden {
		t.Errorf("golden digest = %s, want %s", got, golden)
	}
	other := stamped
	other.StoreID = "cd"
	if other.Hash() == stamped.Hash() {
		t.Error("a different StoreID did not change the hash")
	}
}

func TestHashIgnoresPreviousParentKey(t *testing.T) {
	t.Parallel()
	base := CardRequest{Kind: domain.KindInitiative, ID: "I-1", Title: "Title", ParentKey: "PROJ-1"}
	other := base
	other.PreviousParentKey = "PROJ-9"
	if base.Hash() != other.Hash() {
		t.Error("PreviousParentKey changed the hash")
	}
}

func TestHashIncludesParentKey(t *testing.T) {
	t.Parallel()
	base := CardRequest{Kind: domain.KindInitiative, ID: "I-1", Title: "Title", ParentKey: "PROJ-1"}
	other := base
	other.ParentKey = "PROJ-2"
	if base.Hash() == other.Hash() {
		t.Error("ParentKey did not change the hash")
	}
}

func TestHashIgnoresSprint(t *testing.T) {
	t.Parallel()
	base := CardRequest{Kind: domain.KindMilestone, ID: "M-1", Title: "Title", ParentKey: "PROJ-1", Status: "TODO"}
	other := base
	other.Sprint = "Sprint 42"
	if base.Hash() != other.Hash() {
		t.Error("Sprint changed the hash")
	}
}
