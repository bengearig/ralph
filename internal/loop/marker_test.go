package loop

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/executor"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

func TestParseSessionMarker(t *testing.T) {
	t.Parallel()
	const store = "/home/a@b/project/.ralph/ralph.db"
	cases := []struct {
		name, value string
		want        *service.LoopScope
		bad         bool
	}{
		{name: "empty", value: ""},
		{name: "milestone", value: SessionMarker(store, 3, false), want: &service.LoopScope{MilestoneID: 3}},
		{name: "one-off", value: SessionMarker(store, 4, true), want: &service.LoopScope{MilestoneID: 4, OneOff: true}},
		{name: "another store", value: SessionMarker("/tmp/other/ralph.db", 3, false)},
		{name: "a store ending like this one", value: SessionMarker("/tmp/copy"+store, 3, false)},
		{name: "unrelated text", value: "yes"},
		{name: "store alone", value: store, bad: true},
		{name: "unknown mode", value: "chain:M-3@" + store, bad: true},
		{name: "bad milestone", value: "milestone:T-3@" + store, bad: true},
		{name: "no milestone", value: "milestone@" + store, bad: true},
		{name: "wrong separator", value: "milestone:M-3 " + store, bad: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseSessionMarker(c.value, store)
			if c.bad != errors.Is(err, domain.ErrInvalid) || (!c.bad && err != nil) {
				t.Fatalf("error = %v, want invalid %t", err, c.bad)
			}
			if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
				t.Errorf("scope = %+v, want %+v", got, c.want)
			}
		})
	}
}

type recordingHarness struct {
	run func(harness.Request)
}

func (recordingHarness) Name() string                     { return "recording" }
func (recordingHarness) Command(harness.Request) []string { return nil }

func (h recordingHarness) Run(_ context.Context, req harness.Request) (harness.Result, error) {
	h.run(req)
	return okResult, nil
}

func TestRunMarksSessions(t *testing.T) {
	t.Parallel()
	for _, oneOff := range []bool{false, true} {
		name := "milestone"
		if oneOff {
			name = "one-off"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newRunEnv(t, nil)
			if oneOff {
				e.useOneOff(t, "Fix login")
			} else {
				e.task(t, "alpha", 1, domain.StatusTodo)
			}
			var requests []harness.Request
			h := recordingHarness{run: func(req harness.Request) {
				requests = append(requests, req)
				e.finishWithFile(t, len(requests))
			}}
			plan, err := e.planner().Plan(t.Context(), e.mID)
			if err != nil {
				t.Fatal(err)
			}
			r := e.runner()
			r.Executor = executor.NewLocal(e.dir, h)
			if _, err := r.Run(t.Context(), plan); err != nil {
				t.Fatalf("Run: %v\n%s", err, e.out.String())
			}
			if len(requests) != 1 {
				t.Fatalf("%d sessions, want 1", len(requests))
			}
			dir, err := filepath.EvalSymlinks(e.dir)
			if err != nil {
				t.Fatal(err)
			}
			want := names.LoopSessionEnv + "=" + SessionMarker(filepath.Join(dir, names.ProjectDir, "ralph.db"), e.mID, oneOff)
			if got := requests[0].Env; len(got) != 1 || got[0] != want {
				t.Errorf("Env = %q, want %q", got, want)
			}
			scope, err := ParseSessionMarker(want[len(names.LoopSessionEnv)+1:], config.StoreIdentity(e.dir, e.cfg))
			if err != nil || scope == nil || *scope != (service.LoopScope{MilestoneID: e.mID, OneOff: oneOff}) {
				t.Errorf("scope = %+v, %v", scope, err)
			}
		})
	}
}
