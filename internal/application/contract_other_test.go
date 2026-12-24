package application_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/bengearig/ralph/internal/cards"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// issue puts an issue in the tracker and returns it as read.
func (s scenario) issue(number int, title, body string) issuetracker.Issue {
	s.t.Helper()
	ref := issuetracker.Ref{Provider: "fake", Namespace: "acme", Repository: "web", Number: number}
	s.w.tracker.Set(ref, issuetracker.Issue{Title: title, Body: body, State: issuetracker.StateOpen})
	got, err := s.w.tracker.Read(s.ctx(), ref)
	s.ok(err)
	return got
}

// notServed runs a call the API has no route for: the local adapter answers
// and the remote one refuses.
func (s scenario) notServed(call func() error) {
	s.t.Helper()
	s.w.rec.differing(func() {
		if s.remote() {
			s.is(call(), remote.ErrNotServed)
			return
		}
		s.ok(call())
	})
}

func testSources(s scenario) {
	app, ctx := s.a.app, s.ctx()
	tracker := s.w.tracker
	now := time.Now()

	first := s.issue(1, "Sell things", "All sorts.")
	_, err := app.CreateInitiativeFromIssue(ctx, first)
	s.ok(err)
	second := s.issue(2, "Fix the sign", "Crooked.")
	_, err = app.CreateOneOffFromIssue(ctx, second)
	s.ok(err)
	_, err = app.CreateInitiative(ctx, service.InitiativeInput{Title: "Unsourced"})
	s.ok(err)

	_, ok, err := app.GetSource(ctx, 1)
	s.ok(err)
	s.check(ok, "no source on I-1")
	_, ok, err = app.GetSource(ctx, 3)
	s.ok(err)
	s.check(!ok, "a source on I-3")
	_, _, err = app.GetSource(ctx, 99)
	s.is(err, store.ErrNotFound)
	for _, id := range []string{"I-1", "T-1"} {
		_, err = app.ResolveSource(ctx, id)
		s.ok(err)
	}
	for _, id := range []string{"I-99", "T-99", "I-2"} {
		_, err = app.ResolveSource(ctx, id)
		s.is(err, store.ErrNotFound)
	}
	for _, id := range []string{"", "..", "M-1"} {
		_, err = app.ResolveSource(ctx, id)
		s.is(err, domain.ErrInvalid)
	}
	_, err = app.SourceInitiatives(ctx, service.ListOptions{})
	s.ok(err)
	_, err = app.SourceOneOffs(ctx)
	s.ok(err)

	_, err = app.CheckSource(ctx, 1, tracker, now)
	s.ok(err)
	s.issue(1, "Sell things", "Only some.")
	checked, err := app.CheckSource(ctx, 1, tracker, now)
	s.ok(err)
	s.check(!checked.DriftFlaggedAt.IsZero(), "no drift: %+v", checked)
	_, err = app.AcceptSource(ctx, 1, tracker, now)
	s.ok(err)
	s.issue(1, "Sell things", "None.")
	refreshed, err := app.RefreshSourceKeepingBrief(ctx, 1, tracker, now)
	s.ok(err)
	s.check(refreshed.PreviousBrief != "", "the previous brief is lost: %+v", refreshed)
	_, err = app.GetInitiative(ctx, 1)
	s.ok(err)
	// A one-off's link is on its hidden initiative, the second one made.
	_, err = s.a.implicit.CheckSource(ctx, 2, tracker, now)
	s.ok(err)
	_, err = s.a.implicit.AcceptSource(ctx, 2, tracker, now)
	s.ok(err)
	_, err = s.a.implicit.RefreshSourceKeepingBrief(ctx, 2, tracker, now)
	s.ok(err)

	for _, id := range []int64{3, 99} {
		_, err = app.CheckSource(ctx, id, tracker, now)
		s.is(err, store.ErrNotFound)
		_, err = app.AcceptSource(ctx, id, tracker, now)
		s.is(err, store.ErrNotFound)
		_, err = app.RefreshSourceKeepingBrief(ctx, id, tracker, now)
		s.is(err, store.ErrNotFound)
	}
	tracker.SetReadError(first.Ref, issuetracker.ErrUnavailable)
	_, err = app.CheckSource(ctx, 1, tracker, now)
	s.is(err, issuetracker.ErrUnavailable)
	tracker.SetReadError(first.Ref, issuetracker.ErrNotFound)
	_, err = app.RefreshSourceKeepingBrief(ctx, 1, tracker, now)
	s.is(err, issuetracker.ErrNotFound)

	s.notServed(func() error {
		_, err := app.IssueFullyMerged(ctx, first.Ref)
		return err
	})
	s.notServed(func() error {
		_, err := app.StatusComment(ctx, 1)
		return err
	})
	s.notServed(func() error {
		_, _, err := app.InitiativeOf(ctx, event.Event{Type: event.InitiativeCreated, ResourceID: 1})
		return err
	})
}

func testImports(s scenario) {
	app, ctx := s.a.app, s.ctx()
	s.plan()
	files := []service.ImportFile{{Path: "docs/a.md", Content: "# A\n\nFirst."}, {Path: "docs/empty.md"}}

	type step struct {
		done, total int
		path        string
	}
	var steps []step
	progress := func(done, total int, path string) { steps = append(steps, step{done, total, path}) }
	for range 2 {
		steps = nil
		_, err := app.QueueImports(ctx, files, progress)
		s.ok(err)
		s.check(len(steps) == 3 && steps[2] == step{2, 2, "docs/empty.md"}, "progress = %v", steps)
	}
	_, err := app.QueueImports(ctx, nil, nil)
	s.ok(err)
	_, err = app.QueueImports(ctx, []service.ImportFile{{Path: "../out"}}, nil)
	s.is(err, domain.ErrInvalid)
	_, err = app.QueueImports(ctx, []service.ImportFile{{Path: ""}}, nil)
	s.is(err, domain.ErrInvalid)

	for _, statuses := range [][]domain.ImportStatus{nil, {domain.ImportPending, domain.ImportDone}} {
		_, err = app.ListImports(ctx, statuses)
		s.ok(err)
	}
	_, err = app.ListImports(ctx, []domain.ImportStatus{"lost"})
	s.is(err, domain.ErrInvalid)
	_, err = app.GetImport(ctx, "docs/a.md")
	s.ok(err)
	_, err = app.GetImport(ctx, "docs/none.md")
	s.is(err, store.ErrNotFound)
	_, err = app.GetImport(ctx, "")
	s.is(err, domain.ErrInvalid)

	steps = nil
	imported := []service.ImportFile{{Path: "docs/b.md", Content: "# B"}, {Path: "docs/a.md", Content: "# A"}}
	_, err = app.ImportAsNew(ctx, imported, service.AsNewOptions{Kind: domain.DocReference, Progress: progress})
	s.ok(err)
	s.check(len(steps) == 3 && steps[2] == step{2, 2, "docs/a.md"}, "progress = %v", steps)
	_, err = app.ImportAsNew(ctx, imported, service.AsNewOptions{Kind: domain.DocDesign, InitiativeID: 1, Again: true})
	s.ok(err)
	_, err = app.ImportAsNew(ctx, imported, service.AsNewOptions{Kind: domain.DocReference})
	s.ok(err)
	_, err = app.ImportAsNew(ctx, imported, service.AsNewOptions{Kind: domain.DocReference, InitiativeID: 99, Again: true})
	s.is(err, store.ErrNotFound)
	_, err = app.ImportAsNew(ctx, imported, service.AsNewOptions{})
	s.is(err, domain.ErrInvalid)
	_, err = app.ImportAsNew(ctx, []service.ImportFile{{Path: "/abs"}}, service.AsNewOptions{Kind: domain.DocReference})
	s.is(err, domain.ErrInvalid)

	_, err = app.ResolveImport(ctx, "docs/empty.md", domain.ImportSkipped, "nothing in it", nil)
	s.ok(err)
	_, err = app.QueueImports(ctx, []service.ImportFile{{Path: "docs/c.md", Content: "# C"}}, nil)
	s.ok(err)
	links := []service.ImportLinkInput{{Document: "D-1", Relation: domain.ImportCreated}}
	_, err = app.ResolveImport(ctx, "docs/c.md", domain.ImportDone, "", links)
	s.ok(err)
	_, err = app.ResolveImport(ctx, "docs/none.md", domain.ImportDone, "", links)
	s.is(err, store.ErrNotFound)
	for _, call := range []struct {
		path   string
		status domain.ImportStatus
		links  []service.ImportLinkInput
	}{
		{"", domain.ImportDone, links}, {"docs/c.md", "", nil}, {"docs/c.md", "lost", nil},
		{"docs/c.md", domain.ImportDone, []service.ImportLinkInput{{}}},
	} {
		_, err = app.ResolveImport(ctx, call.path, call.status, "", call.links)
		s.is(err, domain.ErrInvalid)
	}

	task := service.ImportTaskInput{
		MilestoneID: 1, Title: "Old work", Status: domain.StatusDone, Reason: "done before", Source: "tracker 4",
	}
	_, err = app.ImportTask(ctx, task)
	s.ok(err)
	for _, in := range []service.ImportTaskInput{
		{}, {MilestoneID: 1, Title: "x", Status: domain.StatusDone},
		{MilestoneID: 1, Title: "x", Reason: "r"}, {MilestoneID: 1, Status: domain.StatusDone, Reason: "r"},
		{MilestoneID: 1, Title: "x", Status: domain.StatusInProgress, Reason: "r"},
		{MilestoneID: 1, Title: "x", Status: domain.StatusTodo, Reason: "r"},
	} {
		_, err = app.ImportTask(ctx, in)
		s.is(err, domain.ErrInvalid)
	}
	task.MilestoneID = 99
	_, err = app.ImportTask(ctx, task)
	s.is(err, store.ErrNotFound)
}

func testWebhooks(s scenario) {
	app, ctx := s.a.app, s.ctx()
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	s.t.Cleanup(receiver.Close)

	_, err := app.ListWebhooks(ctx)
	s.ok(err)
	// The receiver's port is in the masked URL, so it is not compared.
	s.w.rec.differing(func() {
		_, err = app.AddWebhook(ctx, service.AddWebhookInput{Name: "local", URL: receiver.URL, SecretEnv: "HOOK_SECRET"})
		s.ok(err)
	})
	_, err = app.AddWebhook(ctx, service.AddWebhookInput{
		Name: "ci", URL: "https://ci.example.test/hooks/secret", SecretEnv: "CI_SECRET", EventTypes: []string{"task.created"},
	})
	s.ok(err)
	_, err = app.AddWebhook(ctx, service.AddWebhookInput{Name: "ci", URL: "https://ci.example.test", SecretEnv: "CI_SECRET"})
	s.is(err, store.ErrConflict)
	for _, in := range []service.AddWebhookInput{
		{}, {Name: "x", URL: "nonsense", SecretEnv: "S"},
		{Name: "x", URL: "https://ci.example.test", SecretEnv: "S", EventTypes: []string{"task.imagined"}},
	} {
		_, err = app.AddWebhook(ctx, in)
		s.is(err, domain.ErrInvalid)
	}

	_, err = app.SetWebhookActive(ctx, "ci", false)
	s.ok(err)
	_, err = app.SetWebhookActive(ctx, "ci", true)
	s.ok(err)
	for _, name := range []string{"none", "", ".."} {
		_, err = app.SetWebhookActive(ctx, name, true)
		s.is(err, store.ErrNotFound)
		s.is(app.RemoveWebhook(ctx, name), store.ErrNotFound)
		_, err = app.PingWebhook(ctx, name, s.w.sender, s.w.lookup)
		s.is(err, store.ErrNotFound)
	}

	_, err = app.PingWebhook(ctx, "local", s.w.sender, s.w.lookup)
	unset, isUnset := errors.AsType[*service.SecretUnsetError](err)
	s.check(isUnset && unset.Variable == "HOOK_SECRET" && unset.Webhook == "local", "ping without a secret = %v", err)
	s.w.env["HOOK_SECRET"] = "s3cret"
	res, err := app.PingWebhook(ctx, "local", s.w.sender, s.w.lookup)
	s.ok(err)
	s.check(res.Status == http.StatusAccepted && res.Err == nil, "ping = %+v", res)
	receiver.Close()
	s.w.rec.differing(func() {
		res, err = app.PingWebhook(ctx, "local", s.w.sender, s.w.lookup)
		s.ok(err)
		s.check(res.Status == 0 && res.Err != nil, "ping of a closed receiver = %+v", res)
	})

	for _, limit := range []int{0, 1} {
		_, err = app.ListWebhookDeliveries(ctx, "", false, limit)
		s.ok(err)
		_, err = app.ListWebhookDeliveries(ctx, "ci", true, limit)
		s.ok(err)
	}
	_, err = app.ListWebhookDeliveries(ctx, "none", false, 0)
	s.is(err, store.ErrNotFound)
	_, err = app.ListWebhookDeliveries(ctx, "", false, -1)
	s.is(err, domain.ErrInvalid)

	s.ok(app.RemoveWebhook(ctx, "local"))
	_, err = app.ListWebhooks(ctx)
	s.ok(err)
}

func testProject(s scenario) {
	app, ctx := s.a.app, s.ctx()

	_, err := app.GetProject(ctx)
	s.ok(err)
	_, err = app.AddRepository(ctx, service.RepositoryInput{Name: "web", RemoteURL: "https://git.example.test/a/web.git"})
	s.ok(err)
	_, err = app.AddRepository(ctx, service.RepositoryInput{Name: "api", BaseBranch: "develop"})
	s.ok(err)
	_, err = app.AddRepository(ctx, service.RepositoryInput{Name: "api"})
	s.is(err, store.ErrConflict)
	for _, in := range []service.RepositoryInput{{}, {Name: "x", RemoteURL: "https://u:p@git.example.test/x"}} {
		_, err = app.AddRepository(ctx, in)
		s.is(err, domain.ErrInvalid)
	}
	_, err = app.UpdateRepository(ctx, 2, service.RepositoryPatch{Name: ptr("service"), RemoteURL: ptr(""), BaseBranch: ptr("main")})
	s.ok(err)
	_, err = app.UpdateRepository(ctx, 2, service.RepositoryPatch{})
	s.ok(err)
	_, err = app.UpdateRepository(ctx, 2, service.RepositoryPatch{Name: ptr(" ")})
	s.is(err, domain.ErrInvalid)
	_, err = app.UpdateRepository(ctx, 99, service.RepositoryPatch{Name: ptr("x")})
	s.is(err, store.ErrNotFound)
	_, err = app.SetPrimaryRepository(ctx, 2)
	s.ok(err)
	_, err = app.SetPrimaryRepository(ctx, 99)
	s.is(err, store.ErrNotFound)
	s.is(app.RemoveRepository(ctx, 2), store.ErrConflict)
	s.ok(app.RemoveRepository(ctx, 1))
	s.is(app.RemoveRepository(ctx, 1), store.ErrNotFound)
	_, err = app.GetProject(ctx)
	s.ok(err)

	s.ok(app.CheckProjectWritable(ctx))
	s.ok(app.CheckReceive(false))
	s.ok(app.CheckReceive(true))
	s.ok(s.w.st.SetProjectArchived(ctx, s.w.alpha.ID, time.Now().UTC()))
	s.is(app.CheckProjectWritable(ctx), service.ErrArchived)
	_, err = app.CreateInitiative(ctx, service.InitiativeInput{Title: "x"})
	s.is(err, service.ErrArchived)
	_, err = app.GetProject(ctx)
	s.ok(err)
}

func testCards(s scenario) {
	app, ops, ctx := s.a.app, s.a.cards, s.ctx()
	s.plan()

	for _, kind := range []domain.Kind{domain.KindInitiative, domain.KindMilestone, domain.KindTask} {
		key, err := app.CardKey(ctx, kind, 1)
		s.ok(err)
		s.check(key == "", "a card before the sync: %q", key)
		_, err = app.CardRequest(ctx, kind, 1)
		s.ok(err)
		_, err = app.CardRequest(ctx, kind, 99)
		s.is(err, store.ErrNotFound)
		_, err = app.CardKey(ctx, kind, 99)
		s.is(err, store.ErrNotFound)
	}
	key, err := app.CardKey(ctx, domain.KindDocument, 1)
	s.ok(err)
	s.check(key == "", "a document's card: %q", key)
	_, err = app.CardRequest(ctx, domain.KindDocument, 1)
	s.is(err, domain.ErrInvalid)

	id, _, err := app.StoreID(ctx, false)
	s.ok(err)
	s.check(id == storeID, "store ID %q", id)
	s.notServed(func() error {
		_, _, err := app.StoreID(ctx, true)
		return err
	})
	s.notServed(func() error {
		_, err := app.InAnotherProject(ctx, domain.KindTask, 1)
		return err
	})

	report, err := ops.SyncCards(ctx, cards.SyncOptions{})
	s.ok(err)
	s.check(report.Created == 3 && report.Failed == 0, "sync = %+v", report)
	_, err = ops.SyncCards(ctx, cards.SyncOptions{InitiativeID: 1, IncludeArchived: true})
	s.ok(err)
	_, err = ops.SyncCards(ctx, cards.SyncOptions{InitiativeID: 99})
	s.is(err, store.ErrNotFound)
	_, err = app.CreateInitiative(ctx, service.InitiativeInput{Title: "Old"})
	s.ok(err)
	_, err = app.ArchiveInitiative(ctx, 2, service.DocumentChoice{})
	s.ok(err)
	_, err = ops.SyncCards(ctx, cards.SyncOptions{InitiativeID: 2})
	s.is(err, domain.ErrInvalid)
	for _, kind := range []domain.Kind{"", domain.KindTask} {
		_, err = ops.ListCardRecords(ctx, kind)
		s.ok(err)
	}
	_, err = ops.ListCardRecords(ctx, domain.KindDocument)
	s.is(err, domain.ErrInvalid)
	_, err = app.CardKey(ctx, domain.KindTask, 1)
	s.ok(err)
	_, err = app.CardRequest(ctx, domain.KindTask, 1)
	s.ok(err)

	s.w.provider.SetOpenCards([]taskmanager.CardCandidate{
		{Key: "X-1", Summary: "[ralph " + storeID + " T-99] gone", Status: "To Do", Created: time.Now()},
	})
	_, err = ops.ReconcileCards(ctx, cards.ReconcileOptions{})
	s.ok(err)
	_, err = ops.ReconcileCards(ctx, cards.ReconcileOptions{CreatedAfter: time.Now().AddDate(0, 0, -1), Apply: true})
	s.ok(err)
	_, err = ops.ReconcileCards(ctx, cards.ReconcileOptions{Apply: true})
	s.is(err, domain.ErrInvalid)

	stop := make(chan struct{})
	close(stop)
	_, err = app.CreateTask(ctx, service.TaskInput{MilestoneID: 1, Title: "More"})
	s.ok(err)
	_, err = ops.SyncCards(ctx, cards.SyncOptions{Stop: stop})
	s.is(err, cards.ErrStopped)
	// The job of the stopped sync goes on at the server, so this comes last.
	_, err = ops.ReconcileCards(ctx, cards.ReconcileOptions{Stop: stop})
	s.is(err, cards.ErrStopped)
}

func testPlanExport(s scenario) {
	ctx := s.ctx()
	s.plan()
	_, err := s.a.app.CreateDocument(ctx, service.DocumentInput{InitiativeID: 1, Kind: domain.DocDesign, Title: "Design", Body: "Text."})
	s.ok(err)
	_, err = s.a.app.CreateOneOff(ctx, service.OneOffInput{Title: "Fix"})
	s.ok(err)

	plan, err := s.a.plan.PlanFiles(ctx, nil)
	s.ok(err)
	s.check(len(plan.Files) > 3, "plan = %d files", len(plan.Files))
	_, err = s.a.plan.PlanFiles(ctx, map[string]bool{"abc": true, "def": false})
	s.ok(err)
}

func testClaims(s scenario) {
	app, ctx := s.a.app, s.ctx()
	s.plan()
	work, err := app.ResolveWork(ctx, "M-1")
	s.ok(err)

	_, err = app.CreateOneOff(ctx, service.OneOffInput{Title: "Fix"})
	s.ok(err)
	oneOff, err := app.ResolveWork(ctx, "T-2")
	s.ok(err)

	// The messages name the lock file here and the claim on a server.
	claims, err := app.ListClaims(ctx)
	s.ok(err)
	s.check(len(claims) == 0, "claims = %v", claims)
	released, err := app.ForceReleaseClaim(ctx, work.MilestoneID)
	s.ok(err)
	s.check(released == nil, "released %v", released)
	_, err = app.ForceReleaseClaim(ctx, 99)
	s.is(err, store.ErrNotFound)

	s.w.rec.differing(func() {
		release, err := s.a.claims.ClaimWork(ctx, oneOff)
		s.ok(err)
		_, err = s.a.otherClaims.ClaimWork(ctx, oneOff)
		s.is(err, looplock.ErrLoopRunning)
		_, err = app.DeleteTask(ctx, 2, true)
		s.is(err, looplock.ErrLoopRunning)
		_, err = app.ConvertOneOff(ctx, 2, service.ConvertInput{})
		s.is(err, looplock.ErrLoopRunning)
		s.ok(release(ctx))

		release, err = s.a.claims.ClaimWork(ctx, work)
		s.ok(err)
		_, err = s.a.otherClaims.ClaimWork(ctx, work)
		s.is(err, looplock.ErrLoopRunning)
		// What a run works on is not deleted or archived, --force or not.
		_, err = app.DeleteTask(ctx, 1, true)
		s.is(err, looplock.ErrLoopRunning)
		if s.remote() {
			s.is(err, service.ErrClaimed)
		}
		_, err = app.DeleteMilestone(ctx, 1, true)
		s.is(err, looplock.ErrLoopRunning)
		_, err = app.DeleteInitiative(ctx, 1, true)
		s.is(err, looplock.ErrLoopRunning)
		_, err = app.PreviewDelete(ctx, domain.KindMilestone, 1, true)
		s.is(err, looplock.ErrLoopRunning)
		_, err = app.ArchiveInitiative(ctx, 1, service.DocumentChoice{})
		s.is(err, looplock.ErrLoopRunning)
		s.ok(release(ctx))

		release, err = s.a.otherClaims.ClaimWork(ctx, work)
		s.ok(err)
		s.ok(release(ctx))
	})
	_, err = app.DeleteTask(ctx, 1, false)
	s.ok(err)
}

func testLoopSession(s scenario) {
	ctx := s.ctx()
	s.plan()
	_, err := s.a.app.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: 1, Title: "Pay"})
	s.ok(err)
	s.w.scope = &service.LoopScope{MilestoneID: 1}
	app := s.w.open(s.w.alpha).app
	issue := s.issue(1, "Sell", "")

	_, err = app.CreateInitiative(ctx, service.InitiativeInput{Title: "x"})
	s.is(err, service.ErrOutsideLoop)
	_, err = app.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: 1, Title: "x"})
	s.is(err, service.ErrOutsideLoop)
	_, err = app.CreateOneOff(ctx, service.OneOffInput{Title: "x"})
	s.is(err, service.ErrOutsideLoop)
	_, err = app.ConvertOneOff(ctx, 1, service.ConvertInput{})
	s.is(err, service.ErrOutsideLoop)
	_, err = app.CreateInitiativeFromIssue(ctx, issue)
	s.is(err, service.ErrOutsideLoop)
	_, err = app.CreateOneOffFromIssue(ctx, issue)
	s.is(err, service.ErrOutsideLoop)
	_, err = app.CreateTask(ctx, service.TaskInput{MilestoneID: 2, Title: "x"})
	s.is(err, service.ErrOutsideLoop)
	_, err = app.ImportTask(ctx, service.ImportTaskInput{MilestoneID: 2, Title: "x", Status: domain.StatusDone, Reason: "r"})
	s.is(err, service.ErrOutsideLoop)
	s.is(app.CheckReceive(false), service.ErrOutsideLoop)
	s.is(app.CheckReceive(true), service.ErrOutsideLoop)
	_, err = app.CreateTask(ctx, service.TaskInput{MilestoneID: 1, Title: "Required"})
	s.ok(err)

	s.w.scope = &service.LoopScope{MilestoneID: 3, OneOff: true}
	app = s.w.open(s.w.alpha).app
	_, err = app.CreateTask(ctx, service.TaskInput{MilestoneID: 3, Title: "x"})
	s.is(err, service.ErrOutsideLoop)
}

func testBusy(s scenario) {
	app, ctx := s.a.app, s.ctx()
	s.w.busy = true
	_, err := app.ListImports(ctx, nil)
	s.is(err, store.ErrBusy)
}
