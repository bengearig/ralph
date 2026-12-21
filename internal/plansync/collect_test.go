package plansync

import (
	"bytes"
	"database/sql"
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
	"github.com/bengearig/ralph/internal/taskmanager"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

var (
	branchName = "ralph/M-1-first"
	baseCommit = strings.Repeat("1a", 20)
	headCommit = strings.Repeat("2b", 20)
	taskCommit = strings.Repeat("3c", 20)
	mergedAt   = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
)

// fixture is a plan that holds every kind of resource, built through the
// service, over a real SQLite store.
type fixture struct {
	st        *sqlite.Store
	path      string
	svc       *service.Service
	projectID int64
	storeID   string

	main, docs domain.Repository

	initiative, archived, hidden int64
	first, second, docsMilestone int64
	taskA, taskB, taskC, oneOff  int64
	note, initDoc, projectDoc    int64
}

// must returns v, and panics when err is not nil, which fails the test.
func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func idOf(kind domain.Kind, display string) int64 {
	return must(domain.ParseID(kind, display))
}

var displayID = regexp.MustCompile(`\b[IMTDN]-[0-9]+\b`)

func displayNumber(d string) int {
	return must(strconv.Atoi(d[strings.LastIndexByte(d, '-')+1:]))
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := t.Context()
	f := &fixture{path: filepath.Join(t.TempDir(), "ralph.db")}
	f.st = must(sqlite.Open(ctx, f.path, sqlite.WithoutSync()))
	t.Cleanup(func() { _ = f.st.Close() })

	p := domain.Project{Slug: "plan", Name: "Plan"}
	ok(t, f.st.CreateProject(ctx, &p))
	f.projectID = p.ID
	f.storeID = must(store.EnsureStoreID(ctx, f.st))
	f.svc = must(service.New(f.st, service.Options{ProjectID: p.ID}))

	repo := func(name string, primary bool) domain.Repository {
		v := must(f.svc.AddRepository(ctx, service.RepositoryInput{Name: name, RemoteURL: "https://example.com/" + name + ".git", Primary: primary}))
		return must(f.st.GetRepository(ctx, idOf(domain.KindRepository, v.ID)))
	}
	f.main, f.docs = repo("main-repo", true), repo("docs-repo", false)

	issue := issuetracker.Issue{
		Ref:   issuetracker.Ref{Provider: "github", Namespace: "acme", Repository: "widgets", Number: 12},
		Title: "Share plans", Body: "Between clones.", URL: "https://github.com/acme/widgets/issues/12", Revision: "r1",
	}
	iv := must(f.svc.CreateInitiativeFromIssue(ctx, issue))
	f.initiative = idOf(domain.KindInitiative, iv.ID)

	ms := func(title string, in int64, deps ...int64) int64 {
		v := must(f.svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: in, Title: title, Description: "About " + title, DependsOn: deps}))
		return idOf(domain.KindMilestone, v.ID)
	}
	f.first = ms("First", f.initiative)
	f.second = ms("Second", f.initiative, f.first)
	f.docsMilestone = ms("Docs", f.initiative)
	m := must(f.st.GetMilestone(ctx, f.docsMilestone))
	m.RepositoryID = &f.docs.ID
	ok(t, f.st.UpdateMilestone(ctx, &m))

	ok(t, f.svc.RecordMilestoneGit(ctx, f.first, domain.MilestoneGit{Branch: branchName, BaseCommit: baseCommit, HeadCommit: headCommit}))
	ok(t, f.svc.RecordMilestonePullRequest(ctx, f.first, domain.PullRequestRecord{Provider: "github", Namespace: "acme", Repository: "widgets", Number: 7}))
	must(f.svc.RecordMilestoneMerged(ctx, f.first, mergedAt))

	task := func(title string, mid int64) int64 {
		v := must(f.svc.CreateTask(ctx, service.TaskInput{MilestoneID: mid, Title: title, Description: "Do " + title, AcceptanceCriteria: "Done " + title}))
		return idOf(domain.KindTask, v.ID)
	}
	f.taskA, f.taskB = task("Task A", f.first), task("Task B", f.first)
	f.taskC = task("Task C", f.second)
	must(f.svc.SetTaskStatus(ctx, f.taskA, domain.StatusTodo, ""))
	ok(t, f.svc.RecordTaskCommit(ctx, f.taskA, taskCommit))
	must(f.svc.AddTaskNote(ctx, f.taskA, domain.NoteGeneral, "A first note"))
	tv := must(f.svc.AddTaskNote(ctx, f.taskA, domain.NoteIteration, "A second note"))
	f.note = idOf(domain.KindNote, tv.Notes[len(tv.Notes)-1].ID)
	must(f.svc.AddTaskNote(ctx, f.taskB, domain.NoteKickback, "B note"))

	doc := must(f.svc.CreateDocument(ctx, service.DocumentInput{InitiativeID: f.initiative, Kind: domain.DocDecision, Title: "Initiative decision", Body: "Why."}))
	f.initDoc = idOf(domain.KindDocument, doc.ID)
	promoted := must(f.svc.CreateDocument(ctx, service.DocumentInput{InitiativeID: f.initiative, Kind: domain.DocDesign, Title: "Promoted design", Body: "How."}))
	must(f.svc.PromoteDocument(ctx, idOf(domain.KindDocument, promoted.ID), ""))
	f.projectDoc = idOf(domain.KindDocument, promoted.ID)
	must(f.svc.CreateDocument(ctx, service.DocumentInput{Kind: domain.DocReference, Title: "Project reference", Body: "Everywhere."}))

	ov := must(f.svc.CreateOneOff(ctx, service.OneOffInput{Title: "One off", Description: "Quick", AcceptanceCriteria: "Quickly"}))
	f.oneOff = idOf(domain.KindTask, ov.ID)
	om := must(f.st.GetTask(ctx, f.oneOff))
	hm := must(f.st.GetMilestone(ctx, om.MilestoneID))
	f.hidden = hm.InitiativeID

	av := must(f.svc.CreateInitiative(ctx, service.InitiativeInput{Title: "Archived", Brief: "Old."}))
	f.archived = idOf(domain.KindInitiative, av.ID)
	must(f.svc.ArchiveInitiative(ctx, f.archived, service.DocumentChoice{None: true}))

	for _, r := range []taskmanager.Record{
		{Kind: domain.KindTask, EntityID: f.taskA, Provider: "jira", Key: "RAL-1", URL: "https://jira.example/RAL-1", ParentKey: "RAL-0", ContentHash: "hash-1", LastError: "boom", AttemptedAt: mergedAt, SyncedAt: mergedAt},
		{Kind: domain.KindMilestone, EntityID: f.first, Provider: "jira", Key: "RAL-2"},
		{Kind: domain.KindInitiative, EntityID: f.initiative, Provider: "trello", Key: "abc"},
		{Kind: domain.KindTask, EntityID: f.taskB, Provider: "jira", AttemptedAt: mergedAt},
	} {
		ok(t, f.st.SaveCard(ctx, r))
	}
	return f
}

func (f *fixture) collect(t *testing.T) planfile.Plan {
	t.Helper()
	return must(Collect(t.Context(), f.st, f.projectID))
}

func (f *fixture) stable(t *testing.T, kind domain.Kind, id int64) string {
	t.Helper()
	ctx := t.Context()
	switch kind {
	case domain.KindInitiative:
		return must(f.st.GetInitiative(ctx, id)).StableID
	case domain.KindMilestone:
		return must(f.st.GetMilestone(ctx, id)).StableID
	case domain.KindTask:
		return must(f.st.GetTask(ctx, id)).StableID
	case domain.KindNote:
		return must(f.st.GetTaskNote(ctx, id)).StableID
	case domain.KindDocument:
		return must(f.st.GetDocument(ctx, id)).StableID
	}
	t.Fatalf("no stable ID for %s", kind)
	return ""
}

// records decodes the plan, keyed by kind and key.
func records(t *testing.T, p planfile.Plan) map[planfile.Kind]map[string]planfile.Record {
	t.Helper()
	out := map[planfile.Kind]map[string]planfile.Record{}
	for _, file := range p.Files {
		r, err := planfile.DecodeFile(file)
		if err != nil {
			t.Fatalf("DecodeFile %s: %v", file.Path, err)
		}
		if out[file.Kind] == nil {
			out[file.Kind] = map[string]planfile.Record{}
		}
		out[file.Kind][file.Key] = r
	}
	return out
}

func get[T planfile.Record](t *testing.T, recs map[planfile.Kind]map[string]planfile.Record, kind planfile.Kind, key string) T {
	t.Helper()
	r, found := recs[kind][key]
	if !found {
		t.Fatalf("no %s file with key %s", kind, key)
	}
	v, isType := r.(T)
	if !isType {
		t.Fatalf("%s file %s decoded as %T", kind, key, r)
	}
	return v
}

func TestCollectEveryKind(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	plan := f.collect(t)
	recs := records(t, plan)

	counts := map[planfile.Kind]int{}
	for _, file := range plan.Files {
		counts[file.Kind]++
	}
	want := map[planfile.Kind]int{
		planfile.KindInitiative: 3, planfile.KindMilestone: 4, planfile.KindTask: 4, planfile.KindNote: 3,
		planfile.KindDocument: 3, planfile.KindCard: 3, planfile.KindSource: 1, planfile.KindIDs: 1,
	}
	for k, n := range want {
		if counts[k] != n {
			t.Errorf("%s files = %d, want %d", k, counts[k], n)
		}
	}
	if len(counts) != len(want) {
		t.Errorf("kinds = %v, want %v", counts, want)
	}

	init := get[planfile.Initiative](t, recs, planfile.KindInitiative, f.stable(t, domain.KindInitiative, f.initiative))
	if init.Title != "Share plans" || !strings.Contains(init.Brief, "Between clones.") || init.Implicit || !init.ArchivedAt.IsZero() || init.CreatedAt.IsZero() {
		t.Errorf("initiative = %+v", init)
	}

	first := get[planfile.Milestone](t, recs, planfile.KindMilestone, f.stable(t, domain.KindMilestone, f.first))
	wantPR := planfile.PullRequest{Provider: "github", Namespace: "acme", Repository: "widgets", Number: 7}
	if first.Initiative != init.StableID || first.PullRequest != wantPR || !first.MergedAt.Equal(mergedAt) || first.Position != 1 || first.Description != "About First" {
		t.Errorf("first milestone = %+v", first)
	}
	second := get[planfile.Milestone](t, recs, planfile.KindMilestone, f.stable(t, domain.KindMilestone, f.second))
	if !slices.Equal(second.DependsOn, []string{first.StableID}) || second.Initiative != init.StableID {
		t.Errorf("second milestone = %+v, want it to depend on %s", second, first.StableID)
	}

	taskA := get[planfile.Task](t, recs, planfile.KindTask, f.stable(t, domain.KindTask, f.taskA))
	if taskA.Milestone != first.StableID || taskA.Status != domain.StatusTodo || taskA.Title != "Task A" || taskA.Description != "Do Task A" || taskA.AcceptanceCriteria != "Done Task A" {
		t.Errorf("task A = %+v", taskA)
	}
	note := get[planfile.Note](t, recs, planfile.KindNote, f.stable(t, domain.KindNote, f.note))
	if note.Task != taskA.StableID || note.NoteKind != domain.NoteIteration || note.Text != "A second note" {
		t.Errorf("note = %+v", note)
	}

	initDoc := get[planfile.Document](t, recs, planfile.KindDocument, f.stable(t, domain.KindDocument, f.initDoc))
	if initDoc.Initiative != init.StableID || initDoc.OriginInitiative != "" || initDoc.DocKind != domain.DocDecision || initDoc.Body != "Why." {
		t.Errorf("initiative document = %+v", initDoc)
	}
	projectDoc := get[planfile.Document](t, recs, planfile.KindDocument, f.stable(t, domain.KindDocument, f.projectDoc))
	if projectDoc.Initiative != "" || projectDoc.OriginInitiative != init.StableID {
		t.Errorf("promoted document = %+v, want project scope with origin %s", projectDoc, init.StableID)
	}

	src := get[planfile.Source](t, recs, planfile.KindSource, init.StableID)
	if src.Provider != "github" || src.Namespace != "acme" || src.Repository != "widgets" || src.IssueNumber != 12 || src.Revision != "r1" || src.SnapshotHash == "" || src.CheckedAt.IsZero() {
		t.Errorf("source = %+v", src)
	}

	card := get[planfile.Card](t, recs, planfile.KindCard, "task-"+taskA.StableID+"-jira")
	if card.Owner != taskA.StableID || card.CardKey != "RAL-1" || card.URL != "https://jira.example/RAL-1" || card.ParentKey != "RAL-0" || card.CardKind != "task" {
		t.Errorf("task card = %+v", card)
	}
	get[planfile.Card](t, recs, planfile.KindCard, "milestone-"+first.StableID+"-jira")
	get[planfile.Card](t, recs, planfile.KindCard, "initiative-"+init.StableID+"-trello")
	if _, found := recs[planfile.KindCard]["task-"+f.stable(t, domain.KindTask, f.taskB)+"-jira"]; found {
		t.Error("a card reservation without a key was exported")
	}

	display := displayID
	for _, file := range plan.Files {
		if file.Kind == planfile.KindIDs {
			continue
		}
		if m := display.FindString(string(file.Data)); m != "" {
			t.Errorf("%s holds the display ID %q:\n%s", file.Path, m, file.Data)
		}
	}
}

func TestCollectIDFile(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	plan := f.collect(t)
	recs := records(t, plan)
	if len(recs[planfile.KindIDs]) != 1 {
		t.Fatalf("ID files = %d, want 1", len(recs[planfile.KindIDs]))
	}
	ids := get[planfile.IDFile](t, recs, planfile.KindIDs, f.storeID)
	if ids.Store != f.storeID {
		t.Fatalf("ID file store = %q, want %q", ids.Store, f.storeID)
	}

	want := map[planfile.IDEntry]bool{}
	add := func(pk planfile.Kind, k domain.Kind, id int64) {
		want[planfile.IDEntry{Kind: pk, Display: domain.FormatID(k, id), StableID: f.stable(t, k, id)}] = true
	}
	ctx := t.Context()
	inits := must(f.st.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: f.projectID}))
	for _, i := range inits {
		add(planfile.KindInitiative, domain.KindInitiative, i.ID)
	}
	for _, m := range must(f.st.ListMilestones(ctx, store.MilestoneFilter{ProjectID: f.projectID})) {
		add(planfile.KindMilestone, domain.KindMilestone, m.ID)
	}
	for _, task := range must(f.st.ListTasks(ctx, store.TaskFilter{ProjectID: f.projectID})) {
		add(planfile.KindTask, domain.KindTask, task.ID)
		for _, n := range must(f.st.ListTaskNotes(ctx, task.ID)) {
			add(planfile.KindNote, domain.KindNote, n.ID)
		}
	}
	for _, d := range must(f.st.ListDocuments(ctx, store.DocumentFilter{ProjectID: f.projectID})) {
		add(planfile.KindDocument, domain.KindDocument, d.ID)
	}
	if len(ids.Entries) != len(want) {
		t.Errorf("ID file has %d entries, want %d", len(ids.Entries), len(want))
	}
	for _, e := range ids.Entries {
		if !want[e] {
			t.Errorf("unexpected entry %+v", e)
		}
		delete(want, e)
	}
	for e := range want {
		t.Errorf("missing entry %+v", e)
	}
	for _, id := range []int64{f.hidden} {
		e := planfile.IDEntry{Kind: planfile.KindInitiative, Display: domain.FormatID(domain.KindInitiative, id), StableID: f.stable(t, domain.KindInitiative, id)}
		if !slices.Contains(ids.Entries, e) {
			t.Errorf("the one-off's hidden initiative has no entry %+v", e)
		}
	}

	if !slices.IsSortedFunc(ids.Entries, func(a, b planfile.IDEntry) int {
		if c := strings.Compare(string(a.Kind), string(b.Kind)); c != 0 {
			return c
		}
		return displayNumber(a.Display) - displayNumber(b.Display)
	}) {
		t.Errorf("entries are not sorted: %+v", ids.Entries)
	}
}

func TestCollectLeavesOutLocalState(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	const importPath = "notes/local-import-path.md"
	im := domain.Import{ProjectID: f.projectID, Path: importPath, Status: domain.ImportDone, Content: "import-content-marker", ContentHash: "import-hash-marker", Size: 3}
	ok(t, f.st.CreateImport(ctx, &im))
	ok(t, f.st.AddImportLink(ctx, im.ID, f.projectDoc, domain.ImportCreated))

	plan := f.collect(t)
	recs := records(t, plan)
	for _, file := range plan.Files {
		text := string(file.Data)
		for _, secret := range []string{branchName, baseCommit, headCommit, taskCommit, "hash-1", "boom", importPath, "import-content-marker", "import-hash-marker"} {
			if strings.Contains(text, secret) {
				t.Errorf("%s holds %q:\n%s", file.Path, secret, text)
			}
		}
		for _, key := range []string{"branch", "base_commit", "head_commit", "commit", "content_hash", "last_error", "attempted_at", "synced_at", "updated_at"} {
			if strings.Contains("\n"+text, "\n"+key+":") {
				t.Errorf("%s has the field %q:\n%s", file.Path, key, text)
			}
		}
	}
	if n := len(recs[planfile.KindCard]); n != 3 {
		t.Fatalf("card files = %d, want 3", n)
	}
	card := get[planfile.Card](t, recs, planfile.KindCard, "task-"+f.stable(t, domain.KindTask, f.taskA)+"-jira")
	want := planfile.Card{CardKind: "task", Owner: f.stable(t, domain.KindTask, f.taskA), Provider: "jira", CardKey: "RAL-1", URL: "https://jira.example/RAL-1", ParentKey: "RAL-0"}
	if card != want {
		t.Errorf("card = %+v, want %+v", card, want)
	}
	first := get[planfile.Milestone](t, recs, planfile.KindMilestone, f.stable(t, domain.KindMilestone, f.first))
	if first.PullRequest.Number != 7 || first.MergedAt.IsZero() {
		t.Errorf("the host state of the milestone did not travel: %+v", first)
	}
}

func TestCollectRepositoryName(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	m := must(f.st.GetMilestone(ctx, f.second))
	m.RepositoryID = &f.main.ID
	ok(t, f.st.UpdateMilestone(ctx, &m))

	recs := records(t, f.collect(t))
	for name, c := range map[string]struct {
		id   int64
		want string
	}{
		"none":               {f.first, ""},
		"explicit primary":   {f.second, ""},
		"another repository": {f.docsMilestone, "docs-repo"},
		"one-off, none":      {must(f.st.GetTask(ctx, f.oneOff)).MilestoneID, ""},
	} {
		got := get[planfile.Milestone](t, recs, planfile.KindMilestone, f.stable(t, domain.KindMilestone, c.id)).Repository
		if got != c.want {
			t.Errorf("%s: repository = %q, want %q", name, got, c.want)
		}
	}
}

func TestCollectIncludesImplicitAndArchived(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	must(f.svc.ArchiveDocument(ctx, f.initDoc))
	recs := records(t, f.collect(t))

	hidden := get[planfile.Initiative](t, recs, planfile.KindInitiative, f.stable(t, domain.KindInitiative, f.hidden))
	if !hidden.Implicit {
		t.Errorf("hidden initiative = %+v, want the implicit flag", hidden)
	}
	oneOffTask := must(f.st.GetTask(ctx, f.oneOff))
	milestone := get[planfile.Milestone](t, recs, planfile.KindMilestone, f.stable(t, domain.KindMilestone, oneOffTask.MilestoneID))
	if milestone.Initiative != hidden.StableID {
		t.Errorf("one-off milestone = %+v, want initiative %s", milestone, hidden.StableID)
	}
	task := get[planfile.Task](t, recs, planfile.KindTask, f.stable(t, domain.KindTask, f.oneOff))
	if task.Milestone != milestone.StableID || task.Title != "One off" {
		t.Errorf("one-off task = %+v", task)
	}

	archived := get[planfile.Initiative](t, recs, planfile.KindInitiative, f.stable(t, domain.KindInitiative, f.archived))
	if archived.ArchivedAt.IsZero() || archived.Implicit {
		t.Errorf("archived initiative = %+v", archived)
	}
	doc := get[planfile.Document](t, recs, planfile.KindDocument, f.stable(t, domain.KindDocument, f.initDoc))
	if doc.ArchivedAt.IsZero() {
		t.Errorf("archived document = %+v", doc)
	}
}

func TestCollectOtherProjectsAreLeftOut(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	other := domain.Project{Slug: "other", Name: "Other"}
	ok(t, f.st.CreateProject(ctx, &other))
	svc := must(service.New(f.st, service.Options{ProjectID: other.ID}))
	must(svc.CreateInitiative(ctx, service.InitiativeInput{Title: "Elsewhere", Brief: "Not ours."}))
	must(svc.CreateDocument(ctx, service.DocumentInput{Kind: domain.DocNote, Title: "Elsewhere note", Body: "Not ours."}))

	for _, file := range f.collect(t).Files {
		if strings.Contains(string(file.Data), "Not ours.") {
			t.Errorf("%s holds another project's text", file.Path)
		}
	}
}

func TestCollectDeterministic(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, b := f.collect(t), f.collect(t)
	if len(a.Files) != len(b.Files) {
		t.Fatalf("files = %d then %d", len(a.Files), len(b.Files))
	}
	for i := range a.Files {
		x, y := a.Files[i], b.Files[i]
		if x.Kind != y.Kind || x.Key != y.Key || x.Path != y.Path || !bytes.Equal(x.Data, y.Data) {
			t.Errorf("file %d differs: %s and %s", i, x.Path, y.Path)
		}
	}
	for i := 1; i < len(a.Files); i++ {
		if a.Files[i-1].Path == a.Files[i].Path {
			t.Errorf("two files at %s", a.Files[i].Path)
		}
	}
}

func TestCollectUnresolvedReferenceIsAnError(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		damage func(f *fixture) (query string, args []any)
		want   func(f *fixture) []string
	}{
		"milestone repository": {
			func(f *fixture) (string, []any) {
				return `UPDATE milestones SET repository_id = 9999 WHERE id = ?`, []any{f.docsMilestone}
			},
			func(f *fixture) []string {
				return []string{domain.FormatID(domain.KindMilestone, f.docsMilestone), "repository", "R-9999"}
			},
		},
		"milestone dependency": {
			func(f *fixture) (string, []any) {
				return `UPDATE milestone_dependencies SET depends_on_id = 9999 WHERE milestone_id = ?`, []any{f.second}
			},
			func(f *fixture) []string {
				return []string{domain.FormatID(domain.KindMilestone, f.second), "dependency", "M-9999"}
			},
		},
		"document origin": {
			func(f *fixture) (string, []any) {
				return `UPDATE documents SET origin_initiative_id = 9999 WHERE id = ?`, []any{f.projectDoc}
			},
			func(f *fixture) []string {
				return []string{domain.FormatID(domain.KindDocument, f.projectDoc), "origin initiative", "I-9999"}
			},
		},
		"document initiative": {
			func(f *fixture) (string, []any) {
				return `UPDATE documents SET initiative_id = 9999 WHERE id = ?`, []any{f.initDoc}
			},
			func(f *fixture) []string {
				return []string{domain.FormatID(domain.KindDocument, f.initDoc), "initiative", "I-9999"}
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			db, err := sql.Open("sqlite", "file:"+f.path+"?_pragma=busy_timeout(5000)")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			q, args := c.damage(f)
			if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
				t.Fatal(err)
			}
			_, err = Collect(t.Context(), f.st, f.projectID)
			if !errors.Is(err, ErrUnresolved) {
				t.Fatalf("Collect error = %v, want %v", err, ErrUnresolved)
			}
			for _, part := range c.want(f) {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q does not name %q", err, part)
				}
			}
		})
	}
}

func TestCollectMissingStoreID(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := must(sqlite.Open(ctx, filepath.Join(t.TempDir(), "ralph.db"), sqlite.WithoutSync()))
	t.Cleanup(func() { _ = st.Close() })
	p := domain.Project{Slug: "plan", Name: "Plan"}
	ok(t, st.CreateProject(ctx, &p))
	svc := must(service.New(st, service.Options{ProjectID: p.ID}))
	must(svc.CreateInitiative(ctx, service.InitiativeInput{Title: "Lonely", Brief: "No identifier."}))

	plan, err := Collect(ctx, st, p.ID)
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Collect error = %v, want %v", err, store.ErrNotFound)
	}
	if len(plan.Files) != 0 {
		t.Errorf("Collect returned %d files with its error", len(plan.Files))
	}
	if _, err := store.StoreID(ctx, st); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Collect created a store identifier: %v", err)
	}
}
