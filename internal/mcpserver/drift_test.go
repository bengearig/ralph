package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/service"
)

const driftBranch = "feature"

type driftEnv struct {
	t    *testing.T
	root string
	svc  *service.Service
	base string
	head string
}

func (e *driftEnv) git(args ...string) string {
	e.t.Helper()
	full := append([]string{"-C", e.root, "-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}, args...)
	out, err := exec.CommandContext(e.t.Context(), "git", full...).CombinedOutput()
	if err != nil {
		e.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (e *driftEnv) commit(file, message string) string {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.root, file), []byte(message+"\n"), 0o644); err != nil {
		e.t.Fatal(err)
	}
	e.git("add", "--", file)
	e.git("commit", "--quiet", "-m", message)
	return e.git("rev-parse", "HEAD")
}

// newDriftEnv records milestone M-1 with DONE tasks T-1 and T-2 committed on
// driftBranch, and an empty milestone M-2 holding T-3.
func newDriftEnv(t *testing.T) *driftEnv {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	ctx := t.Context()
	e := &driftEnv{t: t, root: t.TempDir(), svc: newTestService(t)}
	e.git("init", "--quiet", "--initial-branch=main")
	e.base = e.commit("README.md", "initial")
	e.git("switch", "--quiet", "-c", driftBranch)

	if _, err := e.svc.CreateInitiative(ctx, service.InitiativeInput{Title: "SSO"}); err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"OIDC login", "Other"} {
		if _, err := e.svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: 1, Title: title}); err != nil {
			t.Fatal(err)
		}
	}
	for i, title := range []string{"login", "logout", "elsewhere"} {
		mID := int64(1)
		if i == 2 {
			mID = 2
		}
		tv, err := e.svc.CreateTask(ctx, service.TaskInput{MilestoneID: mID, Title: title, Description: "do " + title, AcceptanceCriteria: title + " works"})
		if err != nil {
			t.Fatal(err)
		}
		if i == 2 {
			continue
		}
		id, _ := domain.ParseID(domain.KindTask, tv.ID)
		for _, st := range []domain.Status{domain.StatusTodo, domain.StatusInProgress, domain.StatusDone} {
			if _, err := e.svc.SetTaskStatus(ctx, id, st, "r"); err != nil {
				t.Fatal(err)
			}
		}
		hash := e.commit(title+".txt", tv.ID+": "+title+"\n\n"+drift.TrailerKey+": "+tv.ID)
		if err := e.svc.RecordTaskCommit(ctx, id, hash); err != nil {
			t.Fatal(err)
		}
	}
	e.head = e.git("rev-parse", "HEAD")
	if err := e.svc.RecordMilestoneGit(ctx, 1, domain.MilestoneGit{Branch: driftBranch, BaseCommit: e.base, HeadCommit: e.head}); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *driftEnv) options() Options {
	return Options{DriftInput: func(_ context.Context, milestoneID int64) (drift.Input, error) {
		return drift.Input{
			Service:        e.svc,
			Repo:           git.Repo{Dir: e.root},
			MilestoneID:    milestoneID,
			BaseBranch:     "main",
			RepositoryBase: "main",
			Remote:         "origin",
			TemplateBranch: driftBranch,
			Subjects:       func(tv service.TaskView) []string { return []string{tv.ID + ": " + tv.Title} },
		}, nil
	}}
}

func (e *driftEnv) connect() *mcp.ClientSession {
	e.t.Helper()
	return connect(e.t, e.svc, "dev", e.options())
}

type reconcileOut struct {
	Before drift.Report `json:"before"`
	After  drift.Report `json:"after"`
}

// snapshot is the stored milestone and tasks as the tools show them.
func snapshot(t *testing.T, cs *mcp.ClientSession) string {
	t.Helper()
	var sb strings.Builder
	for _, c := range []struct {
		name string
		args map[string]any
	}{
		{"milestone_get", map[string]any{"id": "M-1"}},
		{"task_list", map[string]any{}},
	} {
		raw, err := json.Marshal(decodeTool[map[string]any](t, callTool(t, cs, c.name, c.args)))
		if err != nil {
			t.Fatal(err)
		}
		sb.Write(raw)
	}
	return sb.String()
}

func TestDriftToolsListed(t *testing.T) {
	t.Parallel()
	e := newDriftEnv(t)
	tl, err := e.connect().ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]*mcp.Tool{}
	for _, tool := range tl.Tools {
		byName[tool.Name] = tool
	}
	drifted, reconcile := byName["milestone_drift"], byName["milestone_reconcile"]
	if drifted == nil || reconcile == nil {
		t.Fatalf("tools/list lacks the drift tools: %v", byName)
	}
	if a := drifted.Annotations; a == nil || !a.ReadOnlyHint {
		t.Errorf("milestone_drift annotations = %+v, want read-only", a)
	}
	if a := reconcile.Annotations; a == nil || a.ReadOnlyHint || a.DestructiveHint == nil || !*a.DestructiveHint {
		t.Errorf("milestone_reconcile annotations = %+v, want destructive", a)
	}
	for _, tool := range []*mcp.Tool{drifted, reconcile} {
		if !strings.Contains(tool.Description, "drift") {
			t.Errorf("%s description lacks drift: %q", tool.Name, tool.Description)
		}
	}
	if !strings.Contains(reconcile.Description, "approval") {
		t.Errorf("milestone_reconcile description lacks approval: %q", reconcile.Description)
	}
	if !strings.Contains(drifted.Description+reconcile.Description, "/ralph:reconcile") {
		t.Error("no description names /ralph:reconcile")
	}
	word := regexp.MustCompile(`(?i)\bdrift\b`)
	for _, name := range []string{"initiative_list", "initiative_get", "milestone_list", "milestone_get", "milestone_create", "milestone_update", "milestone_delete"} {
		if tool := byName[name]; tool == nil || word.MatchString(tool.Description) {
			t.Errorf("%s description mentions drift or is missing: %v", name, tool)
		}
	}
}

func TestMilestoneDriftAndReconcile(t *testing.T) {
	t.Parallel()
	e := newDriftEnv(t)
	cs := e.connect()

	r := decodeTool[drift.Report](t, callTool(t, cs, "milestone_drift", map[string]any{"milestone_id": "M-1"}))
	if r.State != drift.StateUnchanged || r.Tip != e.head {
		t.Fatalf("milestone_drift = %+v, want unchanged at %s", r, e.head)
	}

	extra := e.commit("extra.txt", "extra work")
	r = decodeTool[drift.Report](t, callTool(t, cs, "milestone_drift", map[string]any{"milestone_id": "M-1"}))
	if r.State != drift.StateAhead || len(r.ExtraCommits) != 1 || r.ExtraCommits[0].Hash != extra {
		t.Fatalf("milestone_drift = %+v, want ahead with %s", r, extra)
	}

	t.Run("no actions", func(t *testing.T) {
		before := snapshot(t, cs)
		out := decodeTool[reconcileOut](t, callTool(t, cs, "milestone_reconcile", map[string]any{"milestone_id": "M-1"}))
		if out.Before.State != drift.StateAhead || out.After.State != drift.StateAhead || out.Before.Tip != out.After.Tip {
			t.Errorf("no-action reconcile = %s → %s, want ahead → ahead", out.Before.State, out.After.State)
		}
		if got := snapshot(t, cs); got != before {
			t.Errorf("reconcile without actions changed the store:\n%s\n%s", before, got)
		}
	})

	t.Run("reopen", func(t *testing.T) {
		out := decodeTool[reconcileOut](t, callTool(t, cs, "milestone_reconcile",
			map[string]any{"milestone_id": "M-1", "reopen": []string{"T-2", "T-2"}, "reason": "work was lost"}))
		if out.Before.State != drift.StateAhead {
			t.Errorf("before = %s, want ahead", out.Before.State)
		}
		tk := decodeTool[service.TaskView](t, callTool(t, cs, "task_get", map[string]any{"id": "T-2"}))
		if tk.Status != "TODO" {
			t.Errorf("T-2 = %s, want TODO", tk.Status)
		}
		tk = decodeTool[service.TaskView](t, callTool(t, cs, "task_get", map[string]any{"id": "T-1"}))
		if tk.Status != "DONE" {
			t.Errorf("T-1 = %s, want DONE", tk.Status)
		}
	})

	t.Run("accept", func(t *testing.T) {
		out := decodeTool[reconcileOut](t, callTool(t, cs, "milestone_reconcile", map[string]any{"milestone_id": "M-1", "accept": true}))
		if out.Before.State != drift.StateAhead || out.After.State != drift.StateUnchanged {
			t.Fatalf("reconcile = %s → %s, want ahead → unchanged", out.Before.State, out.After.State)
		}
		m := decodeTool[service.MilestoneView](t, callTool(t, cs, "milestone_get", map[string]any{"id": "M-1"}))
		if m.HeadCommit != extra {
			t.Errorf("head_commit = %s, want %s", m.HeadCommit, extra)
		}
	})

	t.Run("branch", func(t *testing.T) {
		e.git("branch", "-m", driftBranch, "renamed")
		r := decodeTool[drift.Report](t, callTool(t, cs, "milestone_drift", map[string]any{"milestone_id": "M-1"}))
		if r.State != drift.StateBranchMissing {
			t.Fatalf("after rename state = %s, want branch_missing", r.State)
		}
		out := decodeTool[reconcileOut](t, callTool(t, cs, "milestone_reconcile", map[string]any{"milestone_id": "M-1", "branch": " renamed "}))
		if out.After.State != drift.StateUnchanged || out.After.Branch != "renamed" {
			t.Errorf("after = %s on %s, want unchanged on renamed", out.After.State, out.After.Branch)
		}
		m := decodeTool[service.MilestoneView](t, callTool(t, cs, "milestone_get", map[string]any{"id": "M-1"}))
		if m.Branch != "renamed" {
			t.Errorf("branch = %q, want renamed", m.Branch)
		}
	})
}

func TestMilestoneReconcileNotCleanIsNotAnError(t *testing.T) {
	t.Parallel()
	for name, setup := range map[string]struct {
		prepare func(e *driftEnv)
		want    drift.State
	}{
		"merged": {func(e *driftEnv) {
			e.git("switch", "--quiet", "main")
			e.git("merge", "--quiet", "--ff-only", driftBranch)
		}, drift.StateMerged},
		"branch missing": {func(e *driftEnv) {
			e.git("branch", "-m", driftBranch, "renamed")
		}, drift.StateBranchMissing},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newDriftEnv(t)
			setup.prepare(e)
			cs := e.connect()
			args := map[string]any{"milestone_id": "M-1"}
			if r := decodeTool[drift.Report](t, callTool(t, cs, "milestone_drift", args)); r.State != setup.want {
				t.Errorf("milestone_drift state = %s, want %s", r.State, setup.want)
			}
			out := decodeTool[reconcileOut](t, callTool(t, cs, "milestone_reconcile", args))
			if out.Before.State != setup.want || out.After.State != setup.want {
				t.Errorf("milestone_reconcile = %s → %s, want %s both", out.Before.State, out.After.State, setup.want)
			}
		})
	}
}

func TestMilestoneReconcileRejectsBadInput(t *testing.T) {
	t.Parallel()
	e := newDriftEnv(t)
	cs := e.connect()
	const nothing = "nothing was changed"
	cases := []struct {
		args     map[string]any
		contains []string
	}{
		{map[string]any{"milestone_id": "T-1"}, []string{"not a milestone ID"}},
		{map[string]any{"milestone_id": "M-9"}, []string{"milestone_list"}},
		{map[string]any{"milestone_id": "M-1", "branch": "  "}, []string{"branch must not be empty"}},
		{map[string]any{"milestone_id": "M-1", "branch": "nope", "accept": true}, []string{`branch "nope" does not exist`, nothing}},
		{map[string]any{"milestone_id": "M-1", "reopen": []string{"M-1"}, "reason": "r"}, []string{"reopen:"}},
		{map[string]any{"milestone_id": "M-1", "reopen": []string{"T-1"}}, []string{"reason", nothing}},
		{map[string]any{"milestone_id": "M-1", "reopen": []string{"T-1"}, "accept": true}, []string{"reason", nothing}},
		{map[string]any{"milestone_id": "M-1", "reason": "r"}, []string{"only used when reopening", nothing}},
		{map[string]any{"milestone_id": "M-1", "reopen": []string{"T-3"}, "reason": "r"}, []string{"belongs to M-2", nothing}},
	}
	before := snapshot(t, cs)
	for _, c := range cases {
		wantToolError(t, cs, "milestone_reconcile", c.args, c.contains...)
	}
	if got := snapshot(t, cs); got != before {
		t.Errorf("rejected input changed the store:\n%s\n%s", before, got)
	}
	wantToolError(t, cs, "milestone_drift", map[string]any{"milestone_id": "M-9"}, "milestone_list")
}

func TestDriftToolsUnavailableWithoutDriftInput(t *testing.T) {
	t.Parallel()
	cs := connect(t, newTestService(t), "dev", Options{})
	for _, c := range []struct {
		name string
		args map[string]any
	}{
		{"milestone_drift", map[string]any{"milestone_id": "M-1"}},
		{"milestone_reconcile", map[string]any{"milestone_id": "M-1", "accept": true}},
	} {
		wantToolError(t, cs, c.name, c.args, "drift checking is unavailable", "milestone reconcile")
	}
}

// racedApplication moves the recorded head just before a resolution is applied.
type racedApplication struct {
	application.Application
	head string
}

func (a racedApplication) ApplyDriftResolution(ctx context.Context, id int64, r service.DriftResolution) error {
	if err := a.RecordMilestoneHead(ctx, id, a.head); err != nil {
		return err
	}
	return a.Application.ApplyDriftResolution(ctx, id, r)
}

func TestMilestoneReconcileStaleRecordHint(t *testing.T) {
	t.Parallel()
	e := newDriftEnv(t)
	opts := e.options()
	input := opts.DriftInput
	opts.DriftInput = func(ctx context.Context, milestoneID int64) (drift.Input, error) {
		in, err := input(ctx, milestoneID)
		in.Service = racedApplication{Application: e.svc, head: e.base}
		return in, err
	}
	res := callTool(t, connect(t, e.svc, "dev", opts), "milestone_reconcile", map[string]any{"milestone_id": "M-1", "accept": true})
	if !res.IsError {
		t.Fatalf("milestone_reconcile succeeded: %+v", res)
	}
	raw, err := json.Marshal(res.Content)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, "changed since the drift was checked") || !strings.Contains(text, "nothing was changed") ||
		strings.Contains(text, "slug") {
		t.Errorf("error = %s", text)
	}
}
