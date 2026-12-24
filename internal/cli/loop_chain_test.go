package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/loop"
	"github.com/bengearig/ralph/internal/names"
)

// chainBranch is the initiative branch of I-1, "Plan".
const chainBranch = "ralph/initiative/plan"

// newChainEnv is newLoopEnv with a fake that works whatever task it is given.
func newChainEnv(t *testing.T, tasks int) *loopEnv {
	t.Helper()
	e := newLoopEnv(t, tasks)
	e.fake.milestone = ""
	return e
}

func (e *loopEnv) chain(args ...string) (string, error) {
	e.t.Helper()
	return e.loop(append([]string{"--initiative", "I-1", "--merge"}, args...)...)
}

// chainJSON runs the chain with --json and requires stdout to hold exactly one
// document.
func (e *loopEnv) chainJSON(args ...string) (chainDocument, error) {
	e.t.Helper()
	out, err := e.chain(append(args, "--json")...)
	dec := json.NewDecoder(strings.NewReader(out))
	dec.DisallowUnknownFields()
	var doc chainDocument
	if derr := dec.Decode(&doc); derr != nil {
		e.t.Fatalf("JSON %q: %v (run: %v)", out, derr, err)
	}
	if _, derr := dec.Token(); !errors.Is(derr, io.EOF) {
		e.t.Fatalf("stdout holds more than one document: %q", out)
	}
	return doc, err
}

func (e *loopEnv) initiativeGit() domain.InitiativeGit {
	e.t.Helper()
	i, err := e.service().Store().GetInitiative(context.Background(), 1)
	if err != nil {
		e.t.Fatal(err)
	}
	return i.Git
}

func (e *loopEnv) hasBranch(name string) bool {
	e.t.Helper()
	return e.git("branch", "--list", name) != ""
}

func (e *loopEnv) assertNoInitiativeBranch() {
	e.t.Helper()
	if e.hasBranch(chainBranch) {
		e.t.Errorf("%s was created", chainBranch)
	}
	if g := e.initiativeGit(); g != (domain.InitiativeGit{}) {
		e.t.Errorf("recorded = %+v", g)
	}
}

func (e *loopEnv) commitFile(name string) {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.rt.WorkDir, name), []byte(name+"\n"), 0o644); err != nil {
		e.t.Fatal(err)
	}
	e.git("add", name)
	e.git("commit", "--quiet", "-m", "add "+name)
}

func (e *loopEnv) assertSessions(want int32) {
	e.t.Helper()
	if got := e.fake.calls.Load(); got != want {
		e.t.Errorf("sessions = %d, want %d", got, want)
	}
}

func turns(doc chainDocument) []string {
	out := []string{}
	for _, s := range doc.Steps {
		out = append(out, s.Action+" "+s.Milestone)
	}
	return out
}

func assertStopped(t *testing.T, err error, want ...string) {
	t.Helper()
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v, want needs human", err)
	}
	mustContain(t, err.Error(), want...)
}

func TestLoopMergeCompletes(t *testing.T) {
	t.Parallel()
	e := newChainEnv(t, 1)
	e.addMilestone("Second", "M-1")
	main := e.git("rev-parse", "main")

	out, err := e.chain()
	if err != nil {
		t.Fatalf("chain: %v\n%s\n%s", err, out, e.errOut)
	}
	mustContain(t, out, "created initiative branch "+chainBranch+" from main\n",
		"running M-1\n", "M-1: completed", "merged M-1 into "+chainBranch+": ",
		"running M-2\n", "M-2: completed", "merged M-2 into "+chainBranch+": ",
		"initiative I-1 is complete: every milestone is merged or cancelled; the work is on branch "+chainBranch+"; next: ralph pr create --initiative I-1\n")
	if strings.Contains(out, "pr create --milestone") || strings.Contains(out, "review it") {
		t.Errorf("out = %s", out)
	}
	e.assertSessions(2)
	e.assertClean()

	first, second := e.milestone("M-1"), e.milestone("M-2")
	e.git("merge-base", "--is-ancestor", first.Branch, second.Branch)
	e.git("cat-file", "-e", second.Branch+":T-1.txt")
	if got, want := e.git("rev-parse", chainBranch), e.git("rev-parse", second.Branch); got != want {
		t.Errorf("initiative branch = %s, want %s", got, want)
	}
	if e.git("rev-parse", "main") != main {
		t.Error("main moved")
	}
	if got := gitIn(t, e.remote, "for-each-ref", "--format=%(refname)"); got != "refs/heads/main" {
		t.Errorf("remote refs = %q: something was pushed", got)
	}
	if first.MergedAt != "" || second.MergedAt != "" {
		t.Errorf("recorded as merged: %q, %q", first.MergedAt, second.MergedAt)
	}
	if g := e.initiativeGit(); g.Branch != chainBranch || g.BaseCommit != main {
		t.Errorf("recorded = %+v, want base %s", g, main)
	}

	out, err = e.chain()
	if err != nil || out != "initiative I-1 is complete: every milestone is merged or cancelled; the work is on branch "+chainBranch+"; next: ralph pr create --initiative I-1\n" {
		t.Errorf("rerun: err = %v, out = %q", err, out)
	}
	e.assertSessions(2)
}

func TestLoopMergeJSONComplete(t *testing.T) {
	t.Parallel()
	e := newChainEnv(t, 1)
	e.addMilestone("Second", "M-1")

	doc, err := e.chainJSON()
	if err != nil {
		t.Fatalf("chain: %v\n%s", err, e.errOut)
	}
	if doc.Initiative != "I-1" || doc.InitiativeBranch != chainBranch || doc.Result != chainComplete || doc.Reason != "" || doc.Fix != "" {
		t.Errorf("document = %+v", doc)
	}
	if got, want := turns(doc), []string{"run M-1", "merge M-1", "run M-2", "merge M-2"}; !slices.Equal(got, want) {
		t.Fatalf("steps = %v, want %v", got, want)
	}
	if o := doc.Steps[0].Outcome; o == nil || o.StopReason != loop.StopCompleted || doc.Steps[0].Merge != nil {
		t.Errorf("run step = %+v", doc.Steps[0])
	}
	if m := doc.Steps[1].Merge; m == nil || !m.Merged || !m.BaseIsInitiativeBranch || doc.Steps[1].Outcome != nil {
		t.Errorf("merge step = %+v", doc.Steps[1])
	}
	mustContain(t, e.errOut.String(), "created initiative branch", "running M-1", "merged M-2 into")

	doc, err = e.chainJSON()
	if err != nil || doc.Result != chainComplete || doc.Steps == nil || len(doc.Steps) != 0 || doc.InitiativeBranch != chainBranch {
		t.Errorf("rerun: err = %v, document = %+v", err, doc)
	}
}

func TestLoopMergeStopsAtUnfinishedMilestone(t *testing.T) {
	t.Parallel()
	e := newChainEnv(t, 1)
	e.mustRun("milestone", "create", "I-1", "Second")

	doc, err := e.chainJSON()
	assertStopped(t, err, "stopped at M-2: has no TODO tasks")
	if doc.Result != chainStopped || doc.Reason != "has no TODO tasks" || doc.Fix != "/"+names.CommandNamespace+":articulate M-2" {
		t.Errorf("document = %+v", doc)
	}
	if got, want := turns(doc), []string{"run M-1", "merge M-1", "stop M-2"}; !slices.Equal(got, want) {
		t.Errorf("steps = %v, want %v", got, want)
	}

	out, err := e.chain()
	assertStopped(t, err, "stopped at M-2")
	mustContain(t, out, "stopped at M-2: has no TODO tasks; /"+names.CommandNamespace+":articulate M-2\n")

	e.addTask("M-2", "later")
	if _, err := e.chain(); err != nil {
		t.Fatalf("resume: %v\n%s", err, e.errOut)
	}
	e.assertSessions(2)
	e.assertClean()
}

func TestLoopMergeStopsAtBlockedRunAndResumes(t *testing.T) {
	t.Parallel()
	e := newChainEnv(t, 1)
	e.addMilestone("Second", "M-1")
	e.fake.behave = func(ctx context.Context, id string) (harness.Result, error) {
		if id == "T-2" {
			return harness.Result{Completed: true, Subtype: "success"}, e.fake.exec(ctx, nil, "task", "status", id, "BLOCKED", "--reason", "stuck")
		}
		return harness.Result{Completed: true, Subtype: "success"}, e.fake.finish(ctx, id)
	}

	doc, err := e.chainJSON()
	assertStopped(t, err, "M-2 stopped", "stuck")
	if doc.Result != chainStopped || !strings.Contains(doc.Reason, "stuck") || strings.HasPrefix(doc.Reason, errs.ErrNeedsHuman.Error()) {
		t.Errorf("document = %+v", doc)
	}
	if got, want := turns(doc), []string{"run M-1", "merge M-1", "run M-2"}; !slices.Equal(got, want) {
		t.Fatalf("steps = %v, want %v", got, want)
	}
	if o := doc.Steps[2].Outcome; o == nil || o.StopReason != loop.StopNeedsHuman {
		t.Errorf("outcome = %+v", o)
	}

	_, err = e.chain()
	assertStopped(t, err, "stopped at M-2: has BLOCKED tasks")
	e.assertSessions(2)

	e.mustRun("task", "status", "T-2", "TODO")
	e.fake.behave = nil
	out, err := e.chain()
	if err != nil {
		t.Fatalf("resume: %v\n%s", err, e.errOut)
	}
	mustContain(t, out, "running M-2", "merged M-2 into "+chainBranch, "is complete")
	if strings.Contains(out, "created initiative branch") || strings.Contains(out, "M-1") {
		t.Errorf("resume redid work:\n%s", out)
	}
	e.assertSessions(3)
	e.assertClean()
}

func TestLoopMergeStopsAtCrossInitiativeDependency(t *testing.T) {
	t.Parallel()
	e := newChainEnv(t, 1)
	e.mustRun("initiative", "create", "Other")
	e.mustRun("milestone", "create", "I-2", "Elsewhere")
	e.addTask("M-2", "elsewhere")
	e.mustRun("milestone", "update", "M-1", "--depends-on", "M-2")

	_, err := e.chain()
	assertStopped(t, err, "stopped at M-1: M-1 depends on M-2")
	e.assertNoInitiativeBranch()
	e.assertSessions(0)

	if _, err := e.loop("--initiative", "I-2", "--merge"); err != nil {
		t.Fatalf("I-2: %v\n%s", err, e.errOut)
	}
	_, err = e.chain()
	assertStopped(t, err, "M-1 depends on M-2", "is on branch ralph/initiative/other and not yet in main")
	e.assertNoInitiativeBranch()
	e.assertSessions(1)
}

func TestLoopMergeStopsAtNonFastForward(t *testing.T) {
	t.Parallel()
	e := newChainEnv(t, 1)
	if _, err := e.loop("--milestone", "M-1"); err != nil {
		t.Fatalf("loop: %v\n%s", err, e.errOut)
	}
	e.commitFile("upstream.txt")
	main := e.git("rev-parse", "main")

	doc, err := e.chainJSON()
	assertStopped(t, err, chainBranch+" has commits that "+e.milestone("M-1").Branch+" lacks")
	if got, want := turns(doc), []string{"merge M-1"}; !slices.Equal(got, want) || doc.Result != chainStopped || doc.Steps[0].Merge != nil {
		t.Errorf("document = %+v", doc)
	}
	if e.git("rev-parse", chainBranch) != main {
		t.Error("the initiative branch moved")
	}
	out, err := e.chain()
	assertStopped(t, err, "lacks")
	mustContain(t, out, "stopped at M-1: it could not be merged\n")
	e.assertClean()
}

func TestLoopMergeStopsAtDivergedBaseAndResumes(t *testing.T) {
	t.Parallel()
	e := newChainEnv(t, 1)
	e.mustRun("milestone", "create", "I-1", "Second")
	_, err := e.chain()
	assertStopped(t, err, "stopped at M-2")
	e.commitFile("upstream.txt")
	e.addTask("M-2", "later")
	tip := e.git("rev-parse", chainBranch)

	out, err := e.chain("--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "next: run M-2\n")
	mustContain(t, e.errOut.String(), "would refuse: main has commits that "+chainBranch+" lacks")

	for _, args := range [][]string{nil, {"--force"}} {
		_, err = e.chain(args...)
		assertStopped(t, err, "main has commits that "+chainBranch+" lacks",
			"git switch "+chainBranch+" && git merge main")
	}
	if e.git("rev-parse", chainBranch) != tip {
		t.Error("the initiative branch moved")
	}
	e.assertSessions(1)

	e.git("switch", "--quiet", chainBranch)
	e.git("merge", "--quiet", "--no-ff", "-m", "catch up", "main")
	e.git("switch", "--quiet", "main")
	if _, err := e.chain(); err != nil {
		t.Fatalf("resume: %v\n%s", err, e.errOut)
	}
	e.assertSessions(2)
	e.assertClean()
}

func TestLoopMergeRefusesOtherRepository(t *testing.T) {
	t.Parallel()
	for _, finished := range []bool{false, true} {
		t.Run(map[bool]string{false: "ready", true: "done"}[finished], func(t *testing.T) {
			t.Parallel()
			e := newChainEnv(t, 1)
			e.addMilestone("Second")
			ctx := context.Background()
			st := e.service().Store()
			first, err := st.GetMilestone(ctx, 1)
			if err != nil {
				t.Fatal(err)
			}
			i, err := st.GetInitiative(ctx, first.InitiativeID)
			if err != nil {
				t.Fatal(err)
			}
			repo := domain.Repository{ProjectID: i.ProjectID, Name: "side", BaseBranch: "main"}
			if err := st.CreateRepository(ctx, &repo); err != nil {
				t.Fatal(err)
			}
			if finished {
				e.mustRun("task", "status", "T-2", "IN_PROGRESS")
				e.mustRun("task", "status", "T-2", "DONE")
				e.mustRun("milestone", "create", "I-1", "Third")
			}
			second, err := st.GetMilestone(ctx, 2)
			if err != nil {
				t.Fatal(err)
			}
			second.RepositoryID = &repo.ID
			if err := st.UpdateMilestone(ctx, &second); err != nil {
				t.Fatal(err)
			}

			_, err = e.chain()
			assertStopped(t, err, "cannot create an initiative branch for I-1", `M-2 belongs to repository "side"`)
			e.assertNoInitiativeBranch()
			e.assertSessions(0)
		})
	}
}

func TestLoopMergeRefusesUnmergedPullRequest(t *testing.T) {
	t.Parallel()
	e := newChainEnv(t, 1)
	e.addMilestone("Second")
	if _, err := e.loop("--milestone", "M-1"); err != nil {
		t.Fatalf("loop: %v\n%s", err, e.errOut)
	}
	rec := domain.PullRequestRecord{Provider: "github", Namespace: "o", Repository: "r", Number: 1}
	if err := e.service().RecordMilestonePullRequest(context.Background(), 1, rec); err != nil {
		t.Fatal(err)
	}

	_, err := e.chain()
	assertStopped(t, err, "M-1 records a pull request and is not merged into main",
		names.Binary+" pr unlink --milestone M-1")
	e.assertNoInitiativeBranch()
	e.assertSessions(1)
	if _, err := e.chain("--dry-run"); err != nil {
		t.Fatal(err)
	}
	mustContain(t, e.errOut.String(), "would refuse: cannot create an initiative branch for I-1")

	e.merge("M-1")
	if _, err := e.chain(); err != nil {
		t.Fatalf("after the merge: %v\n%s", err, e.errOut)
	}
	e.assertSessions(2)
}

func TestLoopMergeExistingBranch(t *testing.T) {
	t.Parallel()
	t.Run("with its own commits", func(t *testing.T) {
		t.Parallel()
		e := newChainEnv(t, 1)
		e.git("switch", "--quiet", "-c", chainBranch)
		e.commitFile("own.txt")
		tip := e.git("rev-parse", "HEAD")
		e.git("switch", "--quiet", "main")

		_, err := e.chain()
		assertStopped(t, err, "branch "+chainBranch+" already exists and has commits that main lacks", "delete or rename it")
		if e.git("rev-parse", chainBranch) != tip || e.initiativeGit() != (domain.InitiativeGit{}) {
			t.Error("the branch was touched")
		}
		e.assertSessions(0)
	})
	t.Run("behind the base is adopted", func(t *testing.T) {
		t.Parallel()
		e := newChainEnv(t, 1)
		e.git("branch", chainBranch, "main")
		e.commitFile("later.txt")
		main := e.git("rev-parse", "main")

		out, err := e.chain()
		if err != nil {
			t.Fatalf("chain: %v\n%s", err, e.errOut)
		}
		mustContain(t, out, "adopted "+chainBranch+" as the initiative branch, at main\n")
		if g := e.initiativeGit(); g.Branch != chainBranch || g.BaseCommit != main {
			t.Errorf("recorded = %+v, want base %s", g, main)
		}
		e.assertClean()
	})
	t.Run("behind the base in another work tree", func(t *testing.T) {
		t.Parallel()
		e := newChainEnv(t, 1)
		e.git("worktree", "add", "--quiet", "-b", chainBranch, filepath.Join(t.TempDir(), "other"))
		e.commitFile("later.txt")

		_, err := e.chain()
		assertStopped(t, err, "could not fast-forward "+chainBranch+" to main", "another work tree")
		if g := e.initiativeGit(); g != (domain.InitiativeGit{}) {
			t.Errorf("recorded = %+v", g)
		}
		e.assertSessions(0)
	})
}

func TestLoopMergeTemplateNamingTheBase(t *testing.T) {
	t.Parallel()
	e := newChainEnv(t, 1)
	e.setEnv("RALPH_GIT__INITIATIVE_BRANCH_TEMPLATE=main")
	_, err := e.chain()
	if !errors.Is(err, domain.ErrInvalid) || errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v", err)
	}
	mustContain(t, err.Error(), "names the base branch main")
	e.assertSessions(0)
}

func TestLoopMergeRecordedBranchMissing(t *testing.T) {
	t.Parallel()
	for _, finished := range []bool{false, true} {
		t.Run(map[bool]string{false: "before a run", true: "with a finished milestone"}[finished], func(t *testing.T) {
			t.Parallel()
			e := newChainEnv(t, 1)
			sessions := int32(0)
			if finished {
				if _, err := e.loop("--milestone", "M-1"); err != nil {
					t.Fatalf("loop: %v\n%s", err, e.errOut)
				}
				sessions = 1
			}
			g := domain.InitiativeGit{Branch: chainBranch, BaseCommit: e.git("rev-parse", "main")}
			if err := e.service().RecordInitiativeGit(context.Background(), 1, g); err != nil {
				t.Fatal(err)
			}

			doc, err := e.chainJSON()
			assertStopped(t, err, chainBranch+" of I-1 does not exist locally",
				"git branch "+chainBranch+" <last commit>", names.Binary+" initiative drop-branch I-1")
			if doc.Result != chainStopped || doc.InitiativeBranch != chainBranch || len(doc.Steps) != 0 {
				t.Errorf("document = %+v", doc)
			}
			if e.hasBranch(chainBranch) {
				t.Error("the branch was recreated")
			}
			e.assertSessions(sessions)
		})
	}
}

func TestLoopMergeStaleBase(t *testing.T) {
	t.Parallel()
	e := newChainEnv(t, 1)
	e.advanceRemote()

	doc, err := e.chainJSON()
	assertStopped(t, err, "behind origin/main")
	if doc.Result != chainStopped || !strings.Contains(doc.Reason, "behind origin/main") || len(doc.Steps) != 0 {
		t.Errorf("document = %+v", doc)
	}
	e.assertNoInitiativeBranch()
	e.assertSessions(0)

	if _, err := e.chain("--force"); err != nil {
		t.Fatalf("--force: %v\n%s", err, e.errOut)
	}
}

func TestLoopMergeWithoutCommitPerTask(t *testing.T) {
	t.Parallel()
	e := newChainEnv(t, 1)
	e.setEnv("RALPH_LOOP__COMMIT_PER_TASK=false")

	doc, err := e.chainJSON()
	assertStopped(t, err, "stopped at M-1: has no commits on its branch")
	if got, want := turns(doc), []string{"run M-1", "stop M-1"}; !slices.Equal(got, want) {
		t.Errorf("steps = %v, want %v", got, want)
	}
	mustContain(t, doc.Fix, "milestone reconcile M-1 --accept")
}

func TestLoopMergeInterrupted(t *testing.T) {
	t.Parallel()
	e := newChainEnv(t, 1)
	e.addMilestone("Second", "M-1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.fake.behave = func(ctx context.Context, _ string) (harness.Result, error) {
		cancel()
		return harness.Result{}, ctx.Err()
	}
	e.out.Reset()
	err := Execute(ctx, e.rt, []string{"loop", "--initiative", "I-1", "--merge", "--json"})
	if !errors.Is(err, errs.ErrInterrupted) {
		t.Fatalf("err = %v", err)
	}
	var doc chainDocument
	if err := json.Unmarshal(e.out.Bytes(), &doc); err != nil {
		t.Fatalf("JSON %q: %v", e.out, err)
	}
	if got, want := turns(doc), []string{"run M-1"}; doc.Result != chainInterrupted || !slices.Equal(got, want) {
		t.Errorf("document = %+v", doc)
	}
}

func TestLoopMergeDryRun(t *testing.T) {
	t.Parallel()
	e := newChainEnv(t, 1)
	e.addMilestone("Second", "M-1")
	refs := e.git("for-each-ref")
	before := e.mustRun("task", "list", "--json")

	out, err := e.chain("--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "DISPOSITION", "next: run M-1\n")

	var dry struct {
		InitiativeBranch string    `json:"initiative_branch"`
		Next             chainNext `json:"next"`
	}
	e.mustJSON(&dry, "loop", "--initiative", "I-1", "--merge", "--dry-run")
	if dry.InitiativeBranch != chainBranch || dry.Next.Action != loop.ActionRun {
		t.Errorf("JSON = %+v", dry)
	}
	e.assertNoInitiativeBranch()
	e.assertSessions(0)
	if e.git("for-each-ref") != refs || e.mustRun("task", "list", "--json") != before {
		t.Error("the dry run changed something")
	}
	e.assertClean()

	if _, err := e.loop("--milestone", "M-1"); err != nil {
		t.Fatalf("loop: %v\n%s", err, e.errOut)
	}
	refs = e.git("for-each-ref")
	out, err = e.chain("--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "next: merge M-1 into "+chainBranch+"\n")
	e.assertNoInitiativeBranch()
	if e.git("for-each-ref") != refs {
		t.Error("the dry run changed a ref")
	}

	out, err = e.loop("--initiative", "I-1", "--dry-run", "--json")
	if err != nil || strings.Contains(out, "initiative_branch") {
		t.Errorf("without --merge: err = %v, out = %s", err, out)
	}

	if _, err := e.chain(); err != nil {
		t.Fatalf("chain: %v\n%s", err, e.errOut)
	}
	out, err = e.chain("--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "next: complete\n")
}

func TestLoopMergeProgressGuard(t *testing.T) {
	t.Parallel()
	e := newChainEnv(t, 1)
	if _, err := e.loop("--milestone", "M-1"); err != nil {
		t.Fatalf("loop: %v\n%s", err, e.errOut)
	}
	b := newBuilder(e.rt)
	b.chainOverview = func(context.Context, application.Application, *config.Config, string, int64, bool) ([]loop.ChainEntry, error) {
		return []loop.ChainEntry{{Milestone: "M-1", Disposition: loop.DispositionDoneUnmerged}}, nil
	}
	e.out.Reset()
	err := b.execute(context.Background(), []string{"loop", "--initiative", "I-1", "--merge", "--json"})
	if err == nil || errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v", err)
	}
	mustContain(t, err.Error(), "no progress after 3 steps")
	var doc chainDocument
	if err := json.Unmarshal(e.out.Bytes(), &doc); err != nil {
		t.Fatalf("JSON %q: %v", e.out, err)
	}
	if doc.Result != chainFailed || len(doc.Steps) != 3 {
		t.Errorf("document = %+v", doc)
	}
}

func TestLoopMergeFlags(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	for _, args := range [][]string{nil, {"--milestone", "M-1"}, {"--task", "T-1"}} {
		_, err := e.run(append([]string{"loop", "--merge"}, args...)...)
		if err == nil || err.Error() != "--merge requires --initiative" {
			t.Errorf("%v: err = %v", args, err)
		}
	}
	mustContain(t, e.mustRun("loop", "--help"), "--merge", "loop --initiative I-1 --merge")
}
