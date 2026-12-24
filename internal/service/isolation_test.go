package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed/fake"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/planfile"
	"github.com/bengearig/ralph/internal/processor"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/postgres"
	"github.com/bengearig/ralph/internal/store/postgres/postgrestest"
	"github.com/bengearig/ralph/internal/webhook"
)

const sharedImportPath = "notes/shared.md"

var sharedIssue = issuetracker.Ref{Provider: "github", Namespace: "acme", Repository: "widgets", Number: 1}

// tenant is one project of a shared database, everything in it carrying its
// marker and otherwise named as the other project's.
type tenant struct {
	svc    *Service
	marker string

	initiative, milestone, task, note, initDoc, projectDoc, repo int64
	issueInitiative, oneOff, oneOffInitiative                    int64
	event, delivery, job                                         int64
}

func openPostgresStore(t *testing.T) store.Store {
	t.Helper()
	url, schema := migratedSchema(t)
	return openSchema(t, url, schema)
}

func migratedSchema(t *testing.T) (url, schema string) {
	t.Helper()
	url, schema = postgrestest.Schema(t)
	_, err := postgres.Migrate(t.Context(), url, postgres.WithSchema(schema),
		postgres.WithMaxConns(postgrestest.MaxConns), postgres.WithLockTimeout(postgrestest.MigrateLockTimeout))
	mustCreate(t, err)
	return url, schema
}

func openSchema(t *testing.T, url, schema string, more ...postgres.Option) store.Store {
	t.Helper()
	opts := append([]postgres.Option{postgres.WithSchema(schema), postgres.WithMaxConns(postgrestest.MaxConns)}, more...)
	st, err := postgres.Open(t.Context(), url, opts...)
	mustCreate(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func numericID(t *testing.T, kind domain.Kind, display string) int64 {
	t.Helper()
	id, err := domain.ParseID(kind, display)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func seedTenant(t *testing.T, st store.Store, ix *search.Index, marker string) *tenant {
	t.Helper()
	ctx := t.Context()
	p := domain.Project{Slug: "project-" + marker, Name: "Project " + marker}
	mustCreate(t, st.CreateProject(ctx, &p))
	primary := domain.Repository{ProjectID: p.ID, Name: "shared", BaseBranch: "main"}
	mustCreate(t, st.CreateRepository(ctx, &primary))
	svc, err := New(st, Options{
		ProjectID: p.ID, Index: ix, CardProvider: testProvider, CardKinds: []string{"initiative", "milestone", "task"},
	})
	mustCreate(t, err)
	n := &tenant{svc: svc, marker: marker}
	title, body := "Shared "+marker, "zebra "+marker

	i, err := svc.CreateInitiative(ctx, InitiativeInput{Title: title, Slug: "shared", Brief: body})
	mustCreate(t, err)
	n.initiative = numericID(t, domain.KindInitiative, i.ID)
	m, err := svc.CreateMilestone(ctx, MilestoneInput{InitiativeID: n.initiative, Title: title, Slug: "shared", Description: body})
	mustCreate(t, err)
	n.milestone = numericID(t, domain.KindMilestone, m.ID)
	task, err := svc.CreateTask(ctx, TaskInput{MilestoneID: n.milestone, Title: title, Description: body, AcceptanceCriteria: body})
	mustCreate(t, err)
	n.task = numericID(t, domain.KindTask, task.ID)
	_, err = svc.AddTaskNote(ctx, n.task, domain.NoteGeneral, body)
	mustCreate(t, err)
	notes, err := st.ListTaskNotes(ctx, n.task)
	mustCreate(t, err)
	n.note = notes[0].ID
	for _, d := range []struct {
		initiative int64
		id         *int64
	}{{n.initiative, &n.initDoc}, {0, &n.projectDoc}} {
		doc, err := svc.CreateDocument(ctx, DocumentInput{
			InitiativeID: d.initiative, Kind: domain.DocDesign, Title: title, Slug: "shared", Body: body,
		})
		mustCreate(t, err)
		*d.id = numericID(t, domain.KindDocument, doc.ID)
	}
	extra, err := svc.AddRepository(ctx, RepositoryInput{Name: "extra", RemoteURL: "https://example.com/" + marker})
	mustCreate(t, err)
	n.repo = numericID(t, domain.KindRepository, extra.ID)
	_, err = svc.AddRepository(ctx, RepositoryInput{Name: "only-" + marker})
	mustCreate(t, err)

	events, err := st.ListEvents(ctx, p.ID, event.Filter{Limit: 1})
	mustCreate(t, err)
	n.event = events[0].ID
	for _, name := range []string{"shared", "only-" + marker} {
		_, err = svc.AddWebhook(ctx, AddWebhookInput{Name: name, URL: "https://" + marker + ".example.com", SecretEnv: "SECRET"})
		mustCreate(t, err)
		w, err := svc.WebhookByName(ctx, name)
		mustCreate(t, err)
		mustCreate(t, st.SaveWebhookDelivery(ctx, &webhook.Delivery{
			EventID: events[0].ID, SubscriptionID: w.ID, Attempts: 1, LastError: body,
		}))
	}
	deliveries, err := svc.ListWebhookDeliveries(ctx, "shared", false, 1)
	mustCreate(t, err)
	n.delivery = deliveries[0].ID
	job, err := svc.QueueCardSync(ctx, CardSyncInput{InitiativeID: n.initiative})
	mustCreate(t, err)
	n.job = job.ID
	_, err = svc.QueueImports(ctx, []ImportFile{
		{Path: sharedImportPath, Content: body}, {Path: "notes/only-" + marker + ".md", Content: body},
	}, nil)
	mustCreate(t, err)

	issue := issuetracker.Issue{Ref: sharedIssue, Title: title, Body: body, URL: "https://example.com/" + marker}
	linked, err := svc.CreateInitiativeFromIssue(ctx, issue)
	mustCreate(t, err)
	n.issueInitiative = numericID(t, domain.KindInitiative, linked.ID)
	oneOff, err := svc.CreateOneOffFromIssue(ctx, issue)
	mustCreate(t, err)
	n.oneOff = numericID(t, domain.KindTask, oneOff.ID)
	ot, err := st.GetTask(ctx, n.oneOff)
	mustCreate(t, err)
	om, err := st.GetMilestone(ctx, ot.MilestoneID)
	mustCreate(t, err)
	n.oneOffInitiative = om.InitiativeID

	key := strings.ToUpper(marker)
	saveCard(t, st, domain.KindInitiative, n.initiative, key+"-1", "")
	saveCard(t, st, domain.KindMilestone, n.milestone, key+"-2", "")
	saveCard(t, st, domain.KindTask, n.task, key+"-3", "")
	return n
}

// reads returns every read and list of the project, as JSON by name.
func (n *tenant) reads(t *testing.T) map[string]string {
	t.Helper()
	ctx := t.Context()
	s := n.svc
	all := ListOptions{IncludeArchived: true}
	out := map[string]string{}
	add := func(name string, v any, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s of %s: %v", name, n.marker, err)
		}
		data, err := json.Marshal(v)
		mustCreate(t, err)
		out[name] = string(data)
	}
	v1, err := s.GetProject(ctx)
	add("GetProject", v1, err)
	v2, err := s.ListInitiatives(ctx, all)
	add("ListInitiatives", v2, err)
	v3, err := s.GetInitiative(ctx, n.initiative)
	add("GetInitiative", v3, err)
	v4, err := s.ListMilestones(ctx, 0, all)
	add("ListMilestones", v4, err)
	v5, err := s.GetMilestone(ctx, n.milestone)
	add("GetMilestone", v5, err)
	v6, err := s.ListTasks(ctx, TaskFilter{IncludeArchived: true, WithOriginIDs: true})
	add("ListTasks", v6, err)
	v7, err := s.GetTask(ctx, n.task)
	add("GetTask", v7, err)
	v8, err := s.ListDocuments(ctx, DocumentFilter{IncludeArchived: true})
	add("ListDocuments", v8, err)
	v9, err := s.GetDocument(ctx, n.projectDoc)
	add("GetDocument", v9, err)
	v10, err := s.ListWebhooks(ctx)
	add("ListWebhooks", v10, err)
	v11, err := s.ListWebhookDeliveries(ctx, "", false, 0)
	add("ListWebhookDeliveries", v11, err)
	v12, err := s.ListWebhookDeliveries(ctx, "shared", true, 0)
	add("ListWebhookDeliveries by name", v12, err)
	v13, err := s.ListImports(ctx, nil)
	add("ListImports", v13, err)
	v14, err := s.GetImport(ctx, sharedImportPath)
	add("GetImport", v14, err)
	v15, err := s.Status(ctx, 0, all)
	add("Status", v15, err)
	v16, err := s.StatusComment(ctx, n.initiative)
	add("StatusComment", v16, err)
	v17, err := s.SourceInitiatives(ctx, all)
	add("SourceInitiatives", v17, err)
	v18, err := s.SourceOneOffs(ctx)
	add("SourceOneOffs", v18, err)
	v21, err := s.ListOneOffTasks(ctx, all)
	add("ListOneOffTasks", v21, err)
	v19, err := s.CardRequest(ctx, domain.KindTask, n.task)
	v19.Request.StoreID = ""
	add("CardRequest", v19.Request, err)
	v20, err := s.CardKey(ctx, domain.KindTask, n.task)
	add("CardKey", v20, err)
	v22, err := s.ListCardRecords(ctx, "")
	add("ListCardRecords", v22, err)
	v23, err := s.ResourceCardRecords(ctx, domain.KindTask, n.task)
	add("ResourceCardRecords", v23, err)
	v24, err := s.ListEvents(ctx, event.Filter{})
	add("ListEvents", v24, err)
	v25, err := s.GetEvent(ctx, n.event)
	add("GetEvent", v25, err)
	v26, err := s.ListCardJobs(ctx, 0, 0)
	add("ListCardJobs", v26, err)
	v27, err := s.GetCardJob(ctx, n.job)
	add("GetCardJob", v27, err)
	v28, err := s.IndexStatus(ctx)
	add("IndexStatus", v28, err)
	v29, err := s.ListWebhookDeliveriesFrom(ctx, "", false, math.MaxInt64, 0)
	add("ListWebhookDeliveriesFrom", v29, err)
	v30, err := s.ListDocuments(ctx, DocumentFilter{ProjectOnly: true})
	add("ListDocuments of the project", v30, err)
	return out
}

type unreadTracker struct{ issuetracker.Tracker }

// byID returns every operation that names a row, applied to the rows of target.
func byID(t *testing.T, s *Service, target tenant) map[string]func() error {
	t.Helper()
	ctx := t.Context()
	title := "changed"
	now := time.Now()
	tracker := unreadTracker{}
	in, ms, task, doc := target.initiative, target.milestone, target.task, target.initDoc
	iid := domain.FormatID(domain.KindInitiative, in)
	mid := domain.FormatID(domain.KindMilestone, ms)
	tid := domain.FormatID(domain.KindTask, task)
	did := domain.FormatID(domain.KindDocument, doc)
	errOf := func(_ any, err error) error { return err }
	ops := map[string]func() error{
		"GetInitiative":       func() error { return errOf(s.GetInitiative(ctx, in)) },
		"UpdateInitiative":    func() error { return errOf(s.UpdateInitiative(ctx, in, InitiativePatch{Title: &title})) },
		"ArchiveInitiative":   func() error { return errOf(s.ArchiveInitiative(ctx, in, DocumentChoice{All: true})) },
		"UnarchiveInitiative": func() error { return errOf(s.UnarchiveInitiative(ctx, in)) },
		"DeleteInitiative":    func() error { return errOf(s.DeleteInitiative(ctx, in, true)) },
		"GetSource": func() error {
			_, _, err := s.GetSource(ctx, in)
			return err
		},
		"CheckSource":   func() error { return errOf(s.CheckSource(ctx, in, tracker, now)) },
		"AcceptSource":  func() error { return errOf(s.AcceptSource(ctx, in, tracker, now)) },
		"RefreshSource": func() error { return errOf(s.RefreshSource(ctx, in, tracker, now)) },
		"RefreshSourceKeepingBrief": func() error {
			return errOf(s.RefreshSourceKeepingBrief(ctx, in, tracker, now))
		},
		"QueueCardSync": func() error { return errOf(s.QueueCardSync(ctx, CardSyncInput{InitiativeID: in})) },
		"GetCardJob":    func() error { return errOf(s.GetCardJob(ctx, target.job)) },
		"GetEvent":      func() error { return errOf(s.GetEvent(ctx, target.event)) },
		"StatusComment": func() error { return errOf(s.StatusComment(ctx, in)) },
		"Status":        func() error { return errOf(s.Status(ctx, in, ListOptions{})) },
		"ListMilestones": func() error {
			return errOf(s.ListMilestones(ctx, in, ListOptions{}))
		},
		"ListTasks of an initiative": func() error { return errOf(s.ListTasks(ctx, TaskFilter{InitiativeID: in})) },
		"ListDocuments":              func() error { return errOf(s.ListDocuments(ctx, DocumentFilter{InitiativeID: in})) },
		"Search":                     func() error { return errOf(s.Search(ctx, SearchInput{Query: "zebra", InitiativeID: in})) },
		"CreateMilestone": func() error {
			return errOf(s.CreateMilestone(ctx, MilestoneInput{InitiativeID: in, Title: title}))
		},
		"CreateDocument": func() error {
			return errOf(s.CreateDocument(ctx, DocumentInput{InitiativeID: in, Kind: domain.DocDesign, Title: title}))
		},
		"ImportAsNew": func() error {
			return errOf(s.ImportAsNew(ctx, []ImportFile{{Path: "new.md", Content: "x"}},
				AsNewOptions{Kind: domain.DocDesign, InitiativeID: in}))
		},
		"CheckInitiativeWritable": func() error { return s.CheckInitiativeWritable(ctx, in) },
		"RecordInitiativeGit": func() error {
			return s.RecordInitiativeGit(ctx, in, domain.InitiativeGit{})
		},
		"ClearInitiativeGit":         func() error { return s.ClearInitiativeGit(ctx, in) },
		"ResolveSource initiative":   func() error { return errOf(s.ResolveSource(ctx, iid)) },
		"CardRequest of initiative":  func() error { return errOf(s.CardRequest(ctx, domain.KindInitiative, in)) },
		"CardKey of initiative":      func() error { return errOf(s.CardKey(ctx, domain.KindInitiative, in)) },
		"GetMilestone":               func() error { return errOf(s.GetMilestone(ctx, ms)) },
		"UpdateMilestone":            func() error { return errOf(s.UpdateMilestone(ctx, ms, MilestonePatch{Title: &title})) },
		"DeleteMilestone":            func() error { return errOf(s.DeleteMilestone(ctx, ms, true)) },
		"ListTasks of a milestone":   func() error { return errOf(s.ListTasks(ctx, TaskFilter{MilestoneID: ms})) },
		"CreateTask":                 func() error { return errOf(s.CreateTask(ctx, TaskInput{MilestoneID: ms, Title: title})) },
		"NextTask":                   func() error { return errOf(s.NextTask(ctx, ms)) },
		"CheckMilestoneWritable":     func() error { return s.CheckMilestoneWritable(ctx, ms) },
		"RecordMilestoneGit":         func() error { return s.RecordMilestoneGit(ctx, ms, domain.MilestoneGit{}) },
		"RecordMilestoneHead":        func() error { return s.RecordMilestoneHead(ctx, ms, "") },
		"ClearMilestonePullRequest":  func() error { return errOf(s.ClearMilestonePullRequest(ctx, ms)) },
		"RecordMilestoneMerged":      func() error { return errOf(s.RecordMilestoneMerged(ctx, ms, now)) },
		"ResolveWork milestone":      func() error { return errOf(s.ResolveWork(ctx, mid)) },
		"WorkOf":                     func() error { return errOf(s.WorkOf(ctx, ms)) },
		"WorkMilestone":              func() error { return errOf(s.WorkMilestone(ctx, ms)) },
		"WorkMilestones":             func() error { return errOf(s.WorkMilestones(ctx, in, ListOptions{})) },
		"WorkTasks":                  func() error { return errOf(s.WorkTasks(ctx, TaskFilter{MilestoneID: ms})) },
		"MilestoneRepository":        func() error { return errOf(s.MilestoneRepository(ctx, ms)) },
		"InitiativeGit":              func() error { return errOf(s.InitiativeGit(ctx, in)) },
		"MilestoneInitiativeGit":     func() error { return errOf(s.MilestoneInitiativeGit(ctx, ms)) },
		"CardRequest of a milestone": func() error { return errOf(s.CardRequest(ctx, domain.KindMilestone, ms)) },
		"CardKey of a milestone":     func() error { return errOf(s.CardKey(ctx, domain.KindMilestone, ms)) },
		"ImportTask": func() error {
			return errOf(s.ImportTask(ctx, ImportTaskInput{
				MilestoneID: ms, Title: title, Status: domain.StatusProposed, Reason: "x",
			}))
		},
		"RecordMilestonePullRequest": func() error {
			return s.RecordMilestonePullRequest(ctx, ms, domain.PullRequestRecord{
				Provider: "github", Namespace: "acme", Repository: "widgets", Number: 1,
			})
		},
		"PullRequestLink": func() error {
			_, _, err := s.PullRequestLink(ctx, ms)
			return err
		},
		"GetTask":             func() error { return errOf(s.GetTask(ctx, task)) },
		"UpdateTask":          func() error { return errOf(s.UpdateTask(ctx, task, TaskPatch{Title: &title})) },
		"SetTaskStatus":       func() error { return errOf(s.SetTaskStatus(ctx, task, domain.StatusCancelled, "x")) },
		"AddTaskNote":         func() error { return errOf(s.AddTaskNote(ctx, task, domain.NoteGeneral, "x")) },
		"DeleteTask":          func() error { return errOf(s.DeleteTask(ctx, task, true)) },
		"ConvertOneOff":       func() error { return errOf(s.ConvertOneOff(ctx, target.oneOff, ConvertInput{})) },
		"RecordTaskCommit":    func() error { return s.RecordTaskCommit(ctx, task, "") },
		"ReopenTask":          func() error { return errOf(s.ReopenTask(ctx, task, "x")) },
		"ResolveWork task":    func() error { return errOf(s.ResolveWork(ctx, tid)) },
		"ResolveSource task":  func() error { return errOf(s.ResolveSource(ctx, tid)) },
		"CardRequest of task": func() error { return errOf(s.CardRequest(ctx, domain.KindTask, task)) },
		"CardKey of a task":   func() error { return errOf(s.CardKey(ctx, domain.KindTask, task)) },
		"DeleteNote":          func() error { return errOf(s.DeleteNote(ctx, target.note)) },
		"GetDocument":         func() error { return errOf(s.GetDocument(ctx, doc)) },
		"UpdateDocument":      func() error { return errOf(s.UpdateDocument(ctx, doc, DocumentPatch{Title: &title})) },
		"ArchiveDocument":     func() error { return errOf(s.ArchiveDocument(ctx, doc)) },
		"UnarchiveDocument":   func() error { return errOf(s.UnarchiveDocument(ctx, doc)) },
		"PromoteDocument":     func() error { return errOf(s.PromoteDocument(ctx, doc, "")) },
		"ReturnDocument":      func() error { return errOf(s.ReturnDocument(ctx, target.projectDoc, "")) },
		"DeleteDocument":      func() error { return errOf(s.DeleteDocument(ctx, doc)) },
		"ResolveImport link": func() error {
			return errOf(s.ResolveImport(ctx, sharedImportPath, domain.ImportDone, "",
				[]ImportLinkInput{{Document: did, Relation: domain.ImportCreated}}))
		},
		"UpdateRepository": func() error {
			return errOf(s.UpdateRepository(ctx, target.repo, RepositoryPatch{Name: &title}))
		},
		"SetPrimaryRepository": func() error { return errOf(s.SetPrimaryRepository(ctx, target.repo)) },
		"RemoveRepository":     func() error { return s.RemoveRepository(ctx, target.repo) },
	}
	for kind, id := range map[domain.Kind]int64{
		domain.KindInitiative: in, domain.KindMilestone: ms, domain.KindTask: task,
		domain.KindNote: target.note, domain.KindDocument: doc,
	} {
		if kind == domain.KindInitiative || kind == domain.KindMilestone || kind == domain.KindTask {
			ops["ResourceCardRecords "+string(kind)] = func() error { return errOf(s.ResourceCardRecords(ctx, kind, id)) }
		}
		ops["PreviewDelete "+string(kind)] = func() error { return errOf(s.PreviewDelete(ctx, kind, id, true)) }
	}
	return ops
}

var digits = regexp.MustCompile(`[0-9]+`)

// refusals returns the operations that refuse another project's row as they
// refuse a missing one, but not with store.ErrNotFound.
func refusals(t *testing.T, own *tenant, target tenant) map[string]func() error {
	t.Helper()
	ctx := t.Context()
	s := own.svc
	deps := []int64{target.milestone}
	return map[string]func() error{
		"CreateMilestone depending": func() error {
			_, err := s.CreateMilestone(ctx, MilestoneInput{InitiativeID: own.initiative, Title: "x", DependsOn: deps})
			return err
		},
		"UpdateMilestone depending": func() error {
			_, err := s.UpdateMilestone(ctx, own.milestone, MilestonePatch{DependsOn: &deps})
			return err
		},
		"ArchiveInitiative choosing a document": func() error {
			_, err := s.ArchiveInitiative(ctx, own.initiative, DocumentChoice{IDs: []int64{target.initDoc}})
			return err
		},
	}
}

// foreignPlan applies plan changes that name the other project's resources.
func foreignPlan(t *testing.T, st store.Store, a, b *tenant) {
	t.Helper()
	ctx := t.Context()
	task, err := st.GetTask(ctx, b.task)
	mustCreate(t, err)
	milestone, err := st.GetMilestone(ctx, b.milestone)
	mustCreate(t, err)
	initiative, err := st.GetInitiative(ctx, b.initiative)
	mustCreate(t, err)
	doc, err := st.GetDocument(ctx, b.initDoc)
	mustCreate(t, err)
	note, err := st.GetTaskNote(ctx, b.note)
	mustCreate(t, err)
	own, err := st.GetInitiative(ctx, a.initiative)
	mustCreate(t, err)
	id, err := domain.NewStableID()
	mustCreate(t, err)

	add := func(kind planfile.Kind, r planfile.Record, fields ...string) PlanResource {
		return PlanResource{Kind: kind, StableID: id, Action: PlanAdd, Record: r, Fields: fields}
	}
	for name, r := range map[string]PlanResource{
		"update a task": {
			Kind: planfile.KindTask, StableID: task.StableID, Action: PlanUpdate, Fields: []string{"title"},
			Record: planfile.Task{StableID: task.StableID, Title: "changed", Position: 1},
		},
		"add a milestone to an initiative": add(planfile.KindMilestone,
			planfile.Milestone{StableID: id, Initiative: initiative.StableID, Title: "x", Slug: "x"}),
		"add a milestone depending": add(planfile.KindMilestone,
			planfile.Milestone{StableID: id, Initiative: own.StableID, Title: "x", Slug: "x", Position: 1, DependsOn: []string{milestone.StableID}},
			"depends_on"),
		"add a milestone in a repository": add(planfile.KindMilestone,
			planfile.Milestone{StableID: id, Initiative: own.StableID, Title: "x", Slug: "x", Position: 1, Repository: "only-" + b.marker}),
		"add a task to a milestone": add(planfile.KindTask,
			planfile.Task{StableID: id, Milestone: milestone.StableID, Title: "x", Position: 1, Status: domain.StatusProposed}),
		"add a note to a task": add(planfile.KindNote,
			planfile.Note{StableID: id, Task: task.StableID, NoteKind: domain.NoteGeneral, Text: "x"}),
		"add a document to an initiative": add(planfile.KindDocument,
			planfile.Document{StableID: id, Initiative: initiative.StableID, DocKind: domain.DocDesign, Title: "x", Slug: "x"}),
	} {
		if _, err := a.svc.ApplyPlan(ctx, PlanApply{Resources: []PlanResource{r}}); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ApplyPlan to %s of the other project: %v, want store.ErrNotFound", name, err)
		}
	}

	var deletes []PlanResource
	for kind, key := range map[planfile.Kind]string{
		planfile.KindInitiative: initiative.StableID, planfile.KindMilestone: milestone.StableID,
		planfile.KindTask: task.StableID, planfile.KindNote: note.StableID, planfile.KindDocument: doc.StableID,
		planfile.KindSource: initiative.StableID, planfile.KindCard: "task-" + task.StableID + "-" + testProvider,
	} {
		deletes = append(deletes, PlanResource{Kind: kind, StableID: key, Action: PlanDelete})
	}
	res, err := a.svc.ApplyPlan(ctx, PlanApply{Resources: deletes})
	mustCreate(t, err)
	// A delete of what the project does not hold counts as already made.
	for _, done := range res.Applied {
		if done.Ref != "" {
			t.Errorf("ApplyPlan deleted %+v", done)
		}
	}
	if len(res.Refused) != 0 {
		t.Errorf("ApplyPlan refusals name the other project's rows: %+v", res.Refused)
	}
}

type recorder struct{ events []event.Event }

func (r *recorder) Name() string        { return "recorder" }
func (r *recorder) Types() []event.Type { return nil }
func (r *recorder) Handle(_ context.Context, e event.Event) error {
	r.events = append(r.events, e)
	return nil
}

// claims checks that a's processor and card job claims take nothing of b's.
func claims(t *testing.T, st store.Store, a, b *tenant) {
	t.Helper()
	ctx := t.Context()
	seen := &recorder{}
	procs := map[*tenant]*processor.Processor{}
	for _, n := range []*tenant{a, b} {
		p, err := processor.New(processor.Options{
			Store: st, ProjectID: n.svc.projectID, Handlers: []processor.Handler{seen}, Clock: time.Now,
		})
		mustCreate(t, err)
		mustCreate(t, p.Register(ctx))
		procs[n] = p
		title := "Renamed " + n.marker
		_, err = n.svc.UpdateInitiative(ctx, n.initiative, InitiativePatch{Title: &title})
		mustCreate(t, err)
	}
	_, err := procs[a].Once(ctx, processor.PassOptions{})
	mustCreate(t, err)
	if len(seen.events) != 1 || seen.events[0].ProjectID != a.svc.projectID {
		t.Errorf("the processor handled %+v, want its own project's event", seen.events)
	}
	counts, err := st.CountDeliveries(ctx, b.svc.projectID)
	mustCreate(t, err)
	if counts.Queued != 0 {
		t.Errorf("the other project has %d deliveries queued by a pass of another", counts.Queued)
	}
	seen.events = nil
	_, err = procs[b].Once(ctx, processor.PassOptions{})
	mustCreate(t, err)
	if len(seen.events) != 1 || seen.events[0].ProjectID != b.svc.projectID {
		t.Errorf("the other project's processor handled %+v, want the event left for it", seen.events)
	}

	job, ok, err := st.ClaimCardJob(ctx, a.svc.projectID, time.Now(), time.Minute)
	mustCreate(t, err)
	if !ok || job.ID != a.job {
		t.Errorf("claimed card job %d, %t; want %d", job.ID, ok, a.job)
	}
}

func TestProjectsShareADatabaseInIsolation(t *testing.T) {
	t.Parallel()
	for _, backend := range []struct {
		name string
		open func(t *testing.T) store.Store
	}{
		{"sqlite", func(t *testing.T) store.Store { return openTestStore(t) }},
		{"postgres", openPostgresStore},
	} {
		for _, mode := range []string{search.ModeKeyword, search.ModeVector} {
			t.Run(backend.name+" "+mode, func(t *testing.T) {
				t.Parallel()
				checkIsolation(t, backend.open(t), mode)
			})
		}
	}
}

func checkIsolation(t *testing.T, st store.Store, mode string) {
	t.Helper()
	ctx := t.Context()
	ix := &search.Index{Chunker: search.Chunker{MaxChars: 1000}}
	if mode == search.ModeVector {
		ix.Embedder = fake.New()
	}
	a, b := seedTenant(t, st, ix, "alpha"), seedTenant(t, st, ix, "beta")
	if mode == search.ModeVector {
		// Only a's chunks are embedded, so b's stay pending.
		p, err := processor.New(processor.Options{Store: st, ProjectID: a.svc.projectID, Indexer: ix, Clock: time.Now})
		mustCreate(t, err)
		_, err = p.Once(ctx, processor.PassOptions{RetryNow: true})
		mustCreate(t, err)
	}
	claims(t, st, a, b)
	if mode == search.ModeVector {
		// claims renamed an initiative.
		p, err := processor.New(processor.Options{Store: st, ProjectID: a.svc.projectID, Indexer: ix, Clock: time.Now})
		mustCreate(t, err)
		_, err = p.Once(ctx, processor.PassOptions{RetryNow: true})
		mustCreate(t, err)
	}

	before := b.reads(t)
	events, err := st.ListEvents(ctx, b.svc.projectID, event.Filter{})
	mustCreate(t, err)

	for name, got := range a.reads(t) {
		if strings.Contains(strings.ToLower(got), b.marker) {
			t.Errorf("%s shows the other project: %s", name, got)
		}
	}
	ids, err := a.svc.SourceInitiatives(ctx, ListOptions{IncludeArchived: true})
	mustCreate(t, err)
	if want := []int64{a.issueInitiative}; !slices.Equal(ids, want) {
		t.Errorf("SourceInitiatives = %v, want %v", ids, want)
	}
	targets, err := a.svc.SourceOneOffs(ctx)
	mustCreate(t, err)
	if len(targets) != 1 || targets[0].TaskID != a.oneOff || targets[0].InitiativeID != a.oneOffInitiative {
		t.Errorf("SourceOneOffs = %+v, want only %d", targets, a.oneOff)
	}
	merged, err := a.svc.IssueFullyMerged(ctx, sharedIssue)
	mustCreate(t, err)
	if merged {
		t.Error("IssueFullyMerged = true with an unmerged initiative")
	}
	// A cursor or filter naming the other project's row reaches none of it.
	jobs, err := a.svc.ListCardJobs(ctx, b.job, 0)
	mustCreate(t, err)
	if len(jobs) != 1 || jobs[0].ID != a.job {
		t.Errorf("ListCardJobs from the other project's job = %+v, want only %d", jobs, a.job)
	}
	about, err := a.svc.ListEvents(ctx, event.Filter{Kind: domain.KindTask, ResourceID: b.task})
	mustCreate(t, err)
	if len(about) != 0 {
		t.Errorf("events about the other project's task: %+v", about)
	}
	older, err := a.svc.ListWebhookDeliveriesFrom(ctx, "", false, b.delivery, 0)
	mustCreate(t, err)
	for _, d := range older {
		if strings.Contains(d.LastError, b.marker) {
			t.Errorf("delivery of the other project: %+v", d)
		}
	}

	found, err := a.svc.Search(ctx, SearchInput{Query: "zebra", Limit: 100, IncludeArchived: true})
	mustCreate(t, err)
	if len(found.Hits) == 0 || found.Pending != 0 || len(found.Warnings) != 0 {
		t.Errorf("Search = %+v, want hits and nothing pending", found)
	}
	for _, h := range found.Hits {
		if !strings.Contains(h.Snippet, a.marker) || strings.Contains(h.Snippet+h.Title, b.marker) {
			t.Errorf("search hit of the other project: %+v", h)
		}
	}

	// Its one caller, a card reconcile, asks in order to leave the card alone.
	for kind, id := range map[domain.Kind]int64{
		domain.KindInitiative: b.initiative, domain.KindMilestone: b.milestone, domain.KindTask: b.task,
	} {
		other, err := a.svc.InAnotherProject(ctx, kind, id)
		mustCreate(t, err)
		if !other {
			t.Errorf("InAnotherProject(%s %d) = false", kind, id)
		}
	}

	missing := tenant{
		initiative: 9001, milestone: 9002, task: 9003, note: 9004, initDoc: 9005, projectDoc: 9006,
		repo: 9007, oneOff: 9008, event: 9009, job: 9010,
	}
	for _, c := range []struct {
		want            error
		foreign, absent map[string]func() error
	}{
		{store.ErrNotFound, byID(t, a.svc, *b), byID(t, a.svc, missing)},
		{domain.ErrInvalid, refusals(t, a, *b), refusals(t, a, missing)},
	} {
		for name, op := range c.foreign {
			err, want := op(), c.absent[name]()
			if !errors.Is(err, c.want) || !errors.Is(want, c.want) {
				t.Errorf("%s: other project %v, missing %v, want %v", name, err, want, c.want)
				continue
			}
			if got, want := digits.ReplaceAllString(err.Error(), "N"), digits.ReplaceAllString(want.Error(), "N"); got != want {
				t.Errorf("%s: %q tells another project's row from a missing one, %q", name, err, want)
			}
		}
	}
	foreignPlan(t, st, a, b)

	for name, op := range map[string]func() error{
		"RetryWebhookDelivery": func() error {
			_, err := a.svc.RetryWebhookDelivery(ctx, "only-beta", b.event)
			return err
		},
		"RetryWebhookDelivery of the other project's event": func() error {
			_, err := a.svc.RetryWebhookDelivery(ctx, "shared", b.event)
			return err
		},
		"PingWebhook": func() error {
			_, err := a.svc.PingWebhook(ctx, "only-beta", webhook.NewSender(),
				func(string) (string, bool) { return "secret", true })
			return err
		},
		"RemoveWebhook": func() error { return a.svc.RemoveWebhook(ctx, "only-beta") },
		"SetWebhookActive": func() error {
			_, err := a.svc.SetWebhookActive(ctx, "only-beta", false)
			return err
		},
		"WebhookByName": func() error {
			_, err := a.svc.WebhookByName(ctx, "only-beta")
			return err
		},
		"ListWebhookDeliveries": func() error {
			_, err := a.svc.ListWebhookDeliveries(ctx, "only-beta", false, 0)
			return err
		},
		"GetImport": func() error {
			_, err := a.svc.GetImport(ctx, "notes/only-beta.md")
			return err
		},
		"ResolveImport": func() error {
			_, err := a.svc.ResolveImport(ctx, "notes/only-beta.md", domain.ImportDone, "", nil)
			return err
		},
	} {
		if err := op(); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: %v, want store.ErrNotFound", name, err)
		}
	}

	own, err := st.ListEvents(ctx, a.svc.projectID, event.Filter{})
	mustCreate(t, err)
	for _, e := range own {
		if strings.Contains(string(e.Payload), b.marker) {
			t.Errorf("event of the other project: %s", e.Payload)
		}
	}
	for _, e := range events {
		if id, ok, err := a.svc.InitiativeOf(ctx, e); err != nil || ok {
			t.Errorf("InitiativeOf(%s of the other project) = %d, %v, %v", e.Type, id, ok, err)
		}
	}

	_, err = a.svc.QueueReindex(ctx)
	mustCreate(t, err)
	_, err = a.svc.Reindex(ctx, true, nil)
	mustCreate(t, err)

	after := b.reads(t)
	for name, was := range before {
		if after[name] != was {
			t.Errorf("%s of the other project changed:\n%s\n%s", name, was, after[name])
		}
	}
	later, err := st.ListEvents(ctx, b.svc.projectID, event.Filter{})
	mustCreate(t, err)
	if len(later) != len(events) {
		t.Errorf("the other project has %d events, had %d", len(later), len(events))
	}
}
