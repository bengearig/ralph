package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/service"
)

const eventsPath = "/v1/projects/alpha/events"

func (f *planFixture) events(query string) []service.EventView {
	f.t.Helper()
	return list[service.EventView](f.identityFixture, eventsPath+query).Items
}

func eventKey(v service.EventView) string { return strconv.FormatInt(v.ID, 10) }

func eventKeys(views []service.EventView) []string {
	var keys []string
	for _, v := range views {
		keys = append(keys, eventKey(v))
	}
	return keys
}

// history records events of every kind a plan write makes, in alpha and, in
// between, in beta.
func (f *planFixture) history() (initiative, milestone, first, second string) {
	f.t.Helper()
	initiative, milestone = f.board("alpha")
	f.board("beta")
	first = f.ready("alpha", milestone, "First").ID
	second = f.ready("alpha", milestone, "Second").ID
	f.move(first, domain.StatusTodo, domain.StatusInProgress)
	f.move(second, domain.StatusTodo)
	f.newDocument(initiative, "Design", domain.DocDesign)
	f.quick("beta", "Elsewhere")
	return initiative, milestone, first, second
}

func TestListAndGetEvents(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	if empty := list[service.EventView](f.identityFixture, eventsPath); empty.Items == nil || len(empty.Items) != 0 || empty.NextCursor != "" {
		t.Errorf("an empty project lists %+v", empty)
	}
	initiative := f.initiative("alpha", "Shop")
	f.initiative("beta", "Elsewhere")
	milestone := f.createMilestone("alpha", initiative.ID, "Cart")
	task := f.ready("alpha", milestone.ID, "Build")

	got := f.events("")
	want := []struct {
		typ            event.Type
		kind, resource string
	}{
		{event.InitiativeCreated, "initiative", initiative.ID},
		{event.MilestoneCreated, "milestone", milestone.ID},
		{event.TaskCreated, "task", task.ID},
		{event.MilestoneStatusChanged, "milestone", milestone.ID},
	}
	if len(got) != len(want) {
		t.Fatalf("events = %+v, want %d", got, len(want))
	}
	for i, v := range got {
		if v.Type != string(want[i].typ) || v.Kind != want[i].kind || v.ResourceID != want[i].resource ||
			v.Version != 1 || v.Actor != "root" {
			t.Errorf("event %d = %+v, want %+v", i, v, want[i])
		}
		if i > 0 && v.ID <= got[i-1].ID {
			t.Errorf("IDs %d then %d, want oldest first", got[i-1].ID, v.ID)
		}
		if _, err := time.Parse(time.RFC3339, v.CreatedAt); err != nil {
			t.Errorf("created_at %q: %v", v.CreatedAt, err)
		}
		var payload struct {
			Resource struct {
				ID string `json:"id"`
			} `json:"resource"`
		}
		if err := json.Unmarshal(v.Payload, &payload); err != nil || payload.Resource.ID != v.ResourceID {
			t.Errorf("payload %s: resource %q, %v", v.Payload, payload.Resource.ID, err)
		}

		w := f.do(http.MethodGet, eventsPath+"/"+eventKey(v), "")
		one := decoded[service.EventView](t, w, http.StatusOK)
		if asJSON(t, one) != asJSON(t, v) {
			t.Errorf("a GET sends %s, the list %s", asJSON(t, one), asJSON(t, v))
		}
		if tag := w.Header().Get("ETag"); tag != entityTag(w.Body.Bytes()) {
			t.Errorf("ETag = %q", tag)
		}
	}
}

func TestEventActor(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	f.initiative("alpha", "Served")
	// A service with no principal writes as a local command does.
	if _, err := f.svc(f.alpha).CreateInitiative(t.Context(), service.InitiativeInput{Title: "Local"}); err != nil {
		t.Fatal(err)
	}
	got := f.events("")
	if len(got) != 2 || got[0].Actor != "root" || got[1].Actor != "" {
		t.Fatalf("events = %+v, want root then no actor", got)
	}
	body := f.do(http.MethodGet, eventsPath+"/"+eventKey(got[1]), "").Body.String()
	if strings.Contains(body, `"actor"`) {
		t.Errorf("an event with no actor sends %s", body)
	}
}

func TestEventFilters(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	initiative, milestone, first, second := f.history()
	all := f.events("")

	number := func(id string) string { _, n, _ := strings.Cut(id, "-"); return n }
	is := func(types ...event.Type) func(service.EventView) bool {
		return func(v service.EventView) bool { return slices.Contains(types, event.Type(v.Type)) }
	}
	of := func(kind, resource string) func(service.EventView) bool {
		return func(v service.EventView) bool {
			return v.Kind == kind && (resource == "" || v.ResourceID == resource)
		}
	}
	both := func(a, b func(service.EventView) bool) func(service.EventView) bool {
		return func(v service.EventView) bool { return a(v) && b(v) }
	}
	for query, keep := range map[string]func(service.EventView) bool{
		"?type=task.created":                                            is(event.TaskCreated),
		"?type=task.status_changed&type=task.created":                   is(event.TaskCreated, event.TaskStatusChanged),
		"?type=task.created&type=task.created":                          is(event.TaskCreated),
		"?kind=initiative":                                              of("initiative", ""),
		"?kind=milestone":                                               of("milestone", ""),
		"?kind=TASK":                                                    of("task", ""),
		"?kind=document":                                                of("document", ""),
		"?kind=initiative&resource_id=" + initiative:                    of("initiative", initiative),
		"?kind=milestone&resource_id=" + number(milestone):              of("milestone", milestone),
		"?kind=task&resource_id=" + strings.ToLower(first):              of("task", first),
		"?kind=task&resource_id=" + second:                              of("task", second),
		"?kind=task&type=task.status_changed":                           is(event.TaskStatusChanged),
		"?kind=milestone&type=task.created":                             is(),
		"?kind=task&resource_id=" + first + "&type=task.status_changed": both(of("task", first), is(event.TaskStatusChanged)),
		"?kind=task&resource_id=999999":                                 is(),
	} {
		var want []string
		for _, v := range all {
			if keep(v) {
				want = append(want, eventKey(v))
			}
		}
		if got := eventKeys(f.events(query)); !slices.Equal(got, want) {
			t.Errorf("list %q = %v, want %v", query, got, want)
		}
		for _, limit := range []int{2, 3, 500} {
			if got := walk(f.identityFixture, eventsPath+query, limit, eventKey); !slices.Equal(got, want) {
				t.Errorf("%q by %d = %v, want %v", query, limit, got, want)
			}
		}
	}
}

func TestEventPaging(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	_, milestone, _, _ := f.history()
	const query = eventsPath + "?kind=task&limit=2"

	want := eventKeys(f.events("?kind=task"))
	if len(want) < 5 {
		t.Fatalf("%d task events, want more than two pages", len(want))
	}
	first := list[service.EventView](f.identityFixture, query)
	if first.NextCursor == "" || !slices.Equal(eventKeys(first.Items), want[:2]) {
		t.Fatalf("first page = %+v, want %v", first, want[:2])
	}

	added := f.ready("alpha", milestone, "Later").ID
	got := eventKeys(first.Items)
	var last service.EventView
	for cursor := first.NextCursor; cursor != ""; {
		p := list[service.EventView](f.identityFixture, query+"&cursor="+cursor)
		got = append(got, eventKeys(p.Items)...)
		last = p.Items[len(p.Items)-1]
		cursor = p.NextCursor
	}
	if want = eventKeys(f.events("?kind=task")); !slices.Equal(got, want) {
		t.Errorf("pages = %v, want %v", got, want)
	}
	if last.ResourceID != added || last.Type != string(event.TaskCreated) {
		t.Errorf("the pages end with %+v, want the creation of %s", last, added)
	}

	exact := list[service.EventView](f.identityFixture, eventsPath+"?kind=task&limit="+strconv.Itoa(len(want)))
	if len(exact.Items) != len(want) || exact.NextCursor != "" {
		t.Errorf("a page of every event has %d items and cursor %q", len(exact.Items), exact.NextCursor)
	}
}

func TestEventListDefaultLimit(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	svc := f.svc(f.alpha)
	for i := range defaultPageLimit + 1 {
		if _, err := svc.CreateInitiative(t.Context(), service.InitiativeInput{Title: "I" + strconv.Itoa(i)}); err != nil {
			t.Fatal(err)
		}
	}
	p := list[service.EventView](f.identityFixture, eventsPath)
	if len(p.Items) != defaultPageLimit || p.NextCursor == "" {
		t.Fatalf("%d items, cursor %q", len(p.Items), p.NextCursor)
	}
	rest := list[service.EventView](f.identityFixture, eventsPath+"?cursor="+p.NextCursor)
	if len(rest.Items) != 1 || rest.NextCursor != "" || rest.Items[0].ID <= p.Items[len(p.Items)-1].ID {
		t.Errorf("rest = %+v", rest)
	}
}

func TestEventValidation(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	f.history()
	cursor := func(list, key string) string {
		return "?cursor=" + base64.RawURLEncoding.EncodeToString([]byte(list+cursorSeparator+key))
	}
	all := f.events("")
	initiativeEvent := eventKey(all[0])
	elsewhere := list[service.EventView](f.identityFixture, "/v1/projects/beta/events").Items[0]
	for _, query := range []string{
		"?type=task.exploded", "?type=", "?type=TASK.CREATED", "?type=task.created&type=nope",
		"?kind=", "?kind=widget", "?kind=note", "?kind=project", "?kind=task&kind=task",
		"?resource_id=T-1", "?kind=task&resource_id=", "?kind=task&resource_id=M-1", "?kind=task&resource_id=0",
		"?kind=task&resource_id=T-1&resource_id=T-2", "?resource_kind=task", "?include_archived=true",
		"?limit=0", "?limit=501", "?limit=x", "?cursor=%21",
		cursor("tasks", initiativeEvent), cursor("events", ""), cursor("events", "x"), cursor("events", "0"),
		cursor("events", "-1"), cursor("events", "0"+initiativeEvent), cursor("events", "999999"),
		cursor("events", eventKey(elsewhere)), cursor("events", initiativeEvent) + "&kind=task",
		cursor("events", initiativeEvent) + "&type=task.created",
	} {
		wantError(t, f.do(http.MethodGet, eventsPath+query, ""), http.StatusBadRequest, codeInvalid)
	}
	for _, id := range []string{"x", "0", "-1", "+1", "E-1", "T-1", "99999999999999999999"} {
		wantError(t, f.do(http.MethodGet, eventsPath+"/"+id, ""), http.StatusBadRequest, codeInvalid)
	}
	wantError(t, f.do(http.MethodGet, eventsPath+"/"+initiativeEvent+"?x=1", ""), http.StatusBadRequest, codeInvalid)
}

func TestEventNotFound(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	f.history()
	const betaEvents = "/v1/projects/beta/events"
	mine := f.events("")
	theirs := list[service.EventView](f.identityFixture, betaEvents).Items
	for _, v := range theirs {
		if slices.Contains(eventKeys(mine), eventKey(v)) {
			t.Errorf("alpha lists beta's %+v", v)
		}
		wantError(t, f.do(http.MethodGet, eventsPath+"/"+eventKey(v), ""), http.StatusNotFound, codeNotFound)
		if got := f.events("?kind=" + v.Kind + "&resource_id=" + v.ResourceID); len(got) != 0 {
			t.Errorf("alpha lists %+v for beta's %s", got, v.ResourceID)
		}
	}
	wantError(t, f.do(http.MethodGet, betaEvents+"/"+eventKey(mine[0]), ""), http.StatusNotFound, codeNotFound)
	wantError(t, f.do(http.MethodGet, eventsPath+"/999999", ""), http.StatusNotFound, codeNotFound)
}

func TestEventsOfADeletedResource(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	_, _, _, second := f.history()
	decoded[service.DeleteView](t, f.do(http.MethodDelete, tasksPath+"/"+second+"?force=true", ""), http.StatusOK)
	got := f.events("?kind=task&resource_id=" + second)
	if len(got) < 2 || got[len(got)-1].Type != string(event.TaskDeleted) {
		t.Errorf("events = %+v, want the history ending in the delete", got)
	}
}

func TestOneOffEventsHideTheirParents(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	id := f.quick("alpha", "Fix").ID
	f.move(id, domain.StatusInProgress, domain.StatusDone)
	initiatives, milestones := f.hiddenParents()
	decoded[service.DeleteView](t, f.do(http.MethodDelete, tasksPath+"/"+id+"?force=true", ""), http.StatusOK)

	got := f.events("")
	if len(got) == 0 {
		t.Fatal("no events")
	}
	for _, v := range got {
		body := asJSON(t, v)
		if v.Kind != string(domain.KindTask) || v.ResourceID != id ||
			strings.Contains(body, `"`+initiatives[0]+`"`) || strings.Contains(body, `"`+milestones[0]+`"`) {
			t.Errorf("event = %s", body)
		}
	}
}

func TestEventAccess(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	f.initiative("alpha", "Shop")
	f.initiative("beta", "Elsewhere")
	one := eventsPath + "/" + eventKey(f.events("")[0])
	outsider := f.principal("outsider")
	outsiderSecret, _ := f.key(outsider, nil)

	for _, target := range []string{eventsPath, one} {
		if w := f.send(f.readerSecret, http.MethodGet, target, ""); w.Code != http.StatusOK {
			t.Errorf("reader GET %s: %d %s", target, w.Code, w.Body)
		}
		wantError(t, f.send(outsiderSecret, http.MethodGet, target, ""), http.StatusNotFound, codeNotFound)
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil))
		wantUnauthenticated(t, w)
		wantError(t, f.do(http.MethodPost, target, ""), http.StatusMethodNotAllowed, codeMethodNotAllowed)
	}
}
