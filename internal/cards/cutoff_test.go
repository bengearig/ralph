package cards_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/taskmanager/fake"
)

// cutOff is the fake provider with a context that is cancelled during a call.
type cutOff struct {
	*fake.Provider
	// op is the call that cancels; fails says whether that call is lost too.
	op     string
	fails  bool
	cancel context.CancelFunc
}

// arm returns a context that the next call of op cancels.
func (c *cutOff) arm(t *testing.T, op string, fails bool) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	c.op, c.fails, c.cancel = op, fails, cancel
	return ctx
}

func (c *cutOff) cut(ctx context.Context, op string) error {
	if c.op == op {
		c.op = ""
		c.cancel()
		if !c.fails {
			return nil
		}
	}
	return ctx.Err()
}

func (c *cutOff) Create(ctx context.Context, req taskmanager.CardRequest) (taskmanager.Card, error) {
	cut := c.cut(ctx, fake.OpCreate)
	card, err := c.Provider.Create(ctx, req)
	if cut != nil {
		return taskmanager.Card{}, cut
	}
	return card, err
}

func (c *cutOff) Update(ctx context.Context, key string, req taskmanager.CardRequest) error {
	cut := c.cut(ctx, fake.OpUpdate)
	return errors.Join(c.Provider.Update(ctx, key, req), cut)
}

func (c *cutOff) SetStatus(ctx context.Context, key, status string) error {
	cut := c.cut(ctx, fake.OpSetStatus)
	return errors.Join(c.Provider.SetStatus(ctx, key, status), cut)
}

func (c *cutOff) AddToSprint(ctx context.Context, key string, r taskmanager.SprintRequest) (string, error) {
	cut := c.cut(ctx, opSprint)
	note, err := c.Provider.AddToSprint(ctx, key, r)
	return note, errors.Join(err, cut)
}

func (c *cutOff) LinkPullRequest(ctx context.Context, key string, l taskmanager.PullRequestLink) error {
	cut := c.cut(ctx, fake.OpLink)
	return errors.Join(c.Provider.LinkPullRequest(ctx, key, l), cut)
}

const opSprint = "add_to_sprint"

// cutWorld makes w's notifier call through a cutOff and returns it with an
// engine over the same provider.
func cutWorld(t *testing.T, w *world) (*cutOff, *cards.Engine) {
	t.Helper()
	c := &cutOff{Provider: w.fake}
	provider := func() (taskmanager.Provider, error) { return c, nil }
	w.n.Provider = provider
	n, err := cards.New(*w.n)
	if err != nil {
		t.Fatal(err)
	}
	w.n = n
	e, err := cards.NewEngine(cards.Engine{
		Store: w.st, Source: w.svc, ProviderName: providerName, Provider: provider, Config: w.n.Config, Now: w.clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	return c, e
}

var createMissing = cards.EnsureOptions{CreateMissing: true}

func wantCancelled(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func wantRecordedCancel(t *testing.T, r taskmanager.Record) {
	t.Helper()
	if !strings.Contains(r.LastError, context.Canceled.Error()) {
		t.Errorf("LastError = %q, want the cancellation", r.LastError)
	}
}

func TestCutOffCreateIsRecordedAndRetriedAtOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "initiative")
	i := w.initiative(t, "Init")
	c, e := cutWorld(t, w)

	_, err := e.Ensure(c.arm(t, fake.OpCreate, true), domain.KindInitiative, i, createMissing)

	wantCancelled(t, err)
	r := w.record(t, domain.KindInitiative, i)
	wantRecordedCancel(t, r)
	if r.Key != "" {
		t.Errorf("record = %+v, want no key", r)
	}

	out, err := e.Ensure(t.Context(), domain.KindInitiative, i, createMissing)

	if err != nil || out.Result != cards.ResultCreated {
		t.Fatalf("Ensure = %+v, %v; want a created card", out, err)
	}
	if r := w.record(t, domain.KindInitiative, i); r.Key != out.Key || r.LastError != "" {
		t.Errorf("record = %+v", r)
	}
}

func TestCreateThatSucceedsAsItIsCutOffKeepsTheKey(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "initiative", "milestone")
	i := w.initiative(t, "Init")
	m := w.milestone(t, i, "Mile")
	w.mustNotify(t, event.InitiativeCreated, i)
	c, e := cutWorld(t, w)

	out, err := e.Ensure(c.arm(t, fake.OpCreate, false), domain.KindMilestone, m, createMissing)

	wantCancelled(t, err)
	r := w.record(t, domain.KindMilestone, m)
	wantRecordedCancel(t, r)
	if r.Key == "" || r.Key != out.Key || r.URL == "" || r.ContentHash != "" {
		t.Errorf("record = %+v, outcome = %+v; want the key kept and no hash", r, out)
	}

	next, err := e.Ensure(t.Context(), domain.KindMilestone, m, createMissing)

	if err != nil || next.Result != cards.ResultUpdated || next.Key != out.Key {
		t.Fatalf("Ensure = %+v, %v; want %s updated", next, err, out.Key)
	}
	wantCardOps(t, w.fake.Calls(), "create I-1", "create M-1", "update M-1")
}

func TestCreateWithoutStatusThatSucceedsAsItIsCutOffIsSynced(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "initiative")
	i := w.initiative(t, "Init")
	c, e := cutWorld(t, w)

	out, err := e.Ensure(c.arm(t, fake.OpCreate, false), domain.KindInitiative, i, createMissing)

	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if r := w.record(t, domain.KindInitiative, i); r.Key != out.Key || r.ContentHash == "" || r.LastError != "" {
		t.Errorf("record = %+v", r)
	}
}

func TestCutOffUpdateAndMoveStayUnsynced(t *testing.T) {
	t.Parallel()
	for _, op := range []string{fake.OpUpdate, fake.OpSetStatus} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, "initiative", "milestone")
			i := w.initiative(t, "Init")
			m := w.milestone(t, i, "Mile")
			w.mustNotify(t, event.MilestoneCreated, m)
			synced := w.record(t, domain.KindMilestone, m).ContentHash
			title := "Renamed"
			if _, err := w.svc.UpdateMilestone(t.Context(), m, service.MilestonePatch{Title: &title}); err != nil {
				t.Fatal(err)
			}
			c, e := cutWorld(t, w)

			_, err := e.Ensure(c.arm(t, op, true), domain.KindMilestone, m, createMissing)

			wantCancelled(t, err)
			r := w.record(t, domain.KindMilestone, m)
			wantRecordedCancel(t, r)
			if r.ContentHash != synced {
				t.Errorf("hash = %q, want the one last synced, %q", r.ContentHash, synced)
			}
			out, err := e.Ensure(t.Context(), domain.KindMilestone, m, createMissing)
			if err != nil || out.Result != cards.ResultUpdated {
				t.Fatalf("Ensure = %+v, %v; want an update", out, err)
			}
		})
	}
}

func TestCutOffSprintAddIsRecorded(t *testing.T) {
	t.Parallel()
	w := newSprintWorld(t, "created")
	c, _ := cutWorld(t, w.world)

	if err := w.n.Notify(c.arm(t, opSprint, true), ev(event.MilestoneCreated, w.ms)); err != nil {
		t.Fatalf("Notify: %v", err)
	}

	r := w.record(t, domain.KindMilestone, w.ms)
	wantRecordedCancel(t, r)
	if r.Key == "" || r.ContentHash == "" {
		t.Errorf("record = %+v, want key and hash kept", r)
	}
}

func TestCutOffPullRequestLinkIsRecorded(t *testing.T) {
	t.Parallel()
	w, m := linkWorld(t)
	w.recordPR(t, m)
	c, _ := cutWorld(t, w)

	wantCancelled(t, w.n.Notify(c.arm(t, fake.OpLink, true), ev(event.PullRequestRecorded, m)))
	wantRecordedCancel(t, w.record(t, domain.KindMilestone, m))

	if err := w.n.Notify(c.arm(t, fake.OpLink, false), ev(event.PullRequestRecorded, m)); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if r := w.record(t, domain.KindMilestone, m); r.LastError != "" {
		t.Errorf("LastError = %q after a link that succeeded", r.LastError)
	}
}

func TestCutOffCancelOfADeletedResource(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "initiative")
	i := w.initiative(t, "Init")
	w.mustNotify(t, event.InitiativeCreated, i)
	if _, err := w.svc.DeleteInitiative(t.Context(), i, true); err != nil {
		t.Fatal(err)
	}
	c, _ := cutWorld(t, w)

	wantCancelled(t, w.n.Notify(c.arm(t, fake.OpSetStatus, true), ev(event.InitiativeDeleted, i)))
	wantRecordedCancel(t, w.record(t, domain.KindInitiative, i))

	if err := w.n.Notify(c.arm(t, fake.OpSetStatus, false), ev(event.InitiativeDeleted, i)); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	w.wantNoRecord(t, domain.KindInitiative, i)
}
