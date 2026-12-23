package api

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

const milestonesPath = "/v1/projects/alpha/milestones"

func (f *planFixture) createMilestone(slug, initiative, title string) service.MilestoneView {
	f.t.Helper()
	w := f.do(http.MethodPost, "/v1/projects/"+slug+"/milestones",
		`{"initiative_id":"`+initiative+`","title":"`+title+`"}`)
	return decoded[service.MilestoneView](f.t, w, http.StatusCreated)
}

func (f *planFixture) getMilestone(id string) service.MilestoneView {
	f.t.Helper()
	return decoded[service.MilestoneView](f.t, f.do(http.MethodGet, milestonesPath+"/"+id, ""), http.StatusOK)
}

func (f *planFixture) task(milestone, title string) service.TaskView {
	f.t.Helper()
	id, err := domain.ParseID(domain.KindMilestone, milestone)
	if err != nil {
		f.t.Fatal(err)
	}
	v, err := f.svc(f.alpha).CreateTask(f.t.Context(), service.TaskInput{MilestoneID: id, Title: title})
	if err != nil {
		f.t.Fatal(err)
	}
	return v
}

// wantMilestoneTagged checks that w sends what a GET of the milestone does, with
// its tag.
func (f *planFixture) wantMilestoneTagged(w *httptest.ResponseRecorder, id string) {
	f.t.Helper()
	read := f.do(http.MethodGet, milestonesPath+"/"+id, "")
	if tag := w.Header().Get("ETag"); tag == "" || tag != read.Header().Get("ETag") || tag != entityTag(read.Body.Bytes()) {
		f.t.Errorf("ETag = %q, a GET sends %q", tag, read.Header().Get("ETag"))
	}
	if w.Body.String() != read.Body.String() {
		f.t.Errorf("body = %s, a GET sends %s", w.Body, read.Body)
	}
}

// hiddenOneOff creates a one-off task in alpha and returns it with the display
// IDs of its hidden initiative and milestone.
func (f *planFixture) hiddenOneOff() (task service.TaskView, initiative, milestone string) {
	f.t.Helper()
	task, err := f.svc(f.alpha).CreateOneOff(f.t.Context(), service.OneOffInput{Title: "Fix"})
	if err != nil {
		f.t.Fatal(err)
	}
	is, err := f.store.ListInitiatives(f.t.Context(),
		store.InitiativeFilter{ProjectID: f.alpha.ID, Implicit: store.ImplicitOnly})
	if err != nil || len(is) != 1 {
		f.t.Fatalf("hidden initiatives = %v, %v", is, err)
	}
	ms, err := f.store.ListMilestones(f.t.Context(),
		store.MilestoneFilter{ProjectID: f.alpha.ID, InitiativeID: is[0].ID, Implicit: store.ImplicitOnly})
	if err != nil || len(ms) != 1 {
		f.t.Fatalf("hidden milestones = %v, %v", ms, err)
	}
	return task, domain.FormatID(domain.KindInitiative, is[0].ID), domain.FormatID(domain.KindMilestone, ms[0].ID)
}

func TestCreateAndGetMilestone(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	initiative := f.initiative("alpha", "Shop").ID

	w := f.do(http.MethodPost, milestonesPath,
		`{"initiative_id":"`+strings.ToLower(initiative)+`","title":" Cart ","description":" items "}`)
	first := decoded[service.MilestoneView](t, w, http.StatusCreated)
	if first.InitiativeID != initiative || first.Title != "Cart" || first.Slug != "cart" ||
		first.Description != "items" || first.Position != 1 || first.Status != domain.MilestoneEmpty ||
		first.DependsOn != nil || !strings.HasPrefix(first.ID, "M-") {
		t.Errorf("created %+v", first)
	}
	f.wantMilestoneTagged(w, first.ID)

	number := func(id string) string { _, n, _ := strings.Cut(id, "-"); return n }
	w = f.do(http.MethodPost, milestonesPath,
		`{"initiative_id":`+number(initiative)+`,"title":"Pay","slug":"checkout","position":7,"depends_on":[`+
			number(first.ID)+`]}`)
	second := decoded[service.MilestoneView](t, w, http.StatusCreated)
	if second.Slug != "checkout" || second.Position != 7 || !slices.Equal(second.DependsOn, []string{first.ID}) {
		t.Errorf("created %+v", second)
	}
	f.wantMilestoneTagged(w, second.ID)
	wantError(t, f.do(http.MethodPost, milestonesPath,
		`{"initiative_id":"`+initiative+`","title":"Other","slug":"checkout"}`), http.StatusConflict, codeConflict)

	for _, id := range []string{first.ID, strings.ToLower(first.ID), number(first.ID)} {
		if v := f.getMilestone(id); !reflect.DeepEqual(v, first) {
			t.Errorf("GET %s = %+v, want %+v", id, v, first)
		}
	}

	task := f.task(first.ID, "Add")
	got := f.getMilestone(first.ID)
	if got.Status != domain.MilestoneArticulating || got.TaskCounts[task.Status] != 1 {
		t.Errorf("with a task: %+v", got)
	}
}

func TestUpdateMilestone(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	initiative := f.initiative("alpha", "Shop").ID
	a := f.createMilestone("alpha", initiative, "A").ID
	b := f.createMilestone("alpha", initiative, "B").ID
	other := f.initiative("alpha", "Docs").ID
	c := f.createMilestone("alpha", other, "C").ID
	target := milestonesPath + "/" + c

	patch := func(body string) service.MilestoneView {
		t.Helper()
		w := f.do(http.MethodPatch, target, body)
		v := decoded[service.MilestoneView](t, w, http.StatusOK)
		f.wantMilestoneTagged(w, c)
		return v
	}

	got := patch(`{"title":" Manual ","description":"d","position":3,"depends_on":["` + b + `","` + a + `"]}`)
	if got.Title != "Manual" || got.Slug != "c" || got.Description != "d" || got.Position != 3 ||
		!slices.Equal(got.DependsOn, []string{a, b}) {
		t.Errorf("updated to %+v", got)
	}
	got = patch(`{"title":null,"description":null,"position":null,"depends_on":null}`)
	if got.Title != "Manual" || got.Description != "d" || got.Position != 3 || len(got.DependsOn) != 2 {
		t.Errorf("nulls changed it to %+v", got)
	}
	got = patch(`{"description":"","depends_on":["` + b + `"]}`)
	if got.Description != "" || !slices.Equal(got.DependsOn, []string{b}) {
		t.Errorf("replaced to %+v", got)
	}
	if got = patch(`{"depends_on":[]}`); got.DependsOn != nil {
		t.Errorf("cleared to %+v", got)
	}

	patch(`{"depends_on":["` + a + `","` + b + `"]}`)
	number, err := domain.ParseID(domain.KindMilestone, c)
	if err != nil {
		t.Fatal(err)
	}
	row, err := f.store.GetMilestone(t.Context(), number)
	if err != nil {
		t.Fatal(err)
	}
	tag := f.do(http.MethodGet, target, "").Header().Get("ETag")
	for _, body := range []string{`{}`, `{"title":" Manual ","depends_on":["` + b + `","` + a + `"]}`} {
		w := f.do(http.MethodPatch, target, body)
		decoded[service.MilestoneView](t, w, http.StatusOK)
		if next := w.Header().Get("ETag"); tag == "" || next != tag {
			t.Errorf("PATCH %s: ETag %q, was %q", body, next, tag)
		}
	}
	// The tag has the time to the second only.
	if after, err := f.store.GetMilestone(t.Context(), number); err != nil || !after.UpdatedAt.Equal(row.UpdatedAt) {
		t.Errorf("updated_at moved from %v to %v, %v", row.UpdatedAt, after.UpdatedAt, err)
	}
}

func TestMilestoneDependencyRefusals(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	initiative := f.initiative("alpha", "Shop").ID
	a := f.createMilestone("alpha", initiative, "A").ID
	b := f.createMilestone("alpha", initiative, "B").ID
	elsewhere := f.createMilestone("beta", f.initiative("beta", "Elsewhere").ID, "E").ID
	_, _, hidden := f.hiddenOneOff()
	decoded[service.MilestoneView](t,
		f.do(http.MethodPatch, milestonesPath+"/"+b, `{"depends_on":["`+a+`"]}`), http.StatusOK)
	before := f.state()

	refused := func(method, target, body, message string) {
		t.Helper()
		detail := wantError(t, f.do(method, target, body), http.StatusBadRequest, codeInvalid)
		if !strings.Contains(detail.Message, message) {
			t.Errorf("%s %s %s: message = %q, want %q", method, target, body, detail.Message, message)
		}
	}
	one := milestonesPath + "/" + a
	refused(http.MethodPatch, one, `{"title":"x","depends_on":["`+b+`"]}`, "dependency cycle "+a+" -> "+b+" -> "+a)
	refused(http.MethodPatch, one, `{"depends_on":["`+a+`"]}`, "cannot depend on itself")
	refused(http.MethodPatch, milestonesPath+"/"+b, `{"depends_on":["`+a+`","`+a+`"]}`, "more than once")
	for _, id := range []string{"M-999", elsewhere, hidden} {
		refused(http.MethodPatch, one, `{"title":"x","depends_on":["`+id+`"]}`, id+" does not exist")
		refused(http.MethodPost, milestonesPath,
			`{"initiative_id":"`+initiative+`","title":"x","depends_on":["`+id+`"]}`, id+" does not exist")
	}
	if got := f.state(); got != before {
		t.Errorf("a refused request changed %s to %s", before, got)
	}
}

func TestMilestoneValidation(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	initiative := f.initiative("alpha", "Shop").ID
	id := f.createMilestone("alpha", initiative, "A").ID
	one := milestonesPath + "/" + id
	before := f.state()
	with := func(fields string) string { return `{"initiative_id":"` + initiative + `","title":"x",` + fields + `}` }

	type call struct{ method, target, body string }
	calls := map[string]call{
		"list limit":                     {http.MethodGet, milestonesPath + "?limit=501", ""},
		"list cursor of another list":    {http.MethodGet, milestonesPath + "?cursor=" + base64.RawURLEncoding.EncodeToString([]byte("initiatives\x00"+id)), ""},
		"list include_archived":          {http.MethodGet, milestonesPath + "?include_archived=yes", ""},
		"list empty initiative_id":       {http.MethodGet, milestonesPath + "?initiative_id=", ""},
		"list wrong initiative prefix":   {http.MethodGet, milestonesPath + "?initiative_id=M-1", ""},
		"list repeated initiative_id":    {http.MethodGet, milestonesPath + "?initiative_id=1&initiative_id=1", ""},
		"list unknown parameter":         {http.MethodGet, milestonesPath + "?force=true", ""},
		"list with a body":               {http.MethodGet, milestonesPath, `{}`},
		"create without a body":          {http.MethodPost, milestonesPath, ""},
		"create without an initiative":   {http.MethodPost, milestonesPath, `{"title":"x"}`},
		"create with a null initiative":  {http.MethodPost, milestonesPath, `{"initiative_id":null,"title":"x"}`},
		"create with a wrong prefix":     {http.MethodPost, milestonesPath, `{"initiative_id":"M-1","title":"x"}`},
		"create without a title":         {http.MethodPost, milestonesPath, `{"initiative_id":"` + initiative + `"}`},
		"create with a blank title":      {http.MethodPost, milestonesPath, `{"initiative_id":"` + initiative + `","title":" "}`},
		"create with an empty slug":      {http.MethodPost, milestonesPath, with(`"slug":""`)},
		"create with a bad slug":         {http.MethodPost, milestonesPath, with(`"slug":"No Slug"`)},
		"create with a negative place":   {http.MethodPost, milestonesPath, with(`"position":-1`)},
		"create with a fraction place":   {http.MethodPost, milestonesPath, with(`"position":1.5`)},
		"create depending on a task":     {http.MethodPost, milestonesPath, with(`"depends_on":["T-1"]`)},
		"create depending on a string":   {http.MethodPost, milestonesPath, with(`"depends_on":"M-1"`)},
		"create with a git record":       {http.MethodPost, milestonesPath, with(`"branch":"b"`)},
		"get with a parameter":           {http.MethodGet, one + "?include_archived=true", ""},
		"patch without a body":           {http.MethodPatch, one, ""},
		"patch to a blank title":         {http.MethodPatch, one, `{"title":" "}`},
		"patch to position zero":         {http.MethodPatch, one, `{"position":0}`},
		"patch of the slug":              {http.MethodPatch, one, `{"slug":"x"}`},
		"patch of the initiative":        {http.MethodPatch, one, `{"initiative_id":"I-1"}`},
		"patch of the branch":            {http.MethodPatch, one, `{"branch":"b"}`},
		"patch of the base commit":       {http.MethodPatch, one, `{"base_commit":"abc"}`},
		"patch of the head commit":       {http.MethodPatch, one, `{"head_commit":"abc"}`},
		"patch of the merge time":        {http.MethodPatch, one, `{"merged_at":"2026-01-01T00:00:00Z"}`},
		"patch of the pull request":      {http.MethodPatch, one, `{"pull_request":{"number":1}}`},
		"patch depending on a null":      {http.MethodPatch, one, `{"depends_on":[null]}`},
		"delete force":                   {http.MethodDelete, one + "?force=yes", ""},
		"delete dry_run":                 {http.MethodDelete, one + "?dry_run=", ""},
		"delete with a body":             {http.MethodDelete, one, `{}`},
		"status include_archived":        {http.MethodGet, statusPath + "?include_archived=1", ""},
		"status empty initiative_id":     {http.MethodGet, statusPath + "?initiative_id=", ""},
		"status wrong initiative prefix": {http.MethodGet, statusPath + "?initiative_id=T-1", ""},
		"status unknown parameter":       {http.MethodGet, statusPath + "?limit=1", ""},
		"status with a body":             {http.MethodGet, statusPath, `{}`},
	}
	for _, bad := range []string{"I-" + strings.TrimPrefix(id, "M-"), "x", "0", "-1", "M-"} {
		target := milestonesPath + "/" + bad
		calls["get "+bad] = call{http.MethodGet, target, ""}
		calls["patch "+bad] = call{http.MethodPatch, target, `{}`}
		calls["delete "+bad] = call{http.MethodDelete, target, ""}
	}
	for name, c := range calls {
		t.Run(name, func(t *testing.T) {
			wantError(t, f.do(c.method, c.target, c.body), http.StatusBadRequest, codeInvalid)
		})
	}
	for _, target := range []string{milestonesPath, one, statusPath} {
		wantError(t, f.do(http.MethodGet, target, "", ifMatchHeader, "*"), http.StatusBadRequest, codeInvalid)
	}
	if got := f.state(); got != before {
		t.Errorf("a refused request changed %s to %s", before, got)
	}
}

func TestMilestoneNotFound(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	otherInitiative := f.initiative("beta", "Elsewhere").ID
	other := f.createMilestone("beta", otherInitiative, "E")
	_, hiddenInitiative, hidden := f.hiddenOneOff()
	before := f.state()

	for _, id := range []string{"M-999", other.ID, hidden} {
		one := milestonesPath + "/" + id
		for _, c := range []struct{ method, target, body string }{
			{http.MethodGet, one, ""},
			{http.MethodPatch, one, `{"title":"Taken"}`},
			{http.MethodDelete, one, ""},
			{http.MethodDelete, one + "?force=true", ""},
			{http.MethodDelete, one + "?dry_run=true", ""},
		} {
			wantError(t, f.do(c.method, c.target, c.body), http.StatusNotFound, codeNotFound)
		}
		wantError(t, f.do(http.MethodPatch, one, `{"title":"Taken"}`, ifMatchHeader, "*"),
			http.StatusNotFound, codeNotFound)
		wantError(t, f.do(http.MethodDelete, one, "", ifMatchHeader, "*"), http.StatusNotFound, codeNotFound)
	}
	for _, id := range []string{"I-999", otherInitiative, hiddenInitiative} {
		wantError(t, f.do(http.MethodGet, milestonesPath+"?initiative_id="+id, ""), http.StatusNotFound, codeNotFound)
		wantError(t, f.do(http.MethodGet, statusPath+"?initiative_id="+id, ""), http.StatusNotFound, codeNotFound)
		wantError(t, f.do(http.MethodPost, milestonesPath, `{"initiative_id":"`+id+`","title":"x"}`),
			http.StatusNotFound, codeNotFound)
	}
	for _, target := range []string{"/v1/projects/nothing/milestones", "/v1/projects/nothing/status"} {
		wantError(t, f.do(http.MethodGet, target, ""), http.StatusNotFound, codeNotFound)
	}
	if got := f.state(); got != before {
		t.Errorf("a refused request changed %s to %s", before, got)
	}
	w := f.do(http.MethodGet, "/v1/projects/beta/milestones/"+other.ID, "")
	if v := decoded[service.MilestoneView](t, w, http.StatusOK); !reflect.DeepEqual(v, other) {
		t.Errorf("the other project's milestone is %+v, want %+v", v, other)
	}
}

func TestMilestoneAccess(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	initiative := f.initiative("alpha", "Shop").ID
	one := milestonesPath + "/" + f.createMilestone("alpha", initiative, "A").ID
	before := f.state()

	for _, target := range []string{milestonesPath, one, statusPath} {
		if w := f.send(f.readerSecret, http.MethodGet, target, ""); w.Code != http.StatusOK {
			t.Errorf("GET %s with a read grant: %d %s", target, w.Code, w.Body)
		}
	}
	for _, c := range []struct{ method, target, body string }{
		{http.MethodPost, milestonesPath, `{"initiative_id":"` + initiative + `","title":"x"}`},
		{http.MethodPatch, one, `{"title":"x"}`},
		{http.MethodDelete, one, ""},
		{http.MethodDelete, one + "?dry_run=true", ""},
	} {
		wantError(t, f.send(f.readerSecret, c.method, c.target, c.body), http.StatusForbidden, codeForbidden)
	}
	for _, target := range []string{"/v1/projects/beta/milestones", "/v1/projects/beta/status"} {
		wantError(t, f.send(f.readerSecret, http.MethodGet, target, ""), http.StatusNotFound, codeNotFound)
	}
	if got := f.state(); got != before {
		t.Errorf("a refused request changed %s to %s", before, got)
	}
}

func TestMilestonesOfAnArchivedInitiative(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	initiative := f.initiative("alpha", "Shop").ID
	a := f.createMilestone("alpha", initiative, "A").ID
	one := milestonesPath + "/" + a
	decoded[service.InitiativeView](t,
		f.do(http.MethodPost, initiativesPath+"/"+initiative+"/archive", `{}`), http.StatusOK)
	before := f.state()

	got := f.getMilestone(a)
	if !got.Archived {
		t.Errorf("got %+v", got)
	}
	ids := func(query string) []string {
		t.Helper()
		var out []string
		for _, m := range list[service.MilestoneView](f.identityFixture, milestonesPath+query).Items {
			out = append(out, m.ID)
		}
		return out
	}
	for query, want := range map[string][]string{
		"": nil, "?initiative_id=" + initiative: nil,
		"?include_archived=true": {a}, "?include_archived=true&initiative_id=" + initiative: {a},
	} {
		if listed := ids(query); !slices.Equal(listed, want) {
			t.Errorf("list %q = %v, want %v", query, listed, want)
		}
	}

	wantError(t, f.do(http.MethodPost, milestonesPath, `{"initiative_id":"`+initiative+`","title":"x"}`),
		http.StatusConflict, codeArchived)
	for _, body := range []string{`{"title":"x"}`, `{"depends_on":[]}`} {
		wantError(t, f.do(http.MethodPatch, one, body), http.StatusConflict, codeArchived)
	}
	if after := f.state(); after != before {
		t.Errorf("a refused request changed %s to %s", before, after)
	}
	decoded[service.DeleteView](t, f.do(http.MethodDelete, one, ""), http.StatusOK)
}

func TestDeleteMilestone(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	initiative := f.initiative("alpha", "Shop").ID
	a := f.createMilestone("alpha", initiative, "A").ID
	b := f.createMilestone("alpha", initiative, "B").ID
	c := f.createMilestone("alpha", initiative, "C").ID
	f.task(a, "Add")
	decoded[service.MilestoneView](t,
		f.do(http.MethodPatch, milestonesPath+"/"+c, `{"depends_on":["`+b+`"]}`), http.StatusOK)
	before := f.state()

	for _, id := range []string{a, b} {
		for _, query := range []string{"", "?force=false", "?dry_run=true"} {
			wantError(t, f.do(http.MethodDelete, milestonesPath+"/"+id+query, ""), http.StatusConflict, codeNeedsForce)
		}
	}
	for id, want := range map[string]service.DeleteView{
		a: {ID: a, Kind: "milestone", Deleted: map[string]int{"tasks": 1}},
		b: {ID: b, Kind: "milestone", Deleted: map[string]int{}, Dependents: []string{c + " depends on " + b}},
	} {
		one := milestonesPath + "/" + id
		preview := decoded[service.DeleteView](t, f.do(http.MethodDelete, one+"?dry_run=true&force=true", ""), http.StatusOK)
		if !reflect.DeepEqual(preview, want) {
			t.Errorf("dry run = %+v, want %+v", preview, want)
		}
		f.getMilestone(id)
	}
	if got := f.state(); got != before {
		t.Errorf("a dry run or a refusal changed %s to %s", before, got)
	}

	for _, id := range []string{a, b} {
		one := milestonesPath + "/" + id
		got := decoded[service.DeleteView](t, f.do(http.MethodDelete, one+"?force=true", ""), http.StatusOK)
		if got.ID != id {
			t.Errorf("delete = %+v", got)
		}
		wantError(t, f.do(http.MethodGet, one, ""), http.StatusNotFound, codeNotFound)
	}
	if got := f.getMilestone(c); got.DependsOn != nil {
		t.Errorf("still depends on %v", got.DependsOn)
	}
	got := decoded[service.DeleteView](t, f.do(http.MethodDelete, milestonesPath+"/"+c, ""), http.StatusOK)
	if got.ID != c {
		t.Errorf("delete = %+v", got)
	}
}

func TestMilestonePaging(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	shop := f.initiative("alpha", "Shop").ID
	docs := f.initiative("alpha", "Docs").ID
	var shops, others []string
	for i := range 4 {
		shops = append(shops, f.createMilestone("alpha", shop, "S"+strconv.Itoa(i)).ID)
		others = append(others, f.createMilestone("alpha", docs, "D"+strconv.Itoa(i)).ID)
	}
	f.createMilestone("beta", f.initiative("beta", "Elsewhere").ID, "E")
	id := func(v service.MilestoneView) string { return v.ID }

	all := slices.Concat(shops, others)
	for _, limit := range []int{1, 3, 4, 8, 500} {
		if got := walk(f.identityFixture, milestonesPath, limit, id); !slices.Equal(got, all) {
			t.Errorf("limit %d: %v, want %v", limit, got, all)
		}
		if got := walk(f.identityFixture, milestonesPath+"?initiative_id="+docs, limit, id); !slices.Equal(got, others) {
			t.Errorf("limit %d of %s: %v, want %v", limit, docs, got, others)
		}
	}
	first := list[service.MilestoneView](f.identityFixture, milestonesPath+"?limit=1")
	wantError(t, f.do(http.MethodGet, milestonesPath+"?initiative_id="+docs+"&cursor="+first.NextCursor, ""),
		http.StatusBadRequest, codeInvalid)
}

func TestMilestoneIfMatch(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	a := f.createMilestone("alpha", f.initiative("alpha", "Shop").ID, "A").ID
	one := milestonesPath + "/" + a

	stale := f.do(http.MethodGet, one, "").Header().Get("ETag")
	// A task changes the derived status and counts, and so the tag.
	f.task(a, "Add")
	current := f.do(http.MethodGet, one, "").Header().Get("ETag")
	if stale == "" || current == stale {
		t.Fatalf("tags %q and %q", stale, current)
	}

	before := f.state()
	for _, tag := range []string{stale, "W/" + current, `"other"`, ""} {
		for _, c := range []struct{ method, target, body string }{
			{http.MethodPatch, one, `{"title":"Lost"}`},
			{http.MethodDelete, one + "?force=true", ""},
			{http.MethodDelete, one + "?force=true&dry_run=true", ""},
		} {
			wantError(t, f.do(c.method, c.target, c.body, ifMatchHeader, tag),
				http.StatusPreconditionFailed, codeVersionMismatch)
		}
	}
	if got := f.state(); got != before {
		t.Errorf("a stale request changed %s to %s", before, got)
	}

	w := f.do(http.MethodPatch, one, `{"title":"B"}`, ifMatchHeader, current)
	decoded[service.MilestoneView](t, w, http.StatusOK)
	next := w.Header().Get("ETag")
	if next == current {
		t.Fatal("the tag did not change")
	}
	decoded[service.DeleteView](t,
		f.do(http.MethodDelete, one+"?force=true&dry_run=true", "", ifMatchHeader, next), http.StatusOK)
	decoded[service.DeleteView](t,
		f.do(http.MethodDelete, one+"?force=true", "", ifMatchHeader, next), http.StatusOK)
	wantError(t, f.do(http.MethodGet, one, ""), http.StatusNotFound, codeNotFound)
}
