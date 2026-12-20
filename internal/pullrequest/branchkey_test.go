package pullrequest

import (
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

func TestBranchNameAgreesWithDriftForACardKey(t *testing.T) {
	t.Parallel()
	const provider = "fake"
	e := newOpenEnv(t, openOpts{})
	ctx := t.Context()
	p, err := store.EnsureImplicitProject(ctx, e.svc.Store(), "Demo")
	if err != nil {
		t.Fatal(err)
	}
	e.svc, err = service.New(e.svc.Store(), service.Options{ProjectID: p.Project.ID, CardProvider: provider})
	if err != nil {
		t.Fatal(err)
	}
	e.cfg.Git.BranchTemplate = "{{.Initiative.CardKeyPrefix}}{{.Milestone.CardKeyPrefix}}{{.Milestone.Slug}}"

	m, err := e.svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: e.iID, Title: "Keyed work"})
	if err != nil {
		t.Fatal(err)
	}
	id := mustID(t, domain.KindMilestone, m.ID)
	for kind, rec := range map[domain.Kind]taskmanager.Record{
		domain.KindInitiative: {EntityID: e.iID, Key: "ABC-1"},
		domain.KindMilestone:  {EntityID: id, Key: "ABC-12"},
	} {
		rec.Kind, rec.Provider = kind, provider
		if err := e.svc.Store().SaveCard(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}

	in, err := drift.NewInput(ctx, e.svc, e.cfg, e.dir, id)
	if err != nil {
		t.Fatal(err)
	}
	// The run fails past the naming because the milestone has no branch yet.
	res, _ := Open(ctx, e.deps(), id, Options{DryRun: true})
	const want = "ABC-1-ABC-12-keyed-work"
	if in.TemplateBranch != want || res.Branch != want {
		t.Errorf("drift = %q, pr create = %q; want both %q", in.TemplateBranch, res.Branch, want)
	}
}
