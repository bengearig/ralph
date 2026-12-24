package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// planEnv is an initialised project with its captured output.
type planEnv struct {
	t      *testing.T
	rt     Runtime
	out    *bytes.Buffer
	errOut *bytes.Buffer
}

func newPlanEnv(t *testing.T) *planEnv {
	t.Helper()
	rt, out, errOut := testRuntime(t)
	initProject(t, rt)
	return &planEnv{t: t, rt: rt, out: out, errOut: errOut}
}

// run executes args with fresh output buffers and returns standard output.
func (e *planEnv) run(args ...string) (string, error) {
	e.t.Helper()
	e.out.Reset()
	e.errOut.Reset()
	err := Execute(context.Background(), e.rt, args)
	return e.out.String(), err
}

func (e *planEnv) mustRun(args ...string) string {
	e.t.Helper()
	out, err := e.run(args...)
	if err != nil {
		e.t.Fatalf("%v: %v", args, err)
	}
	return out
}

func (e *planEnv) mustJSON(into any, args ...string) {
	e.t.Helper()
	out := e.mustRun(append(args, "--json")...)
	reflect.ValueOf(into).Elem().SetZero()
	if err := json.Unmarshal([]byte(out), into); err != nil {
		e.t.Fatalf("%v: invalid JSON %q: %v", args, out, err)
	}
}

// service opens the project's service for setup that has no command yet.
func (e *planEnv) service() *service.Service {
	e.t.Helper()
	a, err := openApp(context.Background(), e.rt, globalFlags(e.t, e.rt))
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() {
		if err := a.Close(); err != nil {
			e.t.Error(err)
		}
	})
	return a.local.svc
}

func TestInitiativeLifecycle(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)

	out := e.mustRun("initiative", "create", "Ship it", "--brief", "the brief")
	for _, want := range []string{"I-1", "Ship it"} {
		if !strings.Contains(out, want) {
			t.Errorf("create output %q lacks %q", out, want)
		}
	}
	var created service.InitiativeView
	e.mustJSON(&created, "initiative", "create", "Second", "--slug", "second")
	if created.ID != "I-2" || created.Title != "Second" || created.Slug != "second" {
		t.Errorf("created = %+v", created)
	}

	var list []service.InitiativeView
	e.mustJSON(&list, "initiative", "list")
	if len(list) != 2 || list[0].ID != "I-1" || list[1].ID != "I-2" {
		t.Errorf("list = %+v", list)
	}
	if out := e.mustRun("initiative", "list"); !strings.Contains(out, "Ship it") || !strings.Contains(out, "I-2") {
		t.Errorf("list output = %q", out)
	}

	e.mustRun("milestone", "create", "I-1", "First milestone")
	out = e.mustRun("initiative", "show", "i-1")
	for _, want := range []string{"Ship it", "the brief", "First milestone", "M-1"} {
		if !strings.Contains(out, want) {
			t.Errorf("show output %q lacks %q", out, want)
		}
	}
	var detail struct {
		service.InitiativeView
		Status service.InitiativeStatus `json:"status"`
	}
	e.mustJSON(&detail, "initiative", "show", "1")
	if detail.ID != "I-1" || detail.Title != "Ship it" || len(detail.Status.Milestones) != 1 || detail.Status.Milestones[0].ID != "M-1" {
		t.Errorf("detail = %+v", detail)
	}

	var updated service.InitiativeView
	e.mustJSON(&updated, "initiative", "update", "I-1", "--title", "Ship it now", "--brief", "new brief")
	if updated.ID != "I-1" || updated.Title != "Ship it now" || updated.Brief != "new brief" {
		t.Errorf("updated = %+v", updated)
	}
	e.mustJSON(&updated, "initiative", "update", "I-1", "--title", "Ship it later")
	if updated.Title != "Ship it later" || updated.Brief != "new brief" {
		t.Errorf("update without --brief changed the brief: %+v", updated)
	}
	if _, err := e.run("initiative", "update", "I-1"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("update without flags: err = %v, want ErrInvalid", err)
	}

	var archived service.InitiativeView
	e.mustJSON(&archived, "initiative", "archive", "I-1", "--promote", "none")
	if archived.ID != "I-1" || archived.Title != "Ship it later" || archived.ArchivedAt == "" {
		t.Errorf("archived = %+v", archived)
	}
	e.mustJSON(&list, "initiative", "list")
	if len(list) != 1 || list[0].ID != "I-2" {
		t.Errorf("list after archive = %+v, want only I-2", list)
	}
	e.mustJSON(&list, "initiative", "list", "--archived")
	if len(list) != 2 {
		t.Errorf("list --archived = %+v, want both", list)
	}
	var unarchived service.InitiativeView
	e.mustJSON(&unarchived, "initiative", "unarchive", "I-1")
	if unarchived.ID != "I-1" || unarchived.Title != "Ship it later" || unarchived.ArchivedAt != "" {
		t.Errorf("unarchived = %+v", unarchived)
	}
	if e.errOut.Len() != 0 {
		t.Errorf("stderr = %q, want empty", e.errOut.String())
	}
}

func TestInitiativeArchivePromote(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Docs")
	svc := e.service()
	for _, title := range []string{"Design A", "Notes B"} {
		if _, err := svc.CreateDocument(context.Background(), service.DocumentInput{
			InitiativeID: 1, Kind: domain.DocDesign, Title: title, Body: "body",
		}); err != nil {
			t.Fatal(err)
		}
	}

	_, err := e.run("initiative", "archive", "I-1")
	if !errors.Is(err, service.ErrDocumentChoiceRequired) {
		t.Fatalf("err = %v, want ErrDocumentChoiceRequired", err)
	}
	for _, want := range []string{"D-1", "D-2", "Design A", "Notes B"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}

	var v service.InitiativeView
	e.mustJSON(&v, "initiative", "archive", "I-1", "--promote", "D-1")
	if len(v.PromotedDocuments) != 1 || v.PromotedDocuments[0] != "D-1" {
		t.Errorf("promoted = %v, want [D-1]", v.PromotedDocuments)
	}

	if _, err := e.run("initiative", "archive", "I-1", "--promote", "all,D-1"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("mixed choice: err = %v, want ErrInvalid", err)
	}
}

func TestInitiativeBriefFile(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	if err := os.WriteFile(filepath.Join(e.rt.WorkDir, "brief.md"), []byte("from a file\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var v service.InitiativeView
	e.mustJSON(&v, "initiative", "create", "File", "--brief-file", "brief.md")
	if v.Brief != "from a file" {
		t.Errorf("brief = %q", v.Brief)
	}

	e.rt.In = strings.NewReader("from stdin")
	e.mustJSON(&v, "initiative", "create", "Stdin", "--brief-file", "-")
	if v.Brief != "from stdin" {
		t.Errorf("brief = %q", v.Brief)
	}

	e.rt.In = strings.NewReader("updated from stdin")
	e.mustJSON(&v, "initiative", "update", "I-1", "--brief-file", "-")
	if v.Brief != "updated from stdin" || v.Title != "File" {
		t.Errorf("updated = %+v", v)
	}

	_, err := e.run("initiative", "create", "Both", "--brief", "x", "--brief-file", "brief.md")
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "--brief-file") {
		t.Errorf("err = %v, want a usage error", err)
	}
	if _, err := e.run("initiative", "create", "Missing", "--brief-file", "absent.md"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing file: err = %v, want ErrNotExist", err)
	}
	var list []service.InitiativeView
	e.mustJSON(&list, "initiative", "list")
	if len(list) != 2 {
		t.Errorf("list = %+v, want the two created initiatives only", list)
	}
}

func TestCommandsNeedProject(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t)
	for _, args := range [][]string{{"initiative", "list"}, {"milestone", "list"}} {
		err := Execute(context.Background(), rt, args)
		if !errors.Is(err, store.ErrNotFound) || !strings.Contains(err.Error(), "init") {
			t.Errorf("%v: err = %v, want ErrNotFound with the init hint", args, err)
		}
	}
}

func initiativeStatusEnv(t *testing.T) *planEnv {
	t.Helper()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Ship it", "--brief", "the brief")
	e.mustRun("milestone", "create", "I-1", "First milestone")
	e.mustRun("milestone", "create", "I-1", "Second milestone")
	e.mustRun("task", "create", "M-1", "Done task", "--description", "d", "--criteria", "c")
	e.mustRun("task", "create", "M-2", "Todo task", "--description", "d", "--criteria", "c")
	e.mustRun("task", "status", "T-1", "TODO")
	e.mustRun("task", "status", "T-2", "TODO")
	e.mustRun("task", "status", "T-1", "IN_PROGRESS")
	e.mustRun("task", "status", "T-1", "DONE")
	e.mustRun("doc", "create", "Design", "--kind", "design", "--initiative", "I-1", "--body", "b")
	e.mustRun("doc", "archive", "D-1")
	return e
}

func TestInitiativeShowJSONStatus(t *testing.T) {
	t.Parallel()
	e := initiativeStatusEnv(t)
	var top map[string]json.RawMessage
	e.mustJSON(&top, "initiative", "show", "I-1")
	for _, key := range []string{"task_counts", "milestones"} {
		if _, ok := top[key]; ok {
			t.Errorf("top-level key %q present", key)
		}
	}
	var detail struct {
		ID     string `json:"id"`
		Status struct {
			ID         string                  `json:"id"`
			Title      string                  `json:"title"`
			TaskCounts map[string]int          `json:"task_counts"`
			Milestones []service.MilestoneView `json:"milestones"`
			Documents  int                     `json:"documents"`
		} `json:"status"`
	}
	e.mustJSON(&detail, "initiative", "show", "I-1")
	st := detail.Status
	if detail.ID != "I-1" || st.ID != "I-1" || st.Title != "Ship it" {
		t.Errorf("detail = %+v", detail)
	}
	if want := map[string]int{"DONE": 1, "TODO": 1}; !reflect.DeepEqual(st.TaskCounts, want) {
		t.Errorf("task_counts = %v, want %v", st.TaskCounts, want)
	}
	if len(st.Milestones) != 2 || st.Milestones[0].ID != "M-1" || st.Milestones[0].Title != "First milestone" ||
		st.Milestones[0].TaskCounts["DONE"] != 1 || st.Milestones[1].ID != "M-2" || st.Milestones[1].TaskCounts["TODO"] != 1 {
		t.Errorf("milestones = %+v", st.Milestones)
	}
	if st.Documents != 1 {
		t.Errorf("documents = %d, want 1", st.Documents)
	}
}

func TestInitiativeShowText(t *testing.T) {
	t.Parallel()
	e := initiativeStatusEnv(t)
	out := e.mustRun("initiative", "show", "I-1")
	for _, want := range []string{"Ship it", "the brief", "Tasks", "DONE", "TODO", "Milestones:", "First milestone", "Second milestone"} {
		if !strings.Contains(out, want) {
			t.Errorf("show output %q lacks %q", out, want)
		}
	}
}

func TestInitiativeCreateAndUpdateFlags(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	var v service.InitiativeView
	e.mustJSON(&v, "initiative", "create", "Alpha", "--parent-card", "PROJ-123", "--sprint", "Sprint 42")
	if v.ParentCard != "PROJ-123" || v.Sprint != "Sprint 42" {
		t.Fatalf("created = %q, %q", v.ParentCard, v.Sprint)
	}

	e.mustJSON(&v, "initiative", "update", "I-1", "--sprint", "Sprint 43")
	if v.ParentCard != "PROJ-123" || v.Sprint != "Sprint 43" {
		t.Errorf("update of the sprint only = %q, %q", v.ParentCard, v.Sprint)
	}
	e.mustJSON(&v, "initiative", "update", "I-1", "--title", "Beta")
	if v.ParentCard != "PROJ-123" || v.Sprint != "Sprint 43" {
		t.Errorf("update leaving both alone = %q, %q", v.ParentCard, v.Sprint)
	}
	e.mustJSON(&v, "initiative", "update", "I-1", "--parent-card", "", "--sprint", "")
	if v.ParentCard != "" || v.Sprint != "" {
		t.Errorf("update with empty values = %q, %q, want cleared", v.ParentCard, v.Sprint)
	}

	out := e.mustRun("initiative", "update", "I-1", "--parent-card", "A_B-9")
	if !strings.Contains(out, "parent card: A_B-9") {
		t.Errorf("update output %q lacks the parent card", out)
	}
	if _, err := e.run("initiative", "update", "I-1", "--parent-card", "proj-1"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("bad parent card: err = %v, want ErrInvalid", err)
	}
	if _, err := e.run("initiative", "update", "I-1"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("update with no flags: err = %v, want ErrInvalid", err)
	}
}

func TestInitiativeShowPrintsParentCardAndSprint(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Plain")
	e.mustRun("initiative", "create", "Set", "--parent-card", "PROJ-123", "--sprint", "Sprint 42")

	plain := e.mustRun("initiative", "show", "I-1")
	if strings.Contains(plain, "parent card:") || strings.Contains(plain, "sprint:") {
		t.Errorf("show of an initiative without them prints %q", plain)
	}
	set := e.mustRun("initiative", "show", "I-2")
	for _, want := range []string{"parent card: PROJ-123", "sprint: Sprint 42"} {
		if !strings.Contains(set, want) {
			t.Errorf("show output %q lacks %q", set, want)
		}
	}

	var d struct {
		ParentCard string `json:"parent_card"`
		Sprint     string `json:"sprint"`
	}
	e.mustJSON(&d, "initiative", "show", "I-2")
	if d.ParentCard != "PROJ-123" || d.Sprint != "Sprint 42" {
		t.Errorf("json = %+v", d)
	}
	var top map[string]json.RawMessage
	e.mustJSON(&top, "initiative", "show", "I-1")
	for _, key := range []string{"parent_card", "sprint"} {
		if _, ok := top[key]; ok {
			t.Errorf("json of an initiative without them has %q", key)
		}
	}
}

func TestInitiativeShowPrintsBranch(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Plain")
	e.mustRun("initiative", "create", "Branched")
	g := domain.InitiativeGit{Branch: "ralph/initiative/branched", BaseCommit: strings.Repeat("a", 40)}
	if err := e.service().RecordInitiativeGit(t.Context(), 2, g); err != nil {
		t.Fatal(err)
	}

	if plain := e.mustRun("initiative", "show", "I-1"); strings.Contains(plain, "Branch") {
		t.Errorf("show of an initiative without a branch prints %q", plain)
	}
	if out := e.mustRun("initiative", "show", "I-2"); !strings.Contains(out, g.Branch) || !strings.Contains(out, "Branch") {
		t.Errorf("show output %q lacks the branch", out)
	}

	var d struct {
		Branch string `json:"branch"`
	}
	e.mustJSON(&d, "initiative", "show", "I-2")
	if d.Branch != g.Branch {
		t.Errorf("json branch = %q, want %q", d.Branch, g.Branch)
	}
	var top map[string]json.RawMessage
	e.mustJSON(&top, "initiative", "show", "I-1")
	if _, ok := top["branch"]; ok {
		t.Error("json of an initiative without a branch has the branch key")
	}
}
