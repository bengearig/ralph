package harness_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/harness"
)

type fakeHarness struct{ name string }

func (f fakeHarness) Name() string                   { return f.name }
func (fakeHarness) Command(harness.Request) []string { return nil }
func (fakeHarness) Run(context.Context, harness.Request) (harness.Result, error) {
	return harness.Result{}, nil
}

var (
	registerRunners, registerForStep sync.Once
	errBoom                          = errors.New("boom")
)

func TestRunnerRegistry(t *testing.T) {
	t.Parallel()
	factory := func(name string) harness.Factory {
		return func(*config.Config) (harness.Harness, error) { return fakeHarness{name}, nil }
	}
	registerRunners.Do(func() {
		harness.Register("test-runner-b", factory("test-runner-b"))
		harness.Register("test-runner-a", factory("test-runner-a"))
		harness.Register("test-runner-fail", func(*config.Config) (harness.Harness, error) { return nil, errBoom })
	})

	got, err := harness.New("test-runner-a", &config.Config{})
	if err != nil || got.Name() != "test-runner-a" {
		t.Fatalf("New = %v, %v", got, err)
	}

	names := harness.Names()
	if !slices.IsSorted(names) || !slices.Contains(names, "test-runner-a") || !slices.Contains(names, "test-runner-b") {
		t.Errorf("Names = %v", names)
	}

	_, err = harness.New("nope", &config.Config{})
	if err == nil || !strings.Contains(err.Error(), `unknown harness "nope"`) || !strings.Contains(err.Error(), "test-runner-a") {
		t.Errorf("unknown name: err = %v", err)
	}

	func() {
		defer func() {
			if recover() == nil {
				t.Error("duplicate registration did not panic")
			}
		}()
		harness.Register("test-runner-a", factory("x"))
	}()

	if _, err := harness.New("test-runner-fail", &config.Config{}); !errors.Is(err, errBoom) {
		t.Errorf("factory error: err = %v", err)
	}
}

func TestForStep(t *testing.T) {
	t.Parallel()
	registerForStep.Do(func() {
		for _, n := range []string{"test-forstep-default", "test-forstep-own"} {
			harness.Register(n, func(*config.Config) (harness.Harness, error) { return fakeHarness{n}, nil })
		}
	})

	cfg := &config.Config{
		Harness: config.HarnessConfig{Default: "test-forstep-default"},
		Steps:   config.StepSettings{Loop: config.StepConfig{Model: "step-model"}},
	}
	h, res, err := harness.ForStep(cfg, config.StepLoop)
	if want := (config.StepResolution{Step: config.StepLoop, Harness: "test-forstep-default", Model: "step-model"}); err != nil || res != want || h.Name() != "test-forstep-default" {
		t.Fatalf("defaults: h=%v res=%+v err=%v", h, res, err)
	}

	cfg.Steps.Loop.Harness = "test-forstep-own"
	h, res, err = harness.ForStep(cfg, config.StepLoop)
	if want := (config.StepResolution{Step: config.StepLoop, Harness: "test-forstep-own", Model: "step-model"}); err != nil || res != want || h.Name() != "test-forstep-own" {
		t.Fatalf("step values: h=%v res=%+v err=%v", h, res, err)
	}

	if _, _, err := harness.ForStep(cfg, "nope"); err == nil || !strings.Contains(err.Error(), `unknown step "nope"`) {
		t.Errorf("unknown step: err = %v", err)
	}

	cfg.Steps.Loop.Harness = ""
	cfg.Harness.Default = "test-forstep-missing"
	if _, _, err := harness.ForStep(cfg, config.StepLoop); err == nil || !strings.Contains(err.Error(), `unknown harness "test-forstep-missing"`) {
		t.Errorf("unregistered harness: err = %v", err)
	}
	cfg.Steps.Loop.Model = ""
	if _, _, err := harness.ForStep(cfg, config.StepLoop); err == nil || !strings.Contains(err.Error(), `unknown harness "test-forstep-missing"`) {
		t.Errorf("unknown harness without model: err = %v", err)
	}
}

func TestConfigHarnessesMatchRegistry(t *testing.T) {
	t.Parallel()
	got := config.Harnesses()
	slices.Sort(got)
	// Other tests register fakes under a test- prefix.
	var want []string
	for _, n := range harness.Names() {
		if !strings.HasPrefix(n, "test-") {
			want = append(want, n)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("config.Harnesses() = %v, harness.Names() = %v", got, want)
	}
}
