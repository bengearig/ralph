package api_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/api"
	"github.com/bengearig/ralph/internal/apikey"
	"github.com/bengearig/ralph/internal/cli"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/webhook"
)

const serveWait = 30 * time.Second

// serveLog keeps the JSON log of a running serve.
type serveLog struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	listening chan string
}

type logLine struct {
	Msg       string `json:"msg"`
	Address   string `json:"address"`
	Reason    string `json:"reason"`
	RequestID string `json:"request_id"`
}

// Write is given one line at a time by the log handler.
func (l *serveLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var line logLine
	if json.Unmarshal(p, &line) == nil && line.Msg == "listening" {
		l.listening <- line.Address
	}
	return l.buf.Write(p)
}

func (l *serveLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// refusal is the logged reason for rejecting the request, empty if none was.
func (l *serveLog) refusal(requestID string) string {
	for text := range strings.Lines(l.String()) {
		var line logLine
		if json.Unmarshal([]byte(text), &line) == nil && line.Msg == "request unauthenticated" && line.RequestID == requestID {
			return line.Reason
		}
	}
	return ""
}

// startServe runs "ralph serve" on db with the probe routes, until the test ends.
func startServe(t *testing.T, dir, db string, environ ...string) (address string, log *serveLog) {
	t.Helper()
	log = &serveLog{listening: make(chan string, 1)}
	rt := testRuntime(dir, io.Discard, log)
	rt.Environ = append([]string{"RALPH_LOG__FORMAT=json", databaseEnv(db)}, environ...)
	rt.NewAPIHandler = api.NewWithProbeRoutes
	// Not t.Context, which ends before the cleanup that awaits serve.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var err error
	go func() {
		defer close(done)
		err = cli.Execute(ctx, rt, []string{"serve", "--listen", "127.0.0.1:0"})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
			if err != nil {
				t.Errorf("serve: %v", err)
			}
		case <-time.After(serveWait):
			t.Error("serve did not return")
		}
	})
	select {
	case address = <-log.listening:
		return address, log
	case <-done:
		t.Fatalf("serve ended before listening: %v\n%s", err, log)
	case <-time.After(serveWait):
		t.Fatalf("serve did not log its address:\n%s", log)
	}
	return "", nil
}

type reply struct {
	status int
	header http.Header
	body   string
}

// send sets the Authorization header unless authorization is empty.
func send(t *testing.T, method, url, authorization string) reply {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), serveWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(res.Body)
	if err := errors.Join(err, res.Body.Close()); err != nil {
		t.Fatal(err)
	}
	return reply{status: res.StatusCode, header: res.Header, body: string(body)}
}

// outcome is the expected answer: an empty code means success.
type outcome struct {
	status int
	code   string
}

func TestServeAuthenticatesAndAuthorizes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db := filepath.Join(dir, "server.db")
	run := serverCommands(t, dir, db)
	createKey := func(principal string, flags ...string) identity.NewKey {
		t.Helper()
		var k identity.NewKey
		args := append([]string{"key", "create", principal, "--name", "test", "--json"}, flags...)
		if err := json.Unmarshal([]byte(run(args...)), &k); err != nil {
			t.Fatal(err)
		}
		return k
	}

	run("project", "create", "Alpha Project", "--slug", "alpha")
	for _, name := range []string{"reader", "writer", "leaver"} {
		run("principal", "add", name)
	}
	run("principal", "add", "root", "--admin")
	run("grant", "set", "reader", "alpha", "read")
	run("grant", "set", "writer", "alpha", "write")
	run("grant", "set", "leaver", "alpha", "write")
	reader, writer, admin := createKey("reader"), createKey("writer"), createKey("root")
	revoked, disabled := createKey("writer"), createKey("leaver")
	expired := createKey("writer", "--expires", "1ns")
	unknown, _, _, err := apikey.Generate(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	address, log := startServe(t, dir, db)
	project := func(slug string) string { return "http://" + address + "/v1/projects/" + slug }

	// Both work until the server commands below, run beside the server, end them.
	for _, k := range []identity.NewKey{revoked, disabled} {
		if got := send(t, http.MethodPost, project("alpha")+"/probe", "Bearer "+k.Secret); got.status != http.StatusNoContent {
			t.Fatalf("before revoking or disabling: %d %s", got.status, got.body)
		}
	}
	run("key", "revoke", revoked.Prefix, "--yes")
	run("principal", "disable", "leaver")

	principals := "http://" + address + "/v1/principals"
	if got := send(t, http.MethodGet, principals, "Bearer "+admin.Secret); got.status != http.StatusOK ||
		!strings.Contains(got.body, `"name":"root"`) {
		t.Errorf("principals as an admin: %d %s", got.status, got.body)
	}
	if got := send(t, http.MethodGet, principals, "Bearer "+writer.Secret); got.status != http.StatusForbidden {
		t.Errorf("principals without the admin right: %d %s", got.status, got.body)
	}

	ok, written := outcome{status: http.StatusOK}, outcome{status: http.StatusNoContent}
	unauthenticated := outcome{http.StatusUnauthorized, "unauthenticated"}
	forbidden := outcome{http.StatusForbidden, "forbidden"}
	notFound := outcome{http.StatusNotFound, "not_found"}
	for _, tc := range []struct {
		name          string
		authorization string
		slug          string
		read, write   outcome
		// refusal is why the server logs that it rejected the key.
		refusal string
	}{
		{"no key", "", "alpha", unauthenticated, unauthenticated, "no Authorization header"},
		{"malformed key", "Bearer ralph_nonsense", "alpha", unauthenticated, unauthenticated, "malformed key"},
		{"unknown key", "Bearer " + unknown, "alpha", unauthenticated, unauthenticated, "unknown key"},
		{"revoked key", "Bearer " + revoked.Secret, "alpha", unauthenticated, unauthenticated, "key revoked"},
		{"expired key", "Bearer " + expired.Secret, "alpha", unauthenticated, unauthenticated, "key expired"},
		{"disabled principal", "Bearer " + disabled.Secret, "alpha", unauthenticated, unauthenticated, "principal disabled"},
		{"read-only", "Bearer " + reader.Secret, "alpha", ok, forbidden, ""},
		{"read-write", "Bearer " + writer.Secret, "alpha", ok, written, ""},
		{"admin without a grant", "Bearer " + admin.Secret, "alpha", notFound, notFound, ""},
		{"unknown project", "Bearer " + writer.Secret, "nope", notFound, notFound, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, request := range []struct {
				method, url string
				want        outcome
				body        string
			}{
				{http.MethodGet, project(tc.slug), tc.read, `{"id":"P-1","slug":"alpha","name":"Alpha Project","repositories":[]}`},
				{http.MethodPost, project(tc.slug) + "/probe", tc.write, ""},
			} {
				got := send(t, request.method, request.url, tc.authorization)
				if got.status != request.want.status {
					t.Errorf("%s = %d %s, want %d", request.method, got.status, got.body, request.want.status)
					continue
				}
				if reason := log.refusal(got.header.Get("X-Request-Id")); reason != tc.refusal {
					t.Errorf("%s: refused for %q, want %q", request.method, reason, tc.refusal)
				}
				if request.want.code == "" {
					if got.body != request.body {
						t.Errorf("%s: body = %q, want %q", request.method, got.body, request.body)
					}
					continue
				}
				var body struct {
					Error struct {
						Code string `json:"code"`
					} `json:"error"`
				}
				if err := json.Unmarshal([]byte(got.body), &body); err != nil || body.Error.Code != request.want.code {
					t.Errorf("%s: body = %q, %v; want code %q", request.method, got.body, err, request.want.code)
				}
				var challenge string
				if request.want.status == http.StatusUnauthorized {
					challenge = "Bearer"
				}
				if c := got.header.Get("WWW-Authenticate"); c != challenge {
					t.Errorf("%s: WWW-Authenticate = %q, want %q", request.method, c, challenge)
				}
			}
		})
	}
}

func TestServeSignsWebhookTestsFromItsEnvironment(t *testing.T) {
	t.Parallel()
	const secret = "hush-served-51ab"
	dir := t.TempDir()
	db := filepath.Join(dir, "server.db")
	run := serverCommands(t, dir, db)
	run("project", "create", "Alpha", "--slug", "alpha")
	run("principal", "add", "root", "--admin")
	run("grant", "set", "root", "alpha", "write")
	var k identity.NewKey
	if err := json.Unmarshal([]byte(run("key", "create", "root", "--name", "test", "--json")), &k); err != nil {
		t.Fatal(err)
	}

	signed := make(chan bool, 1)
	receiver := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		signed <- err == nil &&
			r.Header.Get("X-Ralph-Signature") == webhook.Sign([]byte(secret), r.Header.Get("X-Ralph-Timestamp"), body)
	}))
	t.Cleanup(receiver.Close)

	address, log := startServe(t, dir, db, "HOOK_SECRET="+secret)
	post := func(path, body string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), serveWait)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost,
			"http://"+address+"/v1/projects/alpha/webhooks"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+k.Secret)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(res.Body)
		if err := errors.Join(err, res.Body.Close()); err != nil {
			t.Fatal(err)
		}
		if res.StatusCode >= http.StatusMultipleChoices {
			t.Fatalf("POST %s: %d %s", path, res.StatusCode, data)
		}
		return string(data)
	}
	added := post("", `{"name":"hook","url":"`+receiver.URL+`","secret_env":"HOOK_SECRET"}`)
	tested := post("/hook/test", "")
	if !strings.Contains(tested, `"ok":true`) {
		t.Fatalf("test = %s", tested)
	}
	if !<-signed {
		t.Error("the ping was not signed with the server's secret")
	}
	if strings.Contains(added+tested+log.String(), secret) {
		t.Errorf("the secret leaked: %s %s %s", added, tested, log)
	}
}

func TestServeBuildsTheTrackerFromItsSettings(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		environ []string
		message string
	}{
		"no provider": {nil, "issue_tracker.provider"},
		"no token": {
			[]string{"RALPH_ISSUE_TRACKER__PROVIDER=github"}, "issue_tracker.github.token_env",
		},
		// A bare number is refused by the tracker, which needed the token.
		"configured": {
			[]string{"RALPH_ISSUE_TRACKER__PROVIDER=github", "RALPH_GITHUB_TOKEN=hush"}, "<owner>/<repo>#<number>",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			db := filepath.Join(dir, "server.db")
			run := serverCommands(t, dir, db)
			run("project", "create", "Alpha", "--slug", "alpha")
			run("principal", "add", "root", "--admin")
			run("grant", "set", "root", "alpha", "write")
			var k identity.NewKey
			if err := json.Unmarshal([]byte(run("key", "create", "root", "--name", "test", "--json")), &k); err != nil {
				t.Fatal(err)
			}
			address, _ := startServe(t, dir, db, tt.environ...)

			ctx, cancel := context.WithTimeout(t.Context(), serveWait)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost,
				"http://"+address+"/v1/projects/alpha/initiatives/from-issue", strings.NewReader(`{"issue":"1"}`))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+k.Secret)
			req.Header.Set("Content-Type", "application/json")
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(res.Body)
			if err := errors.Join(err, res.Body.Close()); err != nil {
				t.Fatal(err)
			}
			var body struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(data, &body); err != nil || res.StatusCode != http.StatusBadRequest ||
				body.Error.Code != "invalid" || !strings.Contains(body.Error.Message, tt.message) {
				t.Errorf("got %d %s, %v; want invalid naming %s", res.StatusCode, data, err, tt.message)
			}
		})
	}
}
