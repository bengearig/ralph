package api

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/issuetracker/fake"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/webhook"
)

// archiveFixture is the identity fixture with a write grant for root on alpha,
// two repositories there, a principal bob who reads it, and routes of a project
// that change it without going through the service.
type archiveFixture struct {
	*identityFixture
	bobSecret, bobPrefix string
}

func newArchiveFixture(t *testing.T) *archiveFixture {
	t.Helper()
	f := &archiveFixture{identityFixture: newIdentityFixture(t, nil)}
	ran := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }
	f.server.handleProject(http.MethodGet, "/probe", domain.RoleRead, nil, false, ran)
	f.server.handleProject(http.MethodPost, "/probe", domain.RoleWrite, nil, false, ran)
	f.server.handleProjectAdmin(http.MethodPost, "/probe-admin", nil, false, ran)
	f.grant(f.root, f.alpha, domain.RoleWrite)
	for _, name := range []string{"main", "extra"} {
		w := f.do(http.MethodPost, "/v1/projects/alpha/repositories", `{"name":"`+name+`"}`)
		decoded[service.RepositoryView](t, w, http.StatusCreated)
	}
	bob := f.principal("bob")
	f.grant(bob, f.alpha, domain.RoleRead)
	secret, key := f.key(bob, nil)
	f.bobSecret, f.bobPrefix = secret, key.Prefix
	return f
}

// failDelivery records a failed send of the event and keeps it queued, as a
// processor pass would.
func (f *archiveFixture) failDelivery(name string, eventID int64) {
	f.t.Helper()
	sub, err := f.store.GetWebhookByName(f.t.Context(), f.alpha.ID, name)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.store.CreateDeliveries(f.t.Context(), []event.Delivery{{EventID: eventID, Consumer: webhook.NotifierName}}); err != nil {
		f.t.Fatal(err)
	}
	d := webhook.Delivery{EventID: eventID, SubscriptionID: sub.ID, Attempts: 1, LastError: "boom"}
	if err := f.store.SaveWebhookDelivery(f.t.Context(), &d); err != nil {
		f.t.Fatal(err)
	}
}

func (f *archiveFixture) archive(slug string) service.ProjectView {
	f.t.Helper()
	return decoded[service.ProjectView](f.t, f.do(http.MethodPost, "/v1/projects/"+slug+"/archive", ""), http.StatusOK)
}

func (f *archiveFixture) unarchive(slug string) service.ProjectView {
	f.t.Helper()
	return decoded[service.ProjectView](f.t, f.do(http.MethodPost, "/v1/projects/"+slug+"/unarchive", ""), http.StatusOK)
}

// linkSources gives I-1 and the one-off a source issue, and the server a
// tracker that has it.
func (f *archiveFixture) linkSources() {
	f.t.Helper()
	tracker := fake.New()
	ref := issuetracker.Ref{Provider: tracker.Name(), Namespace: "o", Repository: "r", Number: 1}
	tracker.Set(ref, issuetracker.Issue{Title: "Issue", Body: "text"})
	f.server.tracker = func() (issuetracker.Tracker, error) { return tracker, nil }
	hidden, err := f.store.ListInitiatives(f.t.Context(),
		store.InitiativeFilter{ProjectID: f.alpha.ID, Implicit: store.ImplicitOnly})
	if err != nil || len(hidden) != 1 {
		f.t.Fatalf("hidden initiatives = %v, %v", hidden, err)
	}
	for _, id := range []int64{1, hidden[0].ID} {
		src := domain.InitiativeSource{
			InitiativeID: id, Provider: ref.Provider, Namespace: ref.Namespace, Repository: ref.Repository,
			IssueNumber: ref.Number, CheckedAt: f.clock.Now(),
		}
		if err := f.store.CreateInitiativeSource(f.t.Context(), &src); err != nil {
			f.t.Fatal(err)
		}
	}
}

const archivedMessage = `project "alpha" is archived; an admin must unarchive it first (ralph server project unarchive alpha)`

func TestEveryRouteOnAnArchivedProject(t *testing.T) {
	t.Parallel()
	type call struct {
		target, body string
		status       int
	}
	const refused = http.StatusConflict
	alpha := "/v1/projects/alpha"
	initiative := alpha + "/initiatives/I-1"
	milestone := alpha + "/milestones/M-1"
	task := alpha + "/tasks/T-1"
	oneOff := alpha + "/tasks/T-2"
	hidden := alpha + "/work/milestones/M-2"
	document := alpha + "/documents/D-1"
	routes := map[string]call{
		"GET /v1/projects/{slug}/initiatives":         {alpha + "/initiatives", "", http.StatusOK},
		"POST /v1/projects/{slug}/initiatives":        {alpha + "/initiatives", `{"title":"Next"}`, refused},
		"GET /v1/projects/{slug}/initiatives/{id}":    {initiative, "", http.StatusOK},
		"PATCH /v1/projects/{slug}/initiatives/{id}":  {initiative, `{"title":"Renamed"}`, refused},
		"DELETE /v1/projects/{slug}/initiatives/{id}": {initiative + "?force=true", "", refused},
		"POST /v1/projects/{slug}/initiatives/{id}/archive": {
			initiative + "/archive", `{"promote":"none"}`, refused,
		},
		"POST /v1/projects/{slug}/initiatives/{id}/unarchive": {initiative + "/unarchive", "", refused},
		"GET /v1/projects/{slug}/milestones":                  {alpha + "/milestones", "", http.StatusOK},
		"POST /v1/projects/{slug}/milestones": {
			alpha + "/milestones", `{"initiative_id":"I-1","title":"Next"}`, refused,
		},
		"GET /v1/projects/{slug}/milestones/{id}":    {milestone, "", http.StatusOK},
		"PATCH /v1/projects/{slug}/milestones/{id}":  {milestone, `{"title":"Renamed"}`, refused},
		"DELETE /v1/projects/{slug}/milestones/{id}": {milestone + "?force=true", "", refused},
		"GET /v1/projects/{slug}/status":             {alpha + "/status", "", http.StatusOK},
		"GET /v1/projects/{slug}/tasks":              {alpha + "/tasks", "", http.StatusOK},
		"POST /v1/projects/{slug}/tasks": {
			alpha + "/tasks", `{"milestone_id":"M-1","title":"Next"}`, refused,
		},
		"GET /v1/projects/{slug}/milestones/{id}/next-task": {milestone + "/next-task", "", http.StatusOK},
		"GET /v1/projects/{slug}/tasks/{id}":                {task, "", http.StatusOK},
		"PATCH /v1/projects/{slug}/tasks/{id}":              {task, `{"title":"Renamed"}`, refused},
		"DELETE /v1/projects/{slug}/tasks/{id}":             {task, "", refused},
		"POST /v1/projects/{slug}/tasks/{id}/status":        {task + "/status", `{"status":"IN_PROGRESS"}`, refused},
		"POST /v1/projects/{slug}/tasks/{id}/notes":         {task + "/notes", `{"body":"More"}`, refused},
		"DELETE /v1/projects/{slug}/notes/{id}":             {alpha + "/notes/N-1", "", refused},
		"GET /v1/projects/{slug}/one-off-tasks":             {alpha + "/one-off-tasks", "", http.StatusOK},
		"POST /v1/projects/{slug}/one-off-tasks": {
			alpha + "/one-off-tasks", `{"title":"Next"}`, refused,
		},
		"POST /v1/projects/{slug}/tasks/{id}/convert": {oneOff + "/convert", "", refused},
		"GET /v1/projects/{slug}/documents":           {alpha + "/documents", "", http.StatusOK},
		"POST /v1/projects/{slug}/documents": {
			alpha + "/documents", `{"kind":"note","title":"Next"}`, refused,
		},
		"GET /v1/projects/{slug}/documents/{id}":            {document, "", http.StatusOK},
		"PATCH /v1/projects/{slug}/documents/{id}":          {document, `{"title":"Renamed"}`, refused},
		"DELETE /v1/projects/{slug}/documents/{id}":         {document, "", refused},
		"POST /v1/projects/{slug}/documents/{id}/archive":   {document + "/archive", "", refused},
		"POST /v1/projects/{slug}/documents/{id}/unarchive": {document + "/unarchive", "", refused},
		"POST /v1/projects/{slug}/documents/{id}/promote":   {document + "/promote", `{}`, refused},
		// D-2 is promoted, so that it can be returned.
		"POST /v1/projects/{slug}/documents/{id}/return": {alpha + "/documents/D-2/return", `{}`, refused},
		"POST /v1/projects/{slug}/initiatives/from-issue": {
			alpha + "/initiatives/from-issue", `{"issue":"o/r#1"}`, refused,
		},
		"POST /v1/projects/{slug}/one-off-tasks/from-issue": {
			alpha + "/one-off-tasks/from-issue", `{"issue":"o/r#1"}`, refused,
		},
		"GET /v1/projects/{slug}/initiatives/{id}/source":             {initiative + "/source", "", http.StatusOK},
		"POST /v1/projects/{slug}/initiatives/{id}/source/check":      {initiative + "/source/check", "", refused},
		"POST /v1/projects/{slug}/initiatives/{id}/source/accept":     {initiative + "/source/accept", "", refused},
		"POST /v1/projects/{slug}/initiatives/{id}/source/refresh":    {initiative + "/source/refresh", "", refused},
		"GET /v1/projects/{slug}/tasks/{id}/source":                   {oneOff + "/source", "", http.StatusOK},
		"POST /v1/projects/{slug}/tasks/{id}/source/check":            {oneOff + "/source/check", "", refused},
		"POST /v1/projects/{slug}/tasks/{id}/source/accept":           {oneOff + "/source/accept", "", refused},
		"POST /v1/projects/{slug}/tasks/{id}/source/refresh":          {oneOff + "/source/refresh", "", refused},
		"GET /v1/projects/{slug}/cards":                               {alpha + "/cards", "", http.StatusOK},
		"GET /v1/projects/{slug}/initiatives/{id}/cards":              {initiative + "/cards", "", http.StatusOK},
		"GET /v1/projects/{slug}/milestones/{id}/cards":               {milestone + "/cards", "", http.StatusOK},
		"GET /v1/projects/{slug}/tasks/{id}/cards":                    {task + "/cards", "", http.StatusOK},
		"POST /v1/projects/{slug}/card-jobs/sync":                     {alpha + "/card-jobs/sync", `{}`, refused},
		"POST /v1/projects/{slug}/card-jobs/reconcile":                {alpha + "/card-jobs/reconcile", `{}`, refused},
		"GET /v1/projects/{slug}/card-jobs":                           {alpha + "/card-jobs", "", http.StatusOK},
		"GET /v1/projects/{slug}/card-jobs/{id}":                      {alpha + "/card-jobs/1", "", http.StatusOK},
		"GET /v1/projects/{slug}/work/{id}":                           {alpha + "/work/T-2", "", http.StatusOK},
		"GET /v1/projects/{slug}/work/initiatives/{id}":               {alpha + "/work/initiatives/I-2", "", http.StatusOK},
		"GET /v1/projects/{slug}/work/milestones":                     {alpha + "/work/milestones", "", http.StatusOK},
		"GET /v1/projects/{slug}/work/milestones/{id}":                {hidden, "", http.StatusOK},
		"GET /v1/projects/{slug}/work/milestones/{id}/ref":            {hidden + "/ref", "", http.StatusOK},
		"GET /v1/projects/{slug}/work/milestones/{id}/next-task":      {alpha + "/work/milestones/M-1/next-task", "", http.StatusOK},
		"GET /v1/projects/{slug}/work/milestones/{id}/repository":     {hidden + "/repository", "", http.StatusOK},
		"GET /v1/projects/{slug}/work/milestones/{id}/initiative-git": {hidden + "/initiative-git", "", http.StatusOK},
		"GET /v1/projects/{slug}/work/milestones/{id}/writable":       {hidden + "/writable", "", refused},
		"GET /v1/projects/{slug}/work/tasks":                          {alpha + "/work/tasks", "", http.StatusOK},
		"PUT /v1/projects/{slug}/work/milestones/{id}/git":            {hidden + "/git", `{"branch":"b","base_commit":"","head_commit":""}`, refused},
		"PUT /v1/projects/{slug}/work/milestones/{id}/head":           {hidden + "/head", `{"head_commit":""}`, refused},
		"PUT /v1/projects/{slug}/work/milestones/{id}/pull-request": {
			hidden + "/pull-request", `{"provider":"github","namespace":"o","repository":"r","number":1}`, refused,
		},
		"DELETE /v1/projects/{slug}/work/milestones/{id}/pull-request": {hidden + "/pull-request", "", refused},
		"PUT /v1/projects/{slug}/work/milestones/{id}/merged": {
			hidden + "/merged", `{"merged_at":"2026-01-02T03:04:05Z"}`, refused,
		},
		"POST /v1/projects/{slug}/work/milestones/{id}/drift-resolution": {
			hidden + "/drift-resolution", `{"expected":{"branch":"","base_commit":"","head_commit":""}}`, refused,
		},
		"GET /v1/projects/{slug}/claims": {alpha + "/claims", "", http.StatusOK},
		"PUT /v1/projects/{slug}/work/milestones/{id}/claim": {
			hidden + "/claim", `{"holder":"a","host":"h"}`, refused,
		},
		"DELETE /v1/projects/{slug}/work/milestones/{id}/claim":         {hidden + "/claim?holder=a", "", refused},
		"PUT /v1/projects/{slug}/tasks/{id}/commit":                     {task + "/commit", `{"commit":""}`, refused},
		"POST /v1/projects/{slug}/tasks/{id}/reopen":                    {task + "/reopen", `{"reason":"Lost."}`, refused},
		"POST /v1/projects/{slug}/work/initiatives/{id}/source/check":   {alpha + "/work/initiatives/I-2/source/check", "", refused},
		"POST /v1/projects/{slug}/work/initiatives/{id}/source/accept":  {alpha + "/work/initiatives/I-2/source/accept", "", refused},
		"POST /v1/projects/{slug}/work/initiatives/{id}/source/refresh": {alpha + "/work/initiatives/I-2/source/refresh", "", refused},
		"GET /v1/projects/{slug}/initiatives/{id}/git":                  {initiative + "/git", "", http.StatusOK},
		"PUT /v1/projects/{slug}/initiatives/{id}/git":                  {initiative + "/git", `{"branch":"b","base_commit":"` + strings.Repeat("a", 40) + `"}`, refused},
		"DELETE /v1/projects/{slug}/initiatives/{id}/git":               {initiative + "/git", "", refused},
		"GET /v1/projects/{slug}/milestones/{id}/pull-request-link":     {milestone + "/pull-request-link", "", http.StatusOK},
		"GET /v1/projects/{slug}/writable":                              {alpha + "/writable", "", refused},
		"GET /v1/projects/{slug}/initiatives/{id}/writable":             {initiative + "/writable", "", refused},
		"GET /v1/projects/{slug}/milestones/{id}/writable":              {milestone + "/writable", "", refused},
		"GET /v1/projects/{slug}/initiatives/{id}/card-key":             {initiative + "/card-key", "", http.StatusOK},
		"GET /v1/projects/{slug}/initiatives/{id}/card-request":         {initiative + "/card-request", "", http.StatusOK},
		"GET /v1/projects/{slug}/milestones/{id}/card-key":              {milestone + "/card-key", "", http.StatusOK},
		"GET /v1/projects/{slug}/milestones/{id}/card-request":          {milestone + "/card-request", "", http.StatusOK},
		"GET /v1/projects/{slug}/tasks/{id}/card-key":                   {task + "/card-key", "", http.StatusOK},
		"GET /v1/projects/{slug}/tasks/{id}/card-request":               {task + "/card-request", "", http.StatusOK},
		"GET /v1/projects/{slug}/store-id":                              {alpha + "/store-id", "", http.StatusOK},
		"GET /v1/projects/{slug}/sources/{id}":                          {alpha + "/sources/T-2", "", http.StatusOK},
		"GET /v1/projects/{slug}/sources/initiatives":                   {alpha + "/sources/initiatives", "", http.StatusOK},
		"GET /v1/projects/{slug}/sources/one-off-tasks":                 {alpha + "/sources/one-off-tasks", "", http.StatusOK},
		"GET /v1/projects/{slug}/plan/files":                            {alpha + "/plan/files", "", http.StatusOK},
		"GET /v1/projects/{slug}/imports":                               {alpha + "/imports", "", http.StatusOK},
		"POST /v1/projects/{slug}/imports":                              {alpha + "/imports", `{"files":[]}`, refused},
		"GET /v1/projects/{slug}/imports/record":                        {alpha + "/imports/record?path=a.md", "", http.StatusOK},
		"POST /v1/projects/{slug}/imports/as-new":                       {alpha + "/imports/as-new", `{"files":[]}`, refused},
		"POST /v1/projects/{slug}/imports/resolve":                      {alpha + "/imports/resolve", `{"path":"a.md","status":"done"}`, refused},
		"POST /v1/projects/{slug}/imports/tasks": {
			alpha + "/imports/tasks", `{"milestone_id":"M-1","title":"Old","status":"DONE","reason":"r"}`, refused,
		},
		healthRoute:                             {"/v1/health", "", http.StatusOK},
		openAPIRoute:                            {"/v1/openapi.yaml", "", http.StatusOK},
		"GET /v1/projects":                      {"/v1/projects", "", http.StatusOK},
		"POST /v1/projects":                     {"/v1/projects", `{"name":"Beta"}`, http.StatusCreated},
		"GET /v1/admin/projects/{slug}":         {"/v1/admin/projects/alpha", "", http.StatusOK},
		"GET /v1/projects/{slug}":               {alpha, "", http.StatusOK},
		"PATCH /v1/projects/{slug}":             {alpha, `{"name":"Renamed"}`, refused},
		"POST /v1/projects/{slug}/archive":      {alpha + "/archive", "", http.StatusOK},
		"POST /v1/projects/{slug}/unarchive":    {alpha + "/unarchive", "", http.StatusOK},
		"DELETE /v1/projects/{slug}":            {alpha + "?confirm=alpha", "", http.StatusOK},
		"GET /v1/projects/{slug}/probe":         {alpha + "/probe", "", http.StatusNoContent},
		"POST /v1/projects/{slug}/probe":        {alpha + "/probe", "", refused},
		"POST /v1/projects/{slug}/probe-admin":  {alpha + "/probe-admin", "", refused},
		"POST /v1/projects/{slug}/repositories": {alpha + "/repositories", `{"name":"third"}`, http.StatusCreated},
		"POST /v1/projects/{slug}/repositories/bind": {
			alpha + "/repositories/bind", `{"name":"third","remote_url":"https://example.com/o/r"}`, http.StatusCreated,
		},
		"PATCH /v1/projects/{slug}/repositories/{id}": {
			alpha + "/repositories/R-2", `{"base_branch":"trunk"}`, http.StatusOK,
		},
		"POST /v1/projects/{slug}/repositories/{id}/primary": {alpha + "/repositories/R-2/primary", "", http.StatusOK},
		"DELETE /v1/projects/{slug}/repositories/{id}":       {alpha + "/repositories/R-2", "", http.StatusNoContent},
		"GET /v1/projects/{slug}/search":                     {alpha + "/search?query=shop", "", http.StatusOK},
		"GET /v1/projects/{slug}/index":                      {alpha + "/index", "", http.StatusOK},
		"GET /v1/projects/{slug}/events":                     {alpha + "/events", "", http.StatusOK},
		"GET /v1/projects/{slug}/events/{id}":                {alpha + "/events/1", "", http.StatusOK},
		"GET /v1/projects/{slug}/webhooks":                   {alpha + "/webhooks", "", http.StatusOK},
		"POST /v1/projects/{slug}/webhooks": {
			alpha + "/webhooks", `{"name":"next","url":"https://example.com/hook","secret_env":"S"}`, refused,
		},
		"POST /v1/projects/{slug}/webhooks/{name}/activate":   {alpha + "/webhooks/hook/activate", "", refused},
		"POST /v1/projects/{slug}/webhooks/{name}/deactivate": {alpha + "/webhooks/hook/deactivate", "", refused},
		"DELETE /v1/projects/{slug}/webhooks/{name}":          {alpha + "/webhooks/hook", "", refused},
		"POST /v1/projects/{slug}/webhooks/{name}/test":       {alpha + "/webhooks/hook/test", "", refused},
		"GET /v1/projects/{slug}/webhook-deliveries":          {alpha + "/webhook-deliveries", "", http.StatusOK},
		"POST /v1/projects/{slug}/webhooks/{name}/deliveries/{event_id}/retry": {
			alpha + "/webhooks/hook/deliveries/1/retry", "", refused,
		},
		"GET /v1/principals":                 {"/v1/principals", "", http.StatusOK},
		"POST /v1/principals":                {"/v1/principals", `{"name":"carol"}`, http.StatusCreated},
		"GET /v1/principals/{name}":          {"/v1/principals/bob", "", http.StatusOK},
		"PATCH /v1/principals/{name}":        {"/v1/principals/bob", `{"admin":true}`, http.StatusOK},
		"POST /v1/principals/{name}/disable": {"/v1/principals/bob/disable", "", http.StatusOK},
		"POST /v1/principals/{name}/enable":  {"/v1/principals/bob/enable", "", http.StatusOK},
		"GET /v1/principals/{name}/keys":     {"/v1/principals/bob/keys", "", http.StatusOK},
		"POST /v1/principals/{name}/keys":    {"/v1/principals/bob/keys", `{"name":"ci"}`, http.StatusCreated},
		"GET /v1/keys":                       {"/v1/keys", "", http.StatusOK},
		"POST /v1/keys/{prefix}/revoke":      {"/v1/keys/BOB/revoke", "", http.StatusOK},
		"GET /v1/grants":                     {"/v1/grants", "", http.StatusOK},
		"PUT /v1/grants/{principal}/{project}": {
			"/v1/grants/bob/alpha", `{"role":"write"}`, http.StatusOK,
		},
		"DELETE /v1/grants/{principal}/{project}": {"/v1/grants/bob/alpha", "", http.StatusNoContent},
	}

	// TestMCPOnAnArchivedProject covers MCP, whose requests are not the API's.
	registered := slices.DeleteFunc(slices.Clone(newArchiveFixture(t).server.patterns),
		func(route string) bool { return route == mcpRoute })
	for _, pattern := range registered {
		if _, ok := routes[pattern]; !ok {
			t.Errorf("route %q is not listed: say what it answers for an archived project", pattern)
		}
	}
	if len(registered) != len(routes) {
		t.Errorf("%d routes are registered and %d listed", len(registered), len(routes))
	}

	for pattern, c := range routes {
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()
			f := newArchiveFixture(t)
			f.server.healthy = healthy
			f.server.services = appservice.NewFactory(f.store, jiraConfig(t), nil)
			w := f.do(http.MethodPost, alpha+"/initiatives", `{"title":"Shop"}`)
			decoded[service.InitiativeView](t, w, http.StatusCreated)
			w = f.do(http.MethodPost, alpha+"/milestones", `{"initiative_id":"I-1","title":"First"}`)
			decoded[service.MilestoneView](t, w, http.StatusCreated)
			w = f.do(http.MethodPost, alpha+"/tasks",
				`{"milestone_id":"M-1","title":"Build","description":"d","acceptance_criteria":"c"}`)
			decoded[service.TaskView](t, w, http.StatusCreated)
			w = f.do(http.MethodPost, task+"/status", `{"status":"TODO"}`)
			decoded[service.TaskView](t, w, http.StatusOK)
			w = f.do(http.MethodPost, task+"/notes", `{"body":"Seen"}`)
			decoded[service.TaskView](t, w, http.StatusCreated)
			w = f.do(http.MethodPost, alpha+"/one-off-tasks", `{"title":"Fix"}`)
			decoded[service.TaskView](t, w, http.StatusCreated)
			for _, title := range []string{"Design", "Shared"} {
				w = f.do(http.MethodPost, alpha+"/documents",
					`{"initiative_id":"I-1","kind":"design","title":"`+title+`"}`)
				decoded[service.DocumentView](t, w, http.StatusCreated)
			}
			w = f.do(http.MethodPost, alpha+"/documents/D-2/promote", `{}`)
			decoded[service.DocumentView](t, w, http.StatusOK)
			w = f.do(http.MethodPost, alpha+"/webhooks",
				`{"name":"hook","url":"https://example.invalid/hook","secret_env":"S"}`)
			decoded[service.WebhookView](t, w, http.StatusCreated)
			w = f.do(http.MethodPost, alpha+"/imports", `{"files":[{"path":"a.md","content":"A"}]}`)
			decoded[queuedImportsView](t, w, http.StatusOK)
			f.failDelivery("hook", 1)
			f.linkSources()
			job := taskmanager.Job{ProjectID: f.alpha.ID, Kind: taskmanager.JobSync}
			if err := f.store.CreateCardJob(t.Context(), &job); err != nil {
				t.Fatal(err)
			}
			// Only a DONE task can be reopened.
			if strings.HasSuffix(pattern, "/reopen") {
				for _, status := range []string{"IN_PROGRESS", "DONE"} {
					w = f.do(http.MethodPost, task+"/status", `{"status":"`+status+`"}`)
					decoded[service.TaskView](t, w, http.StatusOK)
				}
			}
			f.archive("alpha")
			method, _, _ := strings.Cut(pattern, " ")
			if c.target == "/v1/keys/BOB/revoke" {
				c.target = "/v1/keys/" + f.bobPrefix + "/revoke"
			}

			w = f.do(method, c.target, c.body)
			if c.status != refused {
				if w.Code != c.status {
					t.Errorf("got %d %s, want %d", w.Code, w.Body, c.status)
				}
				return
			}
			if detail := wantError(t, w, refused, codeArchived); detail.Message != archivedMessage {
				t.Errorf("message = %q", detail.Message)
			}
			f.unarchive("alpha")
			if w := f.do(method, c.target, c.body); w.Code >= http.StatusMultipleChoices {
				t.Errorf("after unarchiving: got %d %s", w.Code, w.Body)
			}
		})
	}
}

func TestArchiveAndUnarchiveProject(t *testing.T) {
	t.Parallel()
	f := newArchiveFixture(t)
	beta := f.project("beta")
	f.grant(f.root, beta, domain.RoleWrite)
	before := f.getAnyProject("alpha")

	first := f.archive("alpha")
	if first.ArchivedAt == "" || first.Slug != "alpha" || len(first.Repositories) != 2 {
		t.Errorf("archived %+v", first)
	}
	f.clock.advance(time.Hour)
	if again := f.archive("alpha"); again.ArchivedAt != first.ArchivedAt {
		t.Errorf("archiving again moved archived_at from %s to %s", first.ArchivedAt, again.ArchivedAt)
	}
	member := decoded[service.ProjectView](t, f.send(f.bobSecret, http.MethodGet, "/v1/projects/alpha", ""), http.StatusOK)
	if member.ArchivedAt != first.ArchivedAt {
		t.Errorf("a member sees archived_at %q, want %q", member.ArchivedAt, first.ArchivedAt)
	}
	for _, p := range list[service.ProjectView](f.identityFixture, "/v1/projects").Items {
		if (p.ArchivedAt != "") != (p.Slug == "alpha") {
			t.Errorf("listed %s with archived_at %q", p.Slug, p.ArchivedAt)
		}
	}
	// The read grant is refused for what it is, not for the project's state.
	wantError(t, f.send(f.bobSecret, http.MethodPost, "/v1/projects/alpha/probe", ""), http.StatusForbidden, codeForbidden)
	for _, target := range []string{"/v1/projects/beta/probe", "/v1/projects/beta/probe-admin"} {
		if w := f.do(http.MethodPost, target, ""); w.Code != http.StatusNoContent {
			t.Errorf("%s: got %d %s, want the other project writable", target, w.Code, w.Body)
		}
	}
	w := f.do(http.MethodPatch, "/v1/projects/beta", `{"name":"Second"}`)
	if v := decoded[service.ProjectView](t, w, http.StatusOK); v.Name != "Second" || v.ArchivedAt != "" {
		t.Errorf("renamed beta %+v", v)
	}

	for range 2 {
		after := f.unarchive("alpha")
		if !reflect.DeepEqual(after, before) {
			t.Errorf("unarchived %+v, want %+v", after, before)
		}
	}
}

func TestArchiveRefusals(t *testing.T) {
	t.Parallel()
	f := newArchiveFixture(t)
	for _, action := range []string{"archive", "unarchive"} {
		target := "/v1/projects/alpha/" + action
		wantError(t, f.do(http.MethodPost, "/v1/projects/nothing/"+action, ""), http.StatusNotFound, codeNotFound)
		wantNotAdmin(t, f.send(f.bobSecret, http.MethodPost, target, ""))
		wantNotAdmin(t, f.send(f.bobSecret, http.MethodPost, "/v1/projects/nothing/"+action, ""))
		wantError(t, f.do(http.MethodPost, target, `{}`), http.StatusBadRequest, codeInvalid)
		wantError(t, f.do(http.MethodPost, target+"?force=true", ""), http.StatusBadRequest, codeInvalid)
		wantError(t, f.do(http.MethodPost, target, "", "If-Match", "*"), http.StatusBadRequest, codeInvalid)
	}
	if v := f.getAnyProject("alpha"); v.ArchivedAt != "" {
		t.Errorf("a refused request archived the project at %s", v.ArchivedAt)
	}
}
