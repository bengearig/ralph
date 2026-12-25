package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/issuetracker/fake"
	"github.com/bengearig/ralph/internal/processor"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/version"
)

func loadDescription(t *testing.T) *openapi3.T {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromData(openAPIDocument)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// describedRoutes returns the operations of doc as the mux writes patterns.
func describedRoutes(doc *openapi3.T) []string {
	var routes []string
	for path, item := range doc.Paths.Map() {
		for method := range item.Operations() {
			routes = append(routes, method+" "+path)
		}
	}
	slices.Sort(routes)
	return routes
}

// compareRoutes returns the registered routes that are not described, and the
// described ones that are not registered.
func compareRoutes(registered, described []string) (undescribed, unregistered []string) {
	without := func(of, in []string) []string {
		var out []string
		for _, route := range of {
			if !slices.Contains(in, route) {
				out = append(out, route)
			}
		}
		slices.Sort(out)
		return out
	}
	return without(registered, described), without(described, registered)
}

func TestCompareRoutes(t *testing.T) {
	t.Parallel()
	const a, b, c = "GET /v1/a", "POST /v1/a", "GET /v1/b/{id}"
	for name, tt := range map[string]struct {
		registered, described     []string
		undescribed, unregistered []string
	}{
		"same, in any order":     {[]string{a, b}, []string{b, a}, nil, nil},
		"missing from the file":  {[]string{a, c}, []string{a}, []string{c}, nil},
		"not registered":         {[]string{a}, []string{a, c}, nil, []string{c}},
		"another method":         {[]string{a}, []string{b}, []string{a}, []string{b}},
		"another parameter name": {[]string{c}, []string{"GET /v1/b/{name}"}, []string{c}, []string{"GET /v1/b/{name}"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			undescribed, unregistered := compareRoutes(tt.registered, tt.described)
			if !slices.Equal(undescribed, tt.undescribed) || !slices.Equal(unregistered, tt.unregistered) {
				t.Errorf("got %q and %q, want %q and %q", undescribed, unregistered, tt.undescribed, tt.unregistered)
			}
		})
	}
}

func TestDescriptionHasEveryRoute(t *testing.T) {
	t.Parallel()
	registered := newServer(testOptions(io.Discard)).patterns
	if !slices.Contains(registered, mcpRoute) {
		t.Errorf("%q is not registered", mcpRoute)
	}
	// MCP has its own protocol, which the description of the API does not cover.
	registered = slices.DeleteFunc(slices.Clone(registered), func(route string) bool { return route == mcpRoute })
	undescribed, unregistered := compareRoutes(registered, describedRoutes(loadDescription(t)))
	for _, route := range undescribed {
		t.Errorf("%q is registered and not in openapi.yaml", route)
	}
	for _, route := range unregistered {
		t.Errorf("%q is in openapi.yaml and not registered", route)
	}
}

func TestDescriptionIsOpenAPI(t *testing.T) {
	t.Parallel()
	doc := loadDescription(t)
	if !strings.HasPrefix(doc.OpenAPI, "3.") {
		t.Errorf("openapi = %q", doc.OpenAPI)
	}
	if err := doc.Validate(t.Context()); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for path, item := range doc.Paths.Map() {
		for method, op := range item.Operations() {
			route := method + " " + path
			if other, taken := ids[op.OperationID]; taken || op.OperationID == "" {
				t.Errorf("%s: operationId %q is empty or also that of %s", route, op.OperationID, other)
			}
			ids[op.OperationID] = route
		}
	}
}

func TestServeDescription(t *testing.T) {
	t.Parallel()
	h := New(testOptions(io.Discard))
	for name, authorization := range map[string]string{"no key": "", "a bad key": "Bearer nonsense"} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/openapi.yaml", nil)
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK || w.Body.String() != string(openAPIDocument) {
			t.Errorf("%s: got %d, %d bytes; want the %d committed", name, w.Code, w.Body.Len(), len(openAPIDocument))
		}
		if got := w.Header().Get("Content-Type"); got != "application/yaml" {
			t.Errorf("%s: Content-Type = %q", name, got)
		}
	}
	wantError(t, serve(t, h, http.MethodGet, "/v1/openapi.yaml?nope=1", "", ""), http.StatusBadRequest, codeInvalid)
	wantError(t, serve(t, h, http.MethodGet, "/v1/openapi.yaml", "", "{}"), http.StatusBadRequest, codeInvalid)
}

// closeSchemas refuses the properties a schema does not name, so that a response
// with an undescribed field fails. The published document leaves them open, as
// fields may be added.
func closeSchemas(doc *openapi3.T) {
	for _, ref := range doc.Components.Schemas {
		s := ref.Value
		if len(s.Properties) > 0 && s.AdditionalProperties.Has == nil && s.AdditionalProperties.Schema == nil {
			s.AdditionalProperties.Has = new(bool)
		}
	}
}

// closedDescription is parsed once, for the many checkers to read.
var closedDescription = sync.OnceValues(func() (*openapi3.T, error) {
	doc, err := openapi3.NewLoader().LoadFromData(openAPIDocument)
	if err == nil {
		closeSchemas(doc)
	}
	return doc, err
})

// contract checks requests and their responses against the description.
type contract struct {
	t   *testing.T
	doc *openapi3.T
	f   *identityFixture
	// succeeded holds the routes that have had a success response checked.
	succeeded map[string]bool
}

func newContract(t *testing.T, f *identityFixture) *contract {
	t.Helper()
	doc, err := closedDescription()
	if err != nil {
		t.Fatal(err)
	}
	return &contract{t: t, doc: doc, f: f, succeeded: map[string]bool{}}
}

func (c *contract) operation(pattern string) *openapi3.Operation {
	method, path, _ := strings.Cut(pattern, " ")
	item := c.doc.Paths.Value(path)
	if item == nil {
		return nil
	}
	return item.GetOperation(method)
}

// send makes the request, with no Authorization header when secret is empty, and
// checks the response. header holds pairs of a name and a value.
func (c *contract) send(secret, method, target, body string, header ...string) *httptest.ResponseRecorder {
	c.t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequestWithContext(c.t.Context(), method, target, reader)
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i < len(header); i += 2 {
		req.Header.Add(header[i], header[i+1])
	}
	_, pattern := c.f.server.mux.Handler(req)
	w := httptest.NewRecorder()
	c.f.handler.ServeHTTP(w, req)

	what := method + " " + target
	if w.Header().Get(requestIDHeader) == "" {
		c.t.Errorf("%s: no %s", what, requestIDHeader)
	}
	var response *openapi3.ResponseRef
	var op *openapi3.Operation
	switch {
	case pattern != "":
		if op = c.operation(pattern); op == nil {
			c.t.Fatalf("%s: %q is not described", what, pattern)
		}
		response = op.Responses.Status(w.Code)
	case w.Code == http.StatusNotFound:
		response = c.doc.Components.Responses["NotFound"]
	case w.Code == http.StatusMethodNotAllowed:
		response = c.doc.Components.Responses["MethodNotAllowed"]
	}
	if response == nil {
		c.t.Errorf("%s: status %d is not described (body %s)", what, w.Code, w.Body)
		return w
	}
	c.checkResponse(what, response.Value, w)
	if op != nil && w.Code < http.StatusMultipleChoices {
		c.checkRequest(what, op, req, body)
		c.succeeded[pattern] = true
	}
	return w
}

func (c *contract) checkResponse(what string, response *openapi3.Response, w *httptest.ResponseRecorder) {
	c.t.Helper()
	for name := range response.Headers {
		// Retry-After goes with only one of the codes of its status.
		if name != "Retry-After" && w.Header().Get(name) == "" {
			c.t.Errorf("%s: %d without the %s header", what, w.Code, name)
		}
	}
	if _, described := response.Headers["ETag"]; !described && w.Header().Get("ETag") != "" {
		c.t.Errorf("%s: %d sends an ETag that is not described", what, w.Code)
	}
	if len(response.Content) == 0 {
		if w.Body.Len() != 0 {
			c.t.Errorf("%s: %d has a body and none is described: %s", what, w.Code, w.Body)
		}
		return
	}
	media := response.Content[w.Header().Get("Content-Type")]
	if media == nil {
		c.t.Errorf("%s: %d with Content-Type %q, which is not described", what, w.Code, w.Header().Get("Content-Type"))
		return
	}
	var value any = w.Body.String()
	if w.Header().Get("Content-Type") == "application/json" {
		if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
			c.t.Errorf("%s: %v in %s", what, err, w.Body)
			return
		}
	}
	if err := media.Schema.Value.VisitJSON(value, openapi3.VisitAsResponse()); err != nil {
		c.t.Errorf("%s: %d does not match its schema: %v", what, w.Code, err)
		return
	}
	if body, ok := value.(map[string]any); ok && w.Code >= http.StatusBadRequest {
		if detail, ok := body["error"].(map[string]any); ok {
			if code, _ := detail["code"].(string); !strings.Contains(*response.Description, "`"+code+"`") {
				c.t.Errorf("%s: %d does not list the code %q", what, w.Code, code)
			}
		}
	}
}

// checkRequest checks that a request the API accepted is one the description
// allows.
func (c *contract) checkRequest(what string, op *openapi3.Operation, req *http.Request, body string) {
	c.t.Helper()
	for name := range req.URL.Query() {
		if op.Parameters.GetByInAndName(openapi3.ParameterInQuery, name) == nil && op.OperationID != "getHealth" {
			c.t.Errorf("%s: query parameter %q is not described", what, name)
		}
	}
	if body == "" {
		return
	}
	var value any
	if err := json.Unmarshal([]byte(body), &value); err != nil {
		c.t.Fatalf("%s: %v", what, err)
	}
	if op.RequestBody == nil {
		c.t.Errorf("%s: a request body is not described", what)
		return
	}
	schema := op.RequestBody.Value.Content["application/json"].Schema.Value
	if err := schema.VisitJSON(value, openapi3.VisitAsRequest()); err != nil {
		c.t.Errorf("%s: the accepted body does not match its schema: %v", what, err)
	}
}

// ok sends as root and requires the status.
func (c *contract) ok(status int, method, target, body string) *httptest.ResponseRecorder {
	c.t.Helper()
	w := c.send(c.f.rootSecret, method, target, body)
	if w.Code != status {
		c.t.Fatalf("%s %s: got %d %s, want %d", method, target, w.Code, w.Body, status)
	}
	return w
}

func decodeAs[T any](c *contract, w *httptest.ResponseRecorder) T {
	c.t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		c.t.Fatalf("body %s: %v", w.Body, err)
	}
	return v
}

func TestEveryOperationMatchesItsSchema(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	f.server.services = appservice.NewFactory(f.store, jiraConfig(t), nil)
	f.server.env = func(string) (string, bool) { return hookSecret, true }
	tracker := fake.New()
	f.server.tracker = func() (issuetracker.Tracker, error) { return tracker, nil }
	issue := func(n int, title, body string) {
		tracker.Set(issuetracker.Ref{Provider: tracker.Name(), Namespace: "o", Repository: "r", Number: n},
			issuetracker.Issue{Title: title, Body: body, Revision: "1", URL: "https://example.com/o/r/issues/1"})
	}
	issue(1, "Web shop", "Sell things.")
	issue(2, "Broken link", "Fix it.")
	receiver := newHookReceiver(t)
	c := newContract(t, f.identityFixture)

	const (
		ok, created, accepted, empty = http.StatusOK, http.StatusCreated, http.StatusAccepted, http.StatusNoContent
		get, post, patch, del        = http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete
		alpha                        = "/v1/projects/alpha"
	)

	c.ok(ok, get, "/v1/health", "")
	c.ok(ok, get, "/v1/openapi.yaml", "")

	c.ok(created, post, "/v1/projects", `{"name":"Gamma","slug":"gamma"}`)
	c.ok(ok, get, "/v1/projects?limit=1", "")
	c.ok(ok, get, "/v1/admin/projects/alpha", "")
	c.ok(ok, patch, alpha, `{"name":"Alpha"}`)
	c.ok(created, post, alpha+"/repositories", `{"name":"main","remote_url":"https://example.com/o/r.git","base_branch":"main"}`)
	c.ok(created, post, alpha+"/repositories", `{"name":"extra","primary":false}`)
	c.ok(ok, post, alpha+"/repositories/bind", `{"name":"other","remote_url":"git@example.com:o/r"}`)
	c.ok(created, post, alpha+"/repositories/bind", `{"name":"other","remote_url":"git@example.com:o/other"}`)
	c.ok(ok, patch, alpha+"/repositories/R-2", `{"base_branch":"trunk","name":null}`)
	c.ok(ok, post, alpha+"/repositories/R-2/primary", "")
	c.ok(ok, get, alpha, "")
	c.ok(empty, del, alpha+"/repositories/R-1", "")

	c.ok(created, post, "/v1/principals", `{"name":"carol","admin":false}`)
	c.ok(ok, get, "/v1/principals?limit=1", "")
	c.ok(ok, get, "/v1/principals/carol", "")
	c.ok(ok, patch, "/v1/principals/carol", `{"admin":true}`)
	key := decodeAs[identity.NewKey](c, c.ok(created, post, "/v1/principals/carol/keys", `{"name":"ci","expires":"90d"}`))
	c.ok(ok, post, "/v1/principals/carol/disable", "")
	c.ok(ok, get, "/v1/principals/carol", "")
	c.ok(ok, get, "/v1/principals/carol/keys", "")
	c.ok(ok, post, "/v1/principals/carol/enable", "")
	c.ok(ok, post, "/v1/keys/"+key.Prefix+"/revoke", "")
	c.ok(ok, get, "/v1/keys", "")
	c.ok(ok, http.MethodPut, "/v1/grants/carol/alpha", `{"role":"read"}`)
	c.ok(ok, get, "/v1/grants?principal=carol&project=alpha", "")
	c.ok(empty, del, "/v1/grants/carol/alpha", "")

	in := decodeAs[service.InitiativeView](c, c.ok(created, post, alpha+"/initiatives",
		`{"title":"Shop","slug":"shop","brief":"Sell.","parent_card":"A-1","sprint":"s1"}`))
	c.ok(created, post, alpha+"/initiatives", `{"title":"Other"}`)
	c.ok(ok, get, alpha+"/initiatives?limit=1&include_archived=true", "")
	c.ok(ok, patch, alpha+"/initiatives/"+in.ID, `{"title":"Web shop","brief":null}`)

	first := decodeAs[service.MilestoneView](c, c.ok(created, post, alpha+"/milestones",
		`{"initiative_id":"`+in.ID+`","title":"First","description":"d","position":0}`))
	second := decodeAs[service.MilestoneView](c, c.ok(created, post, alpha+"/milestones",
		`{"initiative_id":"`+in.ID+`","title":"Second","depends_on":["`+first.ID+`"]}`))
	c.ok(ok, get, alpha+"/milestones?initiative_id="+in.ID, "")
	c.ok(ok, get, alpha+"/milestones/"+second.ID, "")
	c.ok(ok, patch, alpha+"/milestones/"+second.ID, `{"depends_on":[],"title":null,"position":1}`)

	task := decodeAs[service.TaskView](c, c.ok(created, post, alpha+"/tasks",
		`{"milestone_id":"`+first.ID+`","title":"Build","description":"d","acceptance_criteria":"c"}`))
	taskPath := alpha + "/tasks/" + task.ID
	c.ok(ok, post, taskPath+"/status", `{"status":"TODO"}`)
	c.ok(ok, get, alpha+"/milestones/"+first.ID+"/next-task", "")
	c.ok(ok, post, taskPath+"/status", `{"status":"IN_PROGRESS"}`)
	c.ok(ok, post, taskPath+"/status", `{"status":"BLOCKED","reason":"Waiting."}`)
	noted := decodeAs[service.TaskView](c, c.ok(created, post, taskPath+"/notes", `{"body":"Seen","kind":"ITERATION"}`))
	c.ok(ok, get, taskPath, "")
	c.ok(ok, patch, taskPath, `{"title":"Build it"}`)
	c.ok(ok, get, alpha+"/tasks?statuses=BLOCKED&statuses=TODO&milestone_id="+first.ID+"&initiative_id="+in.ID, "")
	c.ok(ok, del, alpha+"/notes/"+noted.Notes[0].ID+"?dry_run=true", "")

	doc := decodeAs[service.DocumentView](c, c.ok(created, post, alpha+"/documents",
		`{"initiative_id":"`+in.ID+`","kind":"design","title":"Design","slug":"design","body":"Text of the shop."}`))
	docPath := alpha + "/documents/" + doc.ID
	c.ok(ok, get, alpha+"/documents?kind=design&initiative_id="+in.ID, "")
	c.ok(ok, get, docPath, "")
	c.ok(ok, patch, docPath, `{"body":"More of the shop.","kind":null}`)
	c.ok(ok, post, docPath+"/archive", "")
	c.ok(ok, post, docPath+"/unarchive", "")
	c.ok(ok, post, docPath+"/promote", `{}`)
	c.ok(ok, get, docPath, "")
	c.ok(ok, post, docPath+"/return", `{"slug":"design-again"}`)

	at := f.clock.Now()
	for _, id := range []string{in.ID, first.ID, task.ID} {
		kind, number := parseDisplayID(t, id)
		if err := f.store.SaveCard(t.Context(), taskmanager.Record{
			Kind: kind, EntityID: number, Provider: "jira", Key: "A-2", URL: "https://jira.example/A-2",
			ParentKey: "A-1", LastError: "refused", AttemptedAt: at, SyncedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
	}
	c.ok(ok, get, alpha+"/initiatives/"+in.ID, "")
	c.ok(ok, get, alpha+"/milestones/"+first.ID, "")
	c.ok(ok, get, taskPath, "")
	c.ok(ok, get, alpha+"/cards?kind=task", "")
	c.ok(ok, get, alpha+"/initiatives/"+in.ID+"/cards", "")
	c.ok(ok, get, alpha+"/milestones/"+first.ID+"/cards", "")
	c.ok(ok, get, taskPath+"/cards", "")

	for _, of := range []string{alpha + "/initiatives/" + in.ID, alpha + "/milestones/" + first.ID, taskPath} {
		c.ok(ok, get, of+"/card-key", "")
		c.ok(ok, get, of+"/card-request", "")
	}
	c.ok(ok, get, alpha+"/store-id", "")
	c.ok(empty, get, alpha+"/writable", "")
	c.ok(empty, get, alpha+"/initiatives/"+in.ID+"/writable", "")
	c.ok(empty, get, alpha+"/milestones/"+first.ID+"/writable", "")
	gitPath := alpha + "/initiatives/" + in.ID + "/git"
	c.ok(ok, http.MethodPut, gitPath, `{"branch":"shop","base_commit":"`+strings.Repeat("a", 40)+`"}`)
	c.ok(ok, get, gitPath, "")
	c.ok(empty, del, gitPath, "")
	linkPath := alpha + "/milestones/" + first.ID + "/pull-request-link"
	c.ok(ok, get, linkPath, "")
	_, firstNumber := parseDisplayID(t, first.ID)
	if err := f.store.SetMilestonePullRequest(t.Context(), firstNumber,
		domain.PullRequestRecord{Provider: "github", Namespace: "o", Repository: "r", Number: 1},
	); err != nil {
		t.Fatal(err)
	}
	c.ok(ok, get, linkPath, "")
	c.ok(ok, get, alpha+"/plan/files?taken=a&taken=b", "")

	job := decodeAs[service.CardJobView](c, c.ok(accepted, post, alpha+"/card-jobs/sync",
		`{"initiative_id":"`+in.ID+`","include_archived":true}`))
	c.ok(accepted, post, alpha+"/card-jobs/reconcile", `{"created_after":"2030-01-02","apply":true}`)
	c.ok(ok, get, alpha+"/card-jobs?limit=1", "")
	c.ok(ok, get, alpha+"/card-jobs/"+strconv.FormatInt(job.ID, 10), "")

	c.ok(ok, get, alpha+"/status", "")
	c.ok(ok, get, alpha+"/search?query=shop&kinds=document&kinds=initiative&limit=5&include_archived=false", "")
	c.ok(ok, get, alpha+"/index", "")
	events := decodeAs[page[service.EventView]](c, c.ok(ok, get,
		alpha+"/events?limit=2&type=task.status_changed&type=task.created&kind=task&resource_id="+task.ID, ""))
	c.ok(ok, get, alpha+"/events/"+strconv.FormatInt(events.Items[0].ID, 10), "")
	c.ok(ok, get, alpha+"/events", "")

	c.ok(created, post, alpha+"/webhooks", `{"name":"hook","url":"`+receiver.url+`","secret_env":"HOOK_SECRET"}`)
	c.ok(ok, post, alpha+"/webhooks/hook/deactivate", "")
	c.ok(ok, post, alpha+"/webhooks/hook/activate", "")
	c.ok(ok, get, alpha+"/webhooks", "")
	c.ok(ok, post, alpha+"/webhooks/hook/test", "")
	receiver.answer(http.StatusInternalServerError, "no")
	c.ok(ok, post, alpha+"/webhooks/hook/test", "")
	failed := events.Items[0].ID
	(&archiveFixture{identityFixture: f.identityFixture}).failDelivery("hook", failed)
	c.ok(ok, get, alpha+"/webhook-deliveries?webhook=hook&only_failed=true", "")
	c.ok(ok, post, alpha+"/webhooks/hook/deliveries/"+strconv.FormatInt(failed, 10)+"/retry", "")
	c.ok(empty, del, alpha+"/webhooks/hook", "")

	oneOff := decodeAs[service.TaskView](c, c.ok(created, post, alpha+"/one-off-tasks",
		`{"title":"Fix","description":"d","acceptance_criteria":"c"}`))
	c.ok(ok, get, alpha+"/one-off-tasks", "")
	c.ok(ok, get, alpha+"/status", "")
	work := decodeAs[workView](c, c.ok(ok, get, alpha+"/work/"+oneOff.ID, ""))
	hidden := alpha + "/work/milestones/" + work.MilestoneID
	c.ok(ok, get, alpha+"/work/"+first.ID, "")
	c.ok(ok, get, alpha+"/work/milestones?limit=1", "")
	for _, suffix := range []string{"", "/ref", "/next-task", "/repository", "/initiative-git"} {
		c.ok(ok, get, hidden+suffix, "")
	}
	c.ok(empty, get, hidden+"/writable", "")
	c.ok(ok, get, alpha+"/work/tasks?origin_ids=true&statuses=TODO&milestone_id="+work.MilestoneID, "")
	commit := strings.Repeat("c", 40)
	record := `{"branch":"fix","base_commit":"` + commit + `","head_commit":""}`
	c.ok(ok, http.MethodPut, hidden+"/git", record)
	c.ok(ok, http.MethodPut, hidden+"/head", `{"head_commit":"`+commit+`"}`)
	c.ok(ok, http.MethodPut, alpha+"/tasks/"+oneOff.ID+"/commit", `{"commit":"`+commit+`"}`)
	c.ok(ok, http.MethodPut, hidden+"/pull-request",
		`{"provider":"github","namespace":"o","repository":"r","number":2}`)
	c.ok(ok, del, hidden+"/pull-request", "")
	c.ok(ok, del, hidden+"/pull-request", "")
	c.ok(ok, http.MethodPut, hidden+"/claim", `{"holder":"clone","host":"laptop"}`)
	c.ok(ok, get, alpha+"/claims?limit=1", "")
	c.ok(ok, del, hidden+"/claim?holder=clone", "")
	c.ok(ok, del, hidden+"/claim?force=true", "")
	c.ok(ok, post, hidden+"/drift-resolution",
		`{"expected":{"branch":"fix","base_commit":"`+commit+`","head_commit":"`+commit+`"},"record":`+record+
			`,"reopen":[],"commits":[{"task_id":"`+oneOff.ID+`","commit":"","note":"Lost."}]}`)
	c.ok(ok, http.MethodPut, hidden+"/merged", `{"merged_at":"2026-01-02T03:04:05Z"}`)
	_, fixNumber := parseDisplayID(t, oneOff.ID)
	for _, to := range []domain.Status{domain.StatusInProgress, domain.StatusDone} {
		if _, err := f.svc(f.alpha).SetTaskStatus(t.Context(), fixNumber, to, ""); err != nil {
			t.Fatal(err)
		}
	}
	c.ok(ok, post, alpha+"/tasks/"+oneOff.ID+"/reopen", `{"reason":"Lost."}`)
	c.ok(ok, post, alpha+"/tasks/"+oneOff.ID+"/convert", "")

	received := decodeAs[service.InitiativeView](c, c.ok(created, post, alpha+"/initiatives/from-issue", `{"issue":"o/r#1"}`))
	bug := decodeAs[service.TaskView](c, c.ok(created, post, alpha+"/one-off-tasks/from-issue", `{"issue":"o/r#2"}`))
	for n, source := range map[int]string{
		1: alpha + "/initiatives/" + received.ID + "/source",
		2: alpha + "/tasks/" + bug.ID + "/source",
	} {
		c.ok(ok, get, source, "")
		c.ok(ok, post, source+"/check", "")
		issue(n, "Changed", "Differently.")
		c.ok(ok, post, source+"/check", "")
		c.ok(ok, post, source+"/accept", "")
		issue(n, "Changed again", "Again.")
		c.ok(ok, post, source+"/refresh", "")
	}
	target := decodeAs[sourceTargetView](c, c.ok(ok, get, alpha+"/sources/"+bug.ID, ""))
	c.ok(ok, get, alpha+"/sources/initiatives?limit=1", "")
	c.ok(ok, get, alpha+"/sources/one-off-tasks", "")
	workSource := alpha + "/work/initiatives/" + target.InitiativeID
	c.ok(ok, get, workSource, "")
	c.ok(ok, post, workSource+"/source/check", "")
	issue(2, "Changed once more", "More.")
	c.ok(ok, post, workSource+"/source/accept", "")
	issue(2, "Changed at last", "Last.")
	c.ok(ok, post, workSource+"/source/refresh", "")

	files := `{"files":[{"path":"docs/a.md","content":"# A"},{"path":"docs/b.md","content":""}]}`
	c.ok(ok, post, alpha+"/imports", files)
	c.ok(ok, post, alpha+"/imports/resolve", `{"path":"docs/a.md","status":"done","note":"n",`+
		`"links":[{"document":"`+doc.ID+`","relation":"updated"}]}`)
	c.ok(ok, get, alpha+"/imports?statuses=done&statuses=pending&limit=1", "")
	c.ok(ok, get, alpha+"/imports/record?path=docs%2Fa.md", "")
	c.ok(ok, post, alpha+"/imports/as-new",
		`{"files":[{"path":"docs/c.md","content":"C"}],"kind":"note","initiative_id":"`+in.ID+`","again":true}`)
	c.ok(created, post, alpha+"/imports/tasks", `{"milestone_id":"`+first.ID+`","title":"Old","description":"d",`+
		`"acceptance_criteria":"c","status":"DONE","reason":"Finished.","source":"TODO.md","position":0}`)

	c.ok(ok, del, taskPath+"?dry_run=true&force=true", "")
	c.ok(ok, del, taskPath+"?force=true", "")
	c.ok(ok, del, alpha+"/milestones/"+second.ID+"?force=true&dry_run=false", "")
	c.ok(ok, del, docPath+"?dry_run=true", "")
	c.ok(ok, del, docPath, "")
	archived := alpha + "/initiatives/" + received.ID
	c.ok(ok, post, archived+"/archive", `{"promote":"all"}`)
	c.ok(ok, post, archived+"/unarchive", "")
	c.ok(ok, del, archived+"?dry_run=true&force=true", "")
	c.ok(ok, del, archived+"?force=true", "")
	c.ok(ok, get, alpha+"/events", "")

	c.ok(ok, post, "/v1/projects/gamma/archive", "")
	c.ok(ok, post, "/v1/projects/gamma/unarchive", "")
	c.ok(ok, post, "/v1/projects/gamma/archive", "")
	c.ok(ok, del, "/v1/projects/gamma?confirm=gamma&dry_run=true", "")
	c.ok(ok, del, "/v1/projects/gamma?confirm=gamma", "")

	for _, route := range describedRoutes(c.doc) {
		if !c.succeeded[route] {
			t.Errorf("no success response of %q was checked", route)
		}
	}
}

func TestIndexFailuresMatchTheirSchema(t *testing.T) {
	t.Parallel()
	f := newSearchFixture(t)
	c := newContract(t, f.identityFixture)
	f.initiative("alpha", "Shop")
	f.embedder.FailWith(errors.New("embedder down"))
	f.processQueue(f.alpha, processor.PassOptions{})
	status := decodeAs[service.IndexStatusView](c, c.ok(http.StatusOK, http.MethodGet, "/v1/projects/alpha/index", ""))
	if len(status.Failed) == 0 || status.Mode != search.ModeVector {
		t.Errorf("index status = %+v, want a failure to have checked", status)
	}
}

func TestEveryErrorCodeMatchesItsSchema(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	c := newContract(t, f.identityFixture)
	const initiatives = "/v1/projects/alpha/initiatives"
	in := f.initiative("alpha", "Shop")
	milestone := f.milestone(in.ID, "First")
	task := f.task(milestone.ID, "Build")
	f.document(in.ID, "Design", domain.DocDesign)

	seen := map[string]bool{}
	want := func(code, secret, method, target, body string, header ...string) {
		t.Helper()
		w := c.send(secret, method, target, body, header...)
		var got errorBody
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Error.Code != code {
			t.Errorf("%s %s: got %d %s, want code %q", method, target, w.Code, w.Body, code)
			return
		}
		seen[code] = true
	}
	root := f.rootSecret
	want(codeUnauthenticated, "", http.MethodGet, initiatives, "")
	want(codeForbidden, f.readerSecret, http.MethodPost, initiatives, `{"title":"No"}`)
	want(codeNotFound, root, http.MethodGet, initiatives+"/I-999", "")
	want(codeNotFound, root, http.MethodGet, "/v1/nope", "")
	want(codeMethodNotAllowed, root, http.MethodPut, initiatives, "")
	want(codeInvalid, root, http.MethodGet, initiatives+"?nope=1", "")
	want(codeInvalidTransition, root, http.MethodPost, "/v1/projects/alpha/tasks/"+task.ID+"/status", `{"status":"DONE"}`)
	want(codeNeedsForce, root, http.MethodDelete, initiatives+"/"+in.ID, "")
	want(codeDocumentChoiceRequired, root, http.MethodPost, initiatives+"/"+in.ID+"/archive", `{}`)
	want(codeLastAdmin, root, http.MethodPost, "/v1/keys/"+f.rootKey.Prefix+"/revoke", "")
	want(codeConflict, root, http.MethodPost, "/v1/projects", `{"name":"Alpha","slug":"alpha"}`)
	claim := "/v1/projects/alpha/work/milestones/" + milestone.ID + "/claim"
	c.ok(http.StatusOK, http.MethodPut, claim, `{"holder":"a","host":"laptop"}`)
	want(codeClaimed, root, http.MethodPut, claim, `{"holder":"b","host":"desktop"}`)
	c.ok(http.StatusOK, http.MethodDelete, claim+"?force=true", "")
	want(codeVersionMismatch, root, http.MethodPatch, initiatives+"/"+in.ID, `{}`, ifMatchHeader, `"stale"`)
	want(codeVersionMismatch, root, http.MethodPatch, initiatives+"/"+in.ID, `{}`, version.Header, "v0.0.0")
	want(codeTooLarge, root, http.MethodPost, initiatives,
		`{"title":"`+strings.Repeat("x", int(f.server.maxBodyBytes))+`"}`)
	for code, err := range map[string]error{
		codeUnavailable: issuetracker.ErrUnavailable,
		codeBusy:        store.ErrBusy,
		codeInternal:    errors.New("boom"),
	} {
		f.server.tracker = func() (issuetracker.Tracker, error) { return nil, err }
		want(code, root, http.MethodPost, initiatives+"/from-issue", `{"issue":"o/r#1"}`)
	}
	f.do(http.MethodPost, initiatives+"/"+in.ID+"/archive", `{"promote":"none"}`)
	want(codeArchived, root, http.MethodPost, "/v1/projects/alpha/milestones",
		`{"initiative_id":"`+in.ID+`","title":"Late"}`)

	for _, code := range c.doc.Components.Schemas["ErrorCode"].Value.Enum {
		if name, _ := code.(string); !seen[name] {
			t.Errorf("the body of %q was not checked", name)
		}
	}

	f.server.healthy = func(context.Context) error { return errors.New("down") }
	if w := c.send("", http.MethodGet, "/v1/health", ""); w.Code != http.StatusServiceUnavailable {
		t.Errorf("health: got %d %s", w.Code, w.Body)
	}
}

var (
	accessLine = regexp.MustCompile(`^Access: (none|read|read/write|write|admin|admin\+write)\.(\n|$)`)
	pathParam  = regexp.MustCompile(`\{[a-z_]+\}`)
)

// TestDescribedOperations checks, of each operation, what the description says
// of its access, its parameters and its body against what the API does.
func TestDescribedOperations(t *testing.T) {
	t.Parallel()
	doc := loadDescription(t)
	params, fields := map[string]bool{}, map[string]bool{}
	for _, item := range doc.Paths.Map() {
		for _, op := range item.Operations() {
			for _, p := range op.Parameters {
				if p.Value.In == openapi3.ParameterInQuery {
					params[p.Value.Name] = true
				}
			}
			if schema := bodySchema(op); schema != nil {
				for name := range schema.Properties {
					fields[name] = true
				}
			}
		}
	}
	for _, route := range describedRoutes(doc) {
		t.Run(route, func(t *testing.T) {
			t.Parallel()
			method, path, _ := strings.Cut(route, " ")
			item := doc.Paths.Value(path)
			op := item.GetOperation(method)
			target := pathParam.ReplaceAllStringFunc(path, func(param string) string {
				switch param {
				case "{slug}", "{project}":
					return "alpha"
				case "{name}", "{principal}", "{prefix}":
					return "nobody"
				}
				return "1"
			})
			checkPathParams(t, path, item, op)
			match := accessLine.FindStringSubmatch(op.Description)
			if match == nil {
				t.Fatalf("description %q does not start with the access needed", op.Description)
			}
			checkStatuses(t, method, op, match[1])
			f := newPlanFixture(t)
			c := newContract(t, f.identityFixture)
			// The access check comes last, as it can archive the project.
			if route != healthRoute {
				checkAccepted(c, f, method, target, op, params, fields)
			}
			checkAccess(c, f, method, target, op, match[1])
		})
	}
}

func checkPathParams(t *testing.T, path string, item *openapi3.PathItem, op *openapi3.Operation) {
	t.Helper()
	var described []string
	for _, p := range slices.Concat(item.Parameters, op.Parameters) {
		if p.Value.In == openapi3.ParameterInPath {
			described = append(described, "{"+p.Value.Name+"}")
		}
	}
	in := pathParam.FindAllString(path, -1)
	slices.Sort(in)
	slices.Sort(described)
	if !slices.Equal(in, described) {
		t.Errorf("path parameters described = %q, in the path %q", described, in)
	}
}

func bodySchema(op *openapi3.Operation) *openapi3.Schema {
	if op.RequestBody == nil {
		return nil
	}
	return op.RequestBody.Value.Content["application/json"].Schema.Value
}

// checkStatuses checks the error statuses that follow from what an operation
// is, as no request may happen to meet them.
func checkStatuses(t *testing.T, method string, op *openapi3.Operation, access string) {
	t.Helper()
	authenticated := access != "none"
	for status, want := range map[int]bool{
		http.StatusUnauthorized:          authenticated,
		http.StatusForbidden:             authenticated && access != "read",
		http.StatusRequestEntityTooLarge: op.RequestBody != nil,
		http.StatusInternalServerError:   authenticated,
	} {
		if got := op.Responses.Status(status) != nil; got != want {
			t.Errorf("status %d: described %t, want %t", status, got, want)
		}
	}
	if authenticated && method != http.MethodGet && op.Responses.Status(http.StatusConflict) == nil {
		t.Error("a change does not describe a conflict")
	}
}

// checkAccess makes the request as callers of each kind. Only the last of them
// can be let through to change anything an earlier one is judged by.
func checkAccess(c *contract, f *planFixture, method, target string, op *openapi3.Operation, access string) {
	t := c.t
	t.Helper()
	open := op.Security != nil && len(*op.Security) == 0
	if open != (access == "none") || (!open && op.Security != nil) {
		t.Errorf("access %q with security %v", access, op.Security)
	}
	admin := access == "admin" || access == "admin+write"
	project := access == "read" || access == "read/write" || access == "write" || access == "admin+write"
	for _, caller := range []struct {
		name  string
		grant domain.Role
		admin bool
		want  int
	}{
		{name: "anonymous"},
		{name: "reader", grant: domain.RoleRead},
		{name: "writer", grant: domain.RoleWrite},
		{name: "administrator", admin: true},
	} {
		var secret string
		if caller.name != "anonymous" {
			p := domain.Principal{Name: "caller-" + caller.name, Kind: domain.PrincipalAPIKey, Admin: caller.admin}
			if err := f.store.CreatePrincipal(t.Context(), &p); err != nil {
				t.Fatal(err)
			}
			if caller.grant != "" {
				f.grant(p, f.alpha, caller.grant)
			}
			secret, _ = f.key(p, nil)
		}
		w := c.send(secret, method, target, "")
		var refused int
		switch {
		case access == "none":
		case caller.name == "anonymous":
			refused = http.StatusUnauthorized
		case caller.admin && project:
			refused = http.StatusNotFound
		case caller.grant == domain.RoleRead && (access == "write" || admin):
			refused = http.StatusForbidden
		case caller.grant == domain.RoleWrite && admin:
			refused = http.StatusForbidden
		}
		switch {
		case refused != 0 && w.Code != refused:
			t.Errorf("%s: got %d %s, want %d", caller.name, w.Code, w.Body, refused)
		case refused == 0 && (w.Code == http.StatusUnauthorized || w.Code == http.StatusForbidden):
			t.Errorf("%s: refused with %d %s", caller.name, w.Code, w.Body)
		case refused == 0 && caller.admin && w.Code == http.StatusNotFound && strings.Contains(w.Body.String(), `project \"alpha\"`):
			t.Errorf("administrator: a grant is needed: %s", w.Body)
		}
	}
}

// checkAccepted tries every parameter and body field of the whole description on
// the operation, which must accept exactly those it describes.
func checkAccepted(
	c *contract, f *planFixture, method, target string, op *openapi3.Operation, params, fields map[string]bool,
) {
	t := c.t
	t.Helper()
	send := func(target, body string, header ...string) string {
		t.Helper()
		w := c.send(f.rootSecret, method, target, body, header...)
		var got errorBody
		if w.Code >= http.StatusBadRequest {
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatalf("%s: %v", w.Body, err)
			}
		}
		return got.Error.Message
	}
	for _, name := range slices.Sorted(maps.Keys(params)) {
		described := op.Parameters.GetByInAndName(openapi3.ParameterInQuery, name) != nil
		message := send(target+"?"+name+"=1", "")
		if refused := strings.Contains(message, "unknown query parameter"); refused == described {
			t.Errorf("parameter %q: described %t, answered %q", name, described, message)
		}
	}

	ifMatch := op.Parameters.GetByInAndName(openapi3.ParameterInHeader, ifMatchHeader) != nil
	message := send(target, "", ifMatchHeader, "*")
	if refused := strings.Contains(message, "does not accept If-Match"); refused == ifMatch {
		t.Errorf("If-Match: described %t, answered %q", ifMatch, message)
	}
	if ifMatch != (op.Responses.Status(http.StatusPreconditionFailed) != nil) {
		t.Error("If-Match and the 412 response do not go together")
	}

	schema := bodySchema(op)
	message = send(target, "{}")
	if refused := strings.Contains(message, "takes no request body"); refused != (schema == nil) {
		t.Errorf("body: described %t, answered %q", schema != nil, message)
	}
	if schema == nil {
		return
	}
	// Convert took no body at first, so within v1 it may still be left out.
	if optional := op.OperationID == "convertOneOffTask"; op.RequestBody.Value.Required == optional {
		t.Errorf("the request body is marked required: %t, want %t", op.RequestBody.Value.Required, !optional)
	}
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		_, described := schema.Properties[name]
		message := send(target, `{"`+name+`":null}`)
		if refused := strings.Contains(message, "unknown field"); refused == described {
			t.Errorf("field %q: described %t, answered %q", name, described, message)
		}
	}
	for _, missing := range schema.Required {
		body := map[string]any{}
		for _, name := range schema.Required {
			switch property := schema.Properties[name].Value; {
			case name == missing:
			case property.Type.Is("integer"):
				body[name] = 1
			case property.AllOf != nil:
				body[name] = map[string]any{}
			default:
				body[name] = "x"
			}
		}
		if message := send(target, asJSON(t, body)); !strings.Contains(message, missing+" is required") {
			t.Errorf("without %q: answered %q", missing, message)
		}
	}
}

func TestSchemasHaveTheFieldsOfTheirTypes(t *testing.T) {
	t.Parallel()
	types := map[string]any{
		"Error": errorBody{}, "ErrorDetail": errorDetail{},
		"DocumentChoice": documentChoiceDetail{}, "DocumentSummary": service.DocumentSummary{}, "Health": healthView{}, "OriginID": service.OriginIDView{},
		"Card": service.CardView{}, "PullRequest": service.PullRequestView{}, "Initiative": service.InitiativeView{},
		"Milestone": service.MilestoneView{}, "Task": service.TaskView{}, "Note": service.NoteView{},
		"Document": service.DocumentView{}, "ConvertedOneOffTask": service.ConvertedOneOff{},
		"Status": service.StatusView{}, "InitiativeStatus": service.InitiativeStatus{},
		"Deletion": service.DeleteView{}, "SearchResult": service.SearchView{}, "SearchHit": service.HitView{},
		"IndexStatus": service.IndexStatusView{}, "IndexFailure": service.IndexFailureView{},
		"Event": service.EventView{}, "EventPayload": event.Payload{}, "Webhook": service.WebhookView{},
		"WebhookDelivery": service.WebhookDeliveryView{}, "WebhookTestResult": service.WebhookTestView{},
		"Source": service.SourceView{}, "InitiativeSourceCheck": service.CheckResult{},
		"TaskSourceCheck": oneOffCheck{}, "SourceRefresh": service.RefreshResult{},
		"CardRecord": service.CardRecordView{}, "CardJob": service.CardJobView{},
		"CardJobParams": service.CardJobParamsView{}, "Project": service.ProjectView{},
		"Repository": service.RepositoryView{}, "Principal": identity.Principal{}, "Key": identity.Key{},
		"NewKey": identity.NewKey{}, "Grant": identity.Grant{},
		"InitiativePage": page[service.InitiativeView]{}, "MilestonePage": page[service.MilestoneView]{},
		"TaskPage": page[service.TaskView]{}, "DocumentPage": page[service.DocumentView]{},
		"EventPage": page[service.EventView]{}, "WebhookPage": page[service.WebhookView]{},
		"WebhookDeliveryPage": page[service.WebhookDeliveryView]{}, "CardRecordPage": page[service.CardRecordView]{},
		"CardJobPage": page[service.CardJobView]{}, "ProjectPage": page[service.ProjectView]{},
		"PrincipalPage": page[identity.Principal]{}, "KeyPage": page[identity.Key]{},
		"GrantPage": page[identity.Grant]{},
		"Work":      workView{}, "WorkRef": workRefView{}, "InitiativeGit": initiativeGitView{},
		"PullRequestLink": pullRequestLinkView{}, "MilestonePullRequestLink": milestonePullRequestLink{},
		"CardKey": cardKeyView{}, "CardRequest": cardRequestView{}, "CardParent": cardParentView{},
		"StoreID": storeIDView{}, "SourceTarget": sourceTargetView{}, "SourceTargetPage": page[sourceTargetView]{},
		"PlanFile": planFileView{}, "PlanFiles": planFilesView{},
		"PullRequestRemoval": pullRequestRemovalView{}, "MilestoneMerge": milestoneMergeView{},
		"Claim": service.ClaimView{}, "ClaimPage": page[service.ClaimView]{}, "ClaimRelease": claimReleaseView{},
		"Import": service.ImportView{}, "ImportPage": page[service.ImportView]{}, "ImportLink": service.ImportLinkView{},
		"ImportOutcome": service.ImportOutcome{}, "QueuedImports": queuedImportsView{},
		"AsNewOutcome": service.AsNewOutcome{}, "ImportedFiles": importedView{},
	}
	schemas := loadDescription(t).Components.Schemas
	for name, ref := range schemas {
		// Request schemas are the closed ones.
		closed := ref.Value.AdditionalProperties.Has != nil && !*ref.Value.AdditionalProperties.Has
		if _, listed := types[name]; !listed && !closed && len(ref.Value.Properties) > 0 {
			t.Errorf("schema %q has no type to compare with", name)
		}
	}
	for name, v := range types {
		ref := schemas[name]
		if ref == nil {
			t.Errorf("no schema %q", name)
			continue
		}
		properties, required := jsonFields(reflect.TypeOf(v))
		if got := slices.Sorted(maps.Keys(ref.Value.Properties)); !slices.Equal(got, properties) {
			t.Errorf("%s has properties %q, its type %q", name, got, properties)
		}
		if got := slices.Sorted(slices.Values(ref.Value.Required)); !slices.Equal(got, required) {
			t.Errorf("%s requires %q, its type always sends %q", name, got, required)
		}
	}
}

// jsonFields returns the names a struct encodes as, and those it always sends.
func jsonFields(t reflect.Type) (all, always []string) {
	for _, field := range reflect.VisibleFields(t) {
		if !field.IsExported() || field.Anonymous {
			continue
		}
		name, options, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		all = append(all, name)
		if options != "omitempty" && options != "omitzero" {
			always = append(always, name)
		}
	}
	slices.Sort(all)
	slices.Sort(always)
	return all, always
}

func TestDescribedValues(t *testing.T) {
	t.Parallel()
	doc := loadDescription(t)
	codes := []string{codeMethodNotAllowed, codeTooLarge, codeInternal}
	for _, m := range errorMappings {
		codes = append(codes, m.Code)
	}
	slices.Sort(codes)
	values := map[string][]string{
		"ErrorCode":       slices.Compact(codes),
		"TaskStatus":      names(domain.Statuses()),
		"MilestoneStatus": domain.MilestoneStatuses(),
		"NoteKind":        names(domain.NoteKinds()),
		"DocumentKind":    names(domain.DocKinds()),
		"ResourceKind":    names(domain.Kinds()),
		"CardKind":        names([]domain.Kind{domain.KindInitiative, domain.KindMilestone, domain.KindTask}),
		"Role":            names([]domain.Role{domain.RoleRead, domain.RoleWrite}),
		"SearchMode":      {search.ModeVector, search.ModeKeyword},
		"DriftState": {
			service.DriftNone, service.DriftFlagged, service.DriftStillFlagged, service.DriftCleared,
		},
		"EventType":      names(event.Types()),
		"ImportStatus":   names(domain.ImportStatuses()),
		"ImportRelation": names(domain.ImportRelations()),
		"ImportOutcomeKind": {
			service.OutcomeNew, service.OutcomeChanged, service.OutcomeUnchanged, service.OutcomeQueued,
		},
		"AsNewOutcomeKind": {
			service.AsNewCreated, service.AsNewSkipped, service.AsNewRefused, service.AsNewFailed,
		},
	}
	for name, want := range values {
		var got []string
		for _, v := range doc.Components.Schemas[name].Value.Enum {
			s, _ := v.(string)
			got = append(got, s)
		}
		slices.Sort(got)
		if want = slices.Sorted(slices.Values(want)); !slices.Equal(got, want) {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	limit := doc.Components.Parameters["Limit"].Value.Schema.Value
	if *limit.Max != maxPageLimit || limit.Default != float64(defaultPageLimit) {
		t.Errorf("limit: maximum %v, default %v", *limit.Max, limit.Default)
	}
}

func names[T ~string](values []T) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = string(v)
	}
	return out
}
