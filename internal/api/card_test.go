package api

import (
	"encoding/base64"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/taskmanager"
)

const cardsPath = "/v1/projects/alpha/cards"

// cardFixture has card records in alpha and beta, among them some of hidden
// one-off parents and of resources that do not exist.
type cardFixture struct {
	*planFixture
	initiative, milestone, task, bare string
	oneOff                            string
	otherInitiative, otherMilestone   string
	otherTask                         string
}

func (f *cardFixture) save(id, provider string, r taskmanager.Record) {
	f.t.Helper()
	kind, number := parseDisplayID(f.t, id)
	r.Kind, r.EntityID, r.Provider = kind, number, provider
	if err := f.store.SaveCard(f.t.Context(), r); err != nil {
		f.t.Fatal(err)
	}
}

func parseDisplayID(t *testing.T, id string) (domain.Kind, int64) {
	t.Helper()
	for _, kind := range []domain.Kind{domain.KindInitiative, domain.KindMilestone, domain.KindTask} {
		if n, err := domain.ParseID(kind, id); err == nil {
			return kind, n
		}
	}
	t.Fatalf("%q is not an ID", id)
	return "", 0
}

func newCardFixture(t *testing.T) *cardFixture {
	t.Helper()
	f := &cardFixture{planFixture: newPlanFixture(t)}
	f.initiative, f.milestone = f.board("alpha")
	f.task = f.ready("alpha", f.milestone, "Build").ID
	f.bare = f.ready("alpha", f.milestone, "Bare").ID
	f.oneOff = f.quick("alpha", "Fix").ID
	f.otherInitiative, f.otherMilestone = f.board("beta")
	f.otherTask = f.ready("beta", f.otherMilestone, "Elsewhere").ID

	at := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	f.save(f.initiative, "jira", taskmanager.Record{
		Key: "A-1", URL: "https://jira.example/A-1", ParentKey: "A-0", ContentHash: "hash",
		AttemptedAt: at, SyncedAt: at.Add(time.Minute),
	})
	f.save(f.milestone, "jira", taskmanager.Record{LastError: "create card: refused", AttemptedAt: at})
	f.save(f.task, "jira", taskmanager.Record{Key: "A-3"})
	f.save(f.task, "asana", taskmanager.Record{Key: "77"})
	f.save(f.oneOff, "jira", taskmanager.Record{Key: "A-4"})

	initiatives, milestones := f.hiddenParents()
	for _, id := range slices.Concat(initiatives, milestones) {
		f.save(id, "jira", taskmanager.Record{Key: "HIDDEN-1"})
	}
	for _, id := range []string{"I-999", "M-999", "T-999"} {
		f.save(id, "jira", taskmanager.Record{Key: "GONE-1"})
	}
	for _, id := range []string{f.otherInitiative, f.otherMilestone, f.otherTask} {
		f.save(id, "jira", taskmanager.Record{Key: "B-1"})
	}
	return f
}

func (f *cardFixture) cards(path string) []service.CardRecordView {
	f.t.Helper()
	p := list[service.CardRecordView](f.identityFixture, path)
	if p.Items == nil || p.NextCursor != "" {
		f.t.Errorf("GET %s = %+v, want one page with items", path, p)
	}
	return p.Items
}

// cardIDs names each record by its resource and provider.
func cardIDs(views []service.CardRecordView) []string {
	ids := []string{}
	for _, v := range views {
		ids = append(ids, v.ResourceID+" "+v.Provider)
	}
	return ids
}

func (f *cardFixture) all() []string {
	return []string{
		f.initiative + " jira", f.milestone + " jira",
		f.task + " asana", f.task + " jira", f.oneOff + " jira",
	}
}

func TestListCards(t *testing.T) {
	t.Parallel()
	f := newCardFixture(t)

	got := f.cards(cardsPath)
	if ids := cardIDs(got); !slices.Equal(ids, f.all()) {
		t.Fatalf("cards = %v, want %v", ids, f.all())
	}
	want := service.CardRecordView{
		ResourceID: f.initiative, Kind: "initiative", Provider: "jira", Key: "A-1", URL: "https://jira.example/A-1",
		ParentKey: "A-0", AttemptedAt: "2026-03-04T05:06:07Z", SyncedAt: "2026-03-04T05:07:07Z",
	}
	if got[0] != want {
		t.Errorf("initiative record = %+v, want %+v", got[0], want)
	}
	want = service.CardRecordView{
		ResourceID: f.milestone, Kind: "milestone", Provider: "jira", LastError: "create card: refused",
		AttemptedAt: "2026-03-04T05:06:07Z",
	}
	if got[1] != want {
		t.Errorf("milestone record = %+v, want %+v", got[1], want)
	}

	for kind, want := range map[string][]string{
		"initiative": f.all()[:1],
		"milestone":  f.all()[1:2],
		"task":       f.all()[2:],
	} {
		if ids := cardIDs(f.cards(cardsPath + "?kind=" + kind)); !slices.Equal(ids, want) {
			t.Errorf("kind=%s lists %v, want %v", kind, ids, want)
		}
	}

	beta := []string{f.otherInitiative + " jira", f.otherMilestone + " jira", f.otherTask + " jira"}
	if ids := cardIDs(f.cards("/v1/projects/beta/cards")); !slices.Equal(ids, beta) {
		t.Errorf("beta cards = %v, want %v", ids, beta)
	}
}

func TestListCardsOfADeletedResource(t *testing.T) {
	t.Parallel()
	f := newCardFixture(t)
	target := tasksPath + "/" + f.task
	decoded[service.DeleteView](t, f.do(http.MethodDelete, target, ""), http.StatusOK)

	want := []string{f.initiative + " jira", f.milestone + " jira", f.oneOff + " jira"}
	if ids := cardIDs(f.cards(cardsPath)); !slices.Equal(ids, want) {
		t.Errorf("cards = %v, want %v", ids, want)
	}
	wantError(t, f.do(http.MethodGet, target+"/cards", ""), http.StatusNotFound, codeNotFound)
}

func TestResourceCards(t *testing.T) {
	t.Parallel()
	f := newCardFixture(t)
	all := f.cards(cardsPath)
	for path, want := range map[string][]service.CardRecordView{
		initiativesPath + "/" + f.initiative: all[:1],
		milestonesPath + "/" + f.milestone:   all[1:2],
		tasksPath + "/" + f.task:             all[2:4],
		tasksPath + "/" + f.oneOff:           all[4:],
		tasksPath + "/" + f.bare:             {},
	} {
		if got := f.cards(path + "/cards"); !slices.Equal(got, want) {
			t.Errorf("%s: %+v, want %+v", path, got, want)
		}
	}
}

func TestCardPaging(t *testing.T) {
	t.Parallel()
	f := newCardFixture(t)
	for path, want := range map[string][]string{
		cardsPath + "?limit=1":                      f.all(),
		cardsPath + "?limit=2":                      f.all(),
		cardsPath + "?kind=task&limit=1":            f.all()[2:],
		tasksPath + "/" + f.task + "/cards?limit=1": f.all()[2:4],
	} {
		var got []string
		first := list[service.CardRecordView](f.identityFixture, path)
		got = append(got, cardIDs(first.Items)...)
		for cursor := first.NextCursor; cursor != ""; {
			p := list[service.CardRecordView](f.identityFixture, path+"&cursor="+cursor)
			got = append(got, cardIDs(p.Items)...)
			cursor = p.NextCursor
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s pages %v, want %v", path, got, want)
		}
	}
}

func TestCardValidationAndNotFound(t *testing.T) {
	t.Parallel()
	f := newCardFixture(t)
	cursor := func(list, resource string) string {
		key := resource + cursorSeparator + "jira"
		return "?cursor=" + base64.RawURLEncoding.EncodeToString([]byte(list+cursorSeparator+key))
	}
	task := tasksPath + "/" + f.task + "/cards"
	for _, target := range []string{
		cardsPath + "?kind=document", cardsPath + "?kind=note", cardsPath + "?kind=", cardsPath + "?kind=x",
		cardsPath + "?kind=task&kind=task", cardsPath + "?provider=jira", cardsPath + "?limit=0",
		cardsPath + "?cursor=%21", cardsPath + cursor("tasks", f.task),
		cardsPath + cursor("cards", f.otherTask), cardsPath + cursor("cards", f.initiative) + "&kind=task",
		cardsPath + cursor("resource-cards", f.task),
		task + cursor("cards", f.task), task + cursor("resource-cards", f.initiative), task + "?kind=task",
		tasksPath + "/I-1/cards", milestonesPath + "/x/cards", initiativesPath + "/0/cards",
	} {
		wantError(t, f.do(http.MethodGet, target, ""), http.StatusBadRequest, codeInvalid)
	}

	initiatives, milestones := f.hiddenParents()
	missing := []string{
		initiativesPath + "/" + f.otherInitiative, milestonesPath + "/" + f.otherMilestone,
		tasksPath + "/" + f.otherTask,
		initiativesPath + "/I-999", milestonesPath + "/M-999", tasksPath + "/T-999",
		initiativesPath + "/" + initiatives[0], milestonesPath + "/" + milestones[0],
	}
	for _, path := range missing {
		wantError(t, f.do(http.MethodGet, path+"/cards", ""), http.StatusNotFound, codeNotFound)
	}
}

func TestCardAccess(t *testing.T) {
	t.Parallel()
	f := newCardFixture(t)
	for _, target := range []string{cardsPath, tasksPath + "/" + f.task + "/cards"} {
		if w := f.send(f.readerSecret, http.MethodGet, target, ""); w.Code != http.StatusOK {
			t.Errorf("a reader gets %d %s from %s", w.Code, w.Body, target)
		}
		wantError(t, f.send("", http.MethodGet, target, ""), http.StatusUnauthorized, codeUnauthenticated)
	}
	wantError(t, f.send(f.readerSecret, http.MethodGet, "/v1/projects/beta/cards", ""),
		http.StatusNotFound, codeNotFound)
}
