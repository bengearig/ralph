package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/notifier"
	"github.com/bengearig/ralph/internal/processor"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/webhook"
)

const (
	webhooksPath   = "/v1/projects/alpha/webhooks"
	deliveriesPath = "/v1/projects/alpha/webhook-deliveries"
	hookSecret     = "hush-7f3a9c41d2"
)

// hookReceiver answers with its status and reply, and keeps what it was sent.
type hookReceiver struct {
	url string

	mu      sync.Mutex
	status  int
	reply   string
	headers []http.Header
	bodies  [][]byte
}

func newHookReceiver(t *testing.T) *hookReceiver {
	t.Helper()
	r := &hookReceiver{status: http.StatusNoContent}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Error(err)
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.headers, r.bodies = append(r.headers, req.Header.Clone()), append(r.bodies, body)
		w.WriteHeader(r.status)
		_, _ = io.WriteString(w, r.reply)
	}))
	t.Cleanup(srv.Close)
	r.url = srv.URL
	return r
}

func (r *hookReceiver) answer(status int, reply string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status, r.reply = status, reply
}

func (r *hookReceiver) requests() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.bodies)
}

// hookFixture is the plan fixture with a server environment that holds a
// webhook secret, and a receiver.
type hookFixture struct {
	*planFixture
	receiver *hookReceiver
	// responses are the bodies of all requests made through call.
	responses strings.Builder
}

func newHookFixture(t *testing.T) *hookFixture {
	t.Helper()
	f := &hookFixture{planFixture: newPlanFixture(t), receiver: newHookReceiver(t)}
	f.server.env = func(name string) (string, bool) {
		switch name {
		case "HOOK_SECRET":
			return hookSecret, true
		case "EMPTY_SECRET":
			return "", true
		}
		return "", false
	}
	t.Cleanup(func() {
		if strings.Contains(f.responses.String(), hookSecret) {
			t.Errorf("a response holds the secret: %s", f.responses.String())
		}
		if strings.Contains(f.log.String(), hookSecret) {
			t.Errorf("the log holds the secret: %s", f.log)
		}
	})
	return f
}

func (f *hookFixture) call(secret, method, target, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	w := f.send(secret, method, target, body)
	f.responses.Write(w.Body.Bytes())
	return w
}

func (f *hookFixture) asRoot(method, target, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.call(f.rootSecret, method, target, body)
}

func (f *hookFixture) add(name, url, secretEnv string, events ...string) service.WebhookView {
	f.t.Helper()
	body := map[string]any{"name": name, "url": url, "secret_env": secretEnv}
	if len(events) > 0 {
		body["events"] = events
	}
	return decoded[service.WebhookView](f.t, f.asRoot(http.MethodPost, webhooksPath, asJSON(f.t, body)), http.StatusCreated)
}

func (f *hookFixture) hooks(query string) page[service.WebhookView] {
	f.t.Helper()
	return decoded[page[service.WebhookView]](f.t, f.asRoot(http.MethodGet, webhooksPath+query, ""), http.StatusOK)
}

func (f *hookFixture) deliveries(query string) []service.WebhookDeliveryView {
	f.t.Helper()
	w := f.asRoot(http.MethodGet, deliveriesPath+query, "")
	return decoded[page[service.WebhookDeliveryView]](f.t, w, http.StatusOK).Items
}

func (f *hookFixture) ping(name string) service.WebhookTestView {
	f.t.Helper()
	return decoded[service.WebhookTestView](f.t, f.asRoot(http.MethodPost, webhooksPath+"/"+name+"/test", ""), http.StatusOK)
}

func retryPath(name string, eventID int64) string {
	return webhooksPath + "/" + name + "/deliveries/" + strconv.FormatInt(eventID, 10) + "/retry"
}

// processor returns a function that makes one pass over alpha's webhooks. It
// makes a first one, after which later events are sent.
func (f *hookFixture) processor() func() processor.Result {
	f.t.Helper()
	hooks, err := webhook.New(webhook.Notifier{
		Store: f.store, ProjectID: f.alpha.ID, Sender: webhook.NewSender(), Env: f.server.env,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	handlers, err := notifier.Handlers([]notifier.Notifier{hooks})
	if err != nil {
		f.t.Fatal(err)
	}
	p, err := processor.New(processor.Options{Store: f.store, ProjectID: f.alpha.ID, Handlers: handlers})
	if err != nil {
		f.t.Fatal(err)
	}
	pass := func() processor.Result {
		f.t.Helper()
		res, err := p.Once(f.t.Context(), processor.PassOptions{})
		if err != nil {
			f.t.Fatal(err)
		}
		return res
	}
	pass()
	return pass
}

func webhookKeys(views []service.WebhookView) []string {
	var names []string
	for _, v := range views {
		names = append(names, v.Name)
	}
	return names
}

func TestManageWebhooks(t *testing.T) {
	t.Parallel()
	f := newHookFixture(t)
	if empty := f.hooks(""); empty.Items == nil || len(empty.Items) != 0 {
		t.Errorf("an empty project lists %+v", empty)
	}

	v := f.add("zeta", f.receiver.url, "HOOK_SECRET")
	if v.Name != "zeta" || v.URL != f.receiver.url || v.SecretEnv != "HOOK_SECRET" || !v.Active ||
		v.Events == nil || len(v.Events) != 0 || v.CreatedAt == "" {
		t.Errorf("added %+v", v)
	}
	typed := f.add("alpha", f.receiver.url, "UNSET_SECRET", "task.created", "task.updated")
	if !slices.Equal(typed.Events, []string{"task.created", "task.updated"}) {
		t.Errorf("events = %v", typed.Events)
	}
	f.add("mid", f.receiver.url, "HOOK_SECRET")

	first := f.hooks("?limit=2")
	if !slices.Equal(webhookKeys(first.Items), []string{"alpha", "mid"}) || first.NextCursor == "" {
		t.Fatalf("first page = %+v", first)
	}
	rest := f.hooks("?limit=2&cursor=" + first.NextCursor)
	if !slices.Equal(webhookKeys(rest.Items), []string{"zeta"}) || rest.NextCursor != "" {
		t.Errorf("second page = %+v", rest)
	}

	for _, action := range []struct {
		name   string
		active bool
	}{{"deactivate", false}, {"deactivate", false}, {"activate", true}, {"activate", true}} {
		w := f.asRoot(http.MethodPost, webhooksPath+"/mid/"+action.name, "")
		got := decoded[service.WebhookView](t, w, http.StatusOK)
		if got.Name != "mid" || got.Active != action.active || f.hooks("").Items[1].Active != action.active {
			t.Errorf("%s answered %+v", action.name, got)
		}
	}

	if w := f.asRoot(http.MethodDelete, webhooksPath+"/mid", ""); w.Code != http.StatusNoContent || w.Body.Len() != 0 {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	if got := webhookKeys(f.hooks("").Items); !slices.Equal(got, []string{"alpha", "zeta"}) {
		t.Errorf("after removing = %v", got)
	}
	for _, c := range []struct{ method, target string }{
		{http.MethodDelete, webhooksPath + "/mid"},
		{http.MethodPost, webhooksPath + "/mid/activate"},
		{http.MethodPost, webhooksPath + "/mid/deactivate"},
		{http.MethodPost, webhooksPath + "/mid/test"},
		{http.MethodGet, deliveriesPath + "?webhook=mid"},
		{http.MethodPost, retryPath("mid", 1)},
	} {
		wantError(t, f.asRoot(c.method, c.target, ""), http.StatusNotFound, codeNotFound)
	}

	wantError(t, f.asRoot(http.MethodPost, webhooksPath,
		`{"name":"zeta","url":"https://example.com","secret_env":"S"}`), http.StatusConflict, codeConflict)
	for _, body := range []string{
		`{}`,
		`{"url":"https://example.com","secret_env":"S"}`,
		`{"name":"x","secret_env":"S"}`,
		`{"name":"x","url":"https://example.com"}`,
		`{"name":"Bad Name","url":"https://example.com","secret_env":"S"}`,
		`{"name":"x","url":"ftp://example.com","secret_env":"S"}`,
		`{"name":"x","url":"https://example.com","secret_env":"not a name"}`,
		`{"name":"x","url":"https://example.com","secret_env":"S","events":["task.nope"]}`,
		`{"name":"x","url":"https://example.com","secret_env":"S","secret":"value"}`,
	} {
		wantError(t, f.asRoot(http.MethodPost, webhooksPath, body), http.StatusBadRequest, codeInvalid)
	}
	if got := webhookKeys(f.hooks("").Items); len(got) != 2 {
		t.Errorf("refused adds left %v", got)
	}
}

func TestWebhookURLsAreMasked(t *testing.T) {
	t.Parallel()
	f := newHookFixture(t)
	masked := f.receiver.url + "/***"
	check := func(step, got string) {
		t.Helper()
		if got != masked {
			t.Errorf("%s shows %q, want %q", step, got, masked)
		}
	}
	check("add", f.add("hook", f.receiver.url+"/services/k3y-9f", "HOOK_SECRET").URL)
	check("list", f.hooks("").Items[0].URL)
	for _, action := range []string{"deactivate", "activate"} {
		w := f.asRoot(http.MethodPost, webhooksPath+"/hook/"+action, "")
		check(action, decoded[service.WebhookView](t, w, http.StatusOK).URL)
	}
	f.receiver.answer(http.StatusNotFound, "no route /services/k3y-9f")
	if got := f.ping("hook"); got.Error != "webhook hook: HTTP 404: no route [redacted]" {
		t.Errorf("test = %+v", got)
	}

	for _, url := range []string{
		"https://k3y-9f@example.com", "https://example.com/?k=k3y-9f", "https://example.com/#k3y-9f",
	} {
		body := asJSON(t, map[string]any{"name": "next", "url": url, "secret_env": "S"})
		wantError(t, f.asRoot(http.MethodPost, webhooksPath, body), http.StatusBadRequest, codeInvalid)
	}
	if got := webhookKeys(f.hooks("").Items); !slices.Equal(got, []string{"hook"}) {
		t.Errorf("refused adds left %v", got)
	}
	if strings.Contains(f.responses.String(), "k3y-9f") || strings.Contains(f.log.String(), "k3y-9f") {
		t.Errorf("the path is in a response or the log:\n%s\n%s", f.responses.String(), f.log)
	}
}

func TestWebhookAccess(t *testing.T) {
	t.Parallel()
	f := newHookFixture(t)
	f.add("hook", f.receiver.url, "HOOK_SECRET")

	keyOf := func(name string, admin bool, role domain.Role) string {
		p := f.principal(name)
		if admin {
			p = domain.Principal{Name: name + "-admin", Kind: domain.PrincipalAPIKey, Admin: true}
			if err := f.store.CreatePrincipal(t.Context(), &p); err != nil {
				t.Fatal(err)
			}
		}
		if role != "" {
			f.grant(p, f.alpha, role)
		}
		secret, _ := f.key(p, nil)
		return secret
	}
	writer := keyOf("writer", false, domain.RoleWrite)
	readingAdmin := keyOf("reading", true, domain.RoleRead)
	strangeAdmin := keyOf("strange", true, "")

	management := []struct{ method, target, body string }{
		{http.MethodPost, webhooksPath, `{"name":"next","url":"https://example.com","secret_env":"S"}`},
		{http.MethodPost, webhooksPath + "/hook/activate", ""},
		{http.MethodPost, webhooksPath + "/hook/deactivate", ""},
		{http.MethodPost, webhooksPath + "/hook/test", ""},
		{http.MethodDelete, webhooksPath + "/hook", ""},
	}
	for _, m := range management {
		for _, secret := range []string{writer, readingAdmin, f.readerSecret} {
			wantError(t, f.call(secret, m.method, m.target, m.body), http.StatusForbidden, codeForbidden)
		}
		wantError(t, f.call(strangeAdmin, m.method, m.target, m.body), http.StatusNotFound, codeNotFound)
	}
	if got := f.hooks("").Items; len(got) != 1 || !got[0].Active || f.receiver.requests() != 0 {
		t.Errorf("refused requests left %+v and sent %d", got, f.receiver.requests())
	}

	for _, secret := range []string{f.readerSecret, writer, readingAdmin} {
		for _, target := range []string{webhooksPath, deliveriesPath} {
			if w := f.call(secret, http.MethodGet, target, ""); w.Code != http.StatusOK {
				t.Errorf("GET %s: %d %s", target, w.Code, w.Body)
			}
		}
	}
	wantError(t, f.call(strangeAdmin, http.MethodGet, webhooksPath, ""), http.StatusNotFound, codeNotFound)
	for _, secret := range []string{f.readerSecret, readingAdmin} {
		wantError(t, f.call(secret, http.MethodPost, retryPath("hook", 1), ""), http.StatusForbidden, codeForbidden)
	}
	// A writer gets past the access check, to find no such delivery.
	wantError(t, f.call(writer, http.MethodPost, retryPath("hook", 999), ""), http.StatusNotFound, codeNotFound)
}

func TestWebhooksOfAnotherProject(t *testing.T) {
	t.Parallel()
	f := newHookFixture(t)
	f.add("hook", f.receiver.url, "HOOK_SECRET")
	const beta = "/v1/projects/beta"
	if w := f.asRoot(http.MethodGet, beta+"/webhooks", ""); len(decoded[page[service.WebhookView]](t, w, http.StatusOK).Items) != 0 {
		t.Errorf("beta lists %s", w.Body)
	}
	wantError(t, f.asRoot(http.MethodDelete, beta+"/webhooks/hook", ""), http.StatusNotFound, codeNotFound)
	wantError(t, f.asRoot(http.MethodPost, beta+"/webhooks/hook/test", ""), http.StatusNotFound, codeNotFound)
}

func TestRetryWebhookDelivery(t *testing.T) {
	t.Parallel()
	f := newHookFixture(t)
	f.add("hook", f.receiver.url, "HOOK_SECRET", "initiative.created")
	pass := f.processor()
	f.receiver.answer(http.StatusInternalServerError, "down, key was "+hookSecret)
	f.initiative("alpha", "Shop")
	pass()

	failed := f.deliveries("?only_failed=true")
	if len(failed) != 1 || failed[0].Delivered || failed[0].Attempts != 1 || failed[0].LastStatus != 500 ||
		!strings.Contains(failed[0].LastError, "[redacted]") {
		t.Fatalf("failed deliveries = %+v", failed)
	}
	eventID := failed[0].EventID
	f.receiver.answer(http.StatusNoContent, "")
	if res := pass(); res.Delivered != 0 || f.receiver.requests() != 1 {
		t.Fatalf("before the retry: %v, %d requests", res, f.receiver.requests())
	}

	w := f.asRoot(http.MethodPost, retryPath("hook", eventID), "")
	if got := decoded[service.WebhookDeliveryView](t, w, http.StatusOK); got.EventID != eventID || got.Webhook != "hook" || got.Delivered {
		t.Errorf("retry answered %+v", got)
	}
	if res := pass(); res.Delivered != 1 || f.receiver.requests() != 2 {
		t.Fatalf("after the retry: %v, %d requests", res, f.receiver.requests())
	}
	if got := f.deliveries(""); len(got) != 1 || !got[0].Delivered || got[0].Attempts != 2 {
		t.Errorf("deliveries = %+v", got)
	}
	wantError(t, f.asRoot(http.MethodPost, retryPath("hook", eventID), ""), http.StatusConflict, codeConflict)

	wantError(t, f.asRoot(http.MethodPost, retryPath("hook", eventID+100), ""), http.StatusNotFound, codeNotFound)
	for _, id := range []string{"0", "-1", "abc", "E-1"} {
		wantError(t, f.asRoot(http.MethodPost, webhooksPath+"/hook/deliveries/"+id+"/retry", ""),
			http.StatusBadRequest, codeInvalid)
	}
}

func TestRetryWithAnInactiveWebhook(t *testing.T) {
	t.Parallel()
	f := newHookFixture(t)
	f.add("hook", f.receiver.url, "HOOK_SECRET", "initiative.created")
	pass := f.processor()
	f.receiver.answer(http.StatusBadGateway, "")
	f.initiative("alpha", "Shop")
	pass()
	eventID := f.deliveries("")[0].EventID

	decoded[service.WebhookView](t, f.asRoot(http.MethodPost, webhooksPath+"/hook/deactivate", ""), http.StatusOK)
	detail := wantError(t, f.asRoot(http.MethodPost, retryPath("hook", eventID), ""), http.StatusConflict, codeConflict)
	if !strings.Contains(detail.Message, "inactive") {
		t.Errorf("message = %q", detail.Message)
	}

	// Once a pass has skipped the inactive webhook, the event leaves the queue.
	decoded[service.WebhookView](t, f.asRoot(http.MethodPost, webhooksPath+"/hook/activate", ""), http.StatusOK)
	decoded[service.WebhookDeliveryView](t, f.asRoot(http.MethodPost, retryPath("hook", eventID), ""), http.StatusOK)
	decoded[service.WebhookView](t, f.asRoot(http.MethodPost, webhooksPath+"/hook/deactivate", ""), http.StatusOK)
	pass()
	decoded[service.WebhookView](t, f.asRoot(http.MethodPost, webhooksPath+"/hook/activate", ""), http.StatusOK)
	detail = wantError(t, f.asRoot(http.MethodPost, retryPath("hook", eventID), ""), http.StatusConflict, codeConflict)
	if !strings.Contains(detail.Message, "no longer queued") {
		t.Errorf("message = %q", detail.Message)
	}
}

func deliveryKey(v service.WebhookDeliveryView) string {
	return v.Webhook + " " + strconv.FormatInt(v.EventID, 10)
}

func TestListWebhookDeliveries(t *testing.T) {
	t.Parallel()
	f := newHookFixture(t)
	if empty := f.deliveries(""); empty == nil || len(empty) != 0 {
		t.Errorf("an empty project lists %+v", empty)
	}
	f.add("good", f.receiver.url, "HOOK_SECRET", "initiative.created")
	f.add("bad", f.receiver.url, "UNSET_SECRET", "initiative.created")
	pass := f.processor()
	for _, title := range []string{"One", "Two", "Three"} {
		f.initiative("alpha", title)
	}
	pass()

	all := f.deliveries("")
	if len(all) != 6 {
		t.Fatalf("deliveries = %+v, want 6", all)
	}
	for i := 1; i < len(all); i++ {
		if all[i].EventID > all[i-1].EventID {
			t.Errorf("not newest first: %+v", all)
		}
	}
	for query, keep := range map[string]func(service.WebhookDeliveryView) bool{
		"?":                              func(service.WebhookDeliveryView) bool { return true },
		"?only_failed=false":             func(service.WebhookDeliveryView) bool { return true },
		"?only_failed=true":              func(v service.WebhookDeliveryView) bool { return v.Webhook == "bad" },
		"?webhook=good":                  func(v service.WebhookDeliveryView) bool { return v.Webhook == "good" },
		"?webhook=bad&only_failed=true":  func(v service.WebhookDeliveryView) bool { return v.Webhook == "bad" },
		"?webhook=good&only_failed=true": func(service.WebhookDeliveryView) bool { return false },
	} {
		var want []string
		for _, v := range all {
			if keep(v) {
				want = append(want, deliveryKey(v))
			}
		}
		for _, limit := range []int{1, 2, 3, 500} {
			got := walk(f.identityFixture, deliveriesPath+strings.TrimSuffix(query, "?"), limit, deliveryKey)
			if !slices.Equal(got, want) {
				t.Errorf("%q by %d = %v, want %v", query, limit, got, want)
			}
		}
	}

	first := decoded[page[service.WebhookDeliveryView]](t,
		f.asRoot(http.MethodGet, deliveriesPath+"?limit=1", ""), http.StatusOK)
	other := "good"
	if first.Items[0].Webhook == "good" {
		other = "bad"
	}
	for _, query := range []string{
		"?limit=1&webhook=" + other + "&cursor=" + first.NextCursor,
		"?cursor=nonsense", "?limit=0", "?limit=501", "?only_failed=1", "?webhook=", "?name=good",
	} {
		wantError(t, f.asRoot(http.MethodGet, deliveriesPath+query, ""), http.StatusBadRequest, codeInvalid)
	}
	wantError(t, f.asRoot(http.MethodGet, deliveriesPath+"?webhook=none", ""), http.StatusNotFound, codeNotFound)
}

func TestTestWebhook(t *testing.T) {
	t.Parallel()
	f := newHookFixture(t)
	f.add("hook", f.receiver.url, "HOOK_SECRET", "task.created")

	if got := f.ping("hook"); got != (service.WebhookTestView{Webhook: "hook", OK: true, Status: 204}) {
		t.Errorf("test = %+v", got)
	}
	f.receiver.mu.Lock()
	h, body := f.receiver.headers[0], f.receiver.bodies[0]
	f.receiver.mu.Unlock()
	if h.Get("X-Ralph-Event") != "webhook.ping" || !strings.HasPrefix(h.Get("X-Ralph-Delivery"), "ping-") ||
		h.Get("X-Ralph-Signature") != webhook.Sign([]byte(hookSecret), h.Get("X-Ralph-Timestamp"), body) ||
		!strings.Contains(string(body), "ping from ralph") {
		t.Errorf("sent %v %s", h, body)
	}

	decoded[service.WebhookView](t, f.asRoot(http.MethodPost, webhooksPath+"/hook/deactivate", ""), http.StatusOK)
	f.receiver.answer(http.StatusTeapot, "no, "+hookSecret)
	got := f.ping("hook")
	if got.OK || got.Status != http.StatusTeapot || got.Error != "webhook hook: HTTP 418: no, [redacted]" {
		t.Errorf("non-2xx = %+v", got)
	}

	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	f.add("gone", closed.URL, "HOOK_SECRET")
	if got := f.ping("gone"); got.OK || got.Status != 0 || got.Error == "" || got.Webhook != "gone" {
		t.Errorf("unreachable = %+v", got)
	}

	before := f.receiver.requests()
	for name, variable := range map[string]string{"unset": "UNSET_SECRET", "empty": "EMPTY_SECRET"} {
		f.add(name, f.receiver.url, variable)
		want := "environment variable " + variable + ", the secret of webhook " + name + ", is not set or is empty"
		if got := f.ping(name); got.OK || got.Status != 0 || got.Error != want {
			t.Errorf("%s variable = %+v", name, got)
		}
	}
	if f.receiver.requests() != before {
		t.Error("a ping without a secret was sent")
	}
	if rows := f.deliveries(""); len(rows) != 0 {
		t.Errorf("tests left deliveries %+v", rows)
	}
	wantError(t, f.asRoot(http.MethodPost, webhooksPath+"/hook/test", `{}`), http.StatusBadRequest, codeInvalid)
}
