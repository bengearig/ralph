package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/api"
	"github.com/bengearig/ralph/internal/apikey"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/fscheck"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

// runningServe is ralph serve running in the background.
type runningServe struct {
	t        *testing.T
	address  string
	database string
	driver   string
	cancel   context.CancelFunc
	done     chan struct{}
	err      error
	log      *lineWriter
}

// startServe runs serve on a free loopback port and returns once it has logged its address.
func startServe(t *testing.T, rt Runtime, mod func(*builder), args ...string) *runningServe {
	t.Helper()
	log := newLineWriter()
	rt.Err = log
	rt.Environ = append([]string{"RALPH_LOG__FORMAT=json"}, rt.Environ...)
	b := newBuilder(rt)
	if mod != nil {
		mod(b)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &runningServe{t: t, cancel: cancel, done: make(chan struct{}), log: log}
	go func() {
		s.err = b.execute(ctx, append([]string{"serve", "--listen", "127.0.0.1:0"}, args...))
		close(s.done)
	}()
	t.Cleanup(func() {
		cancel()
		_ = s.wait()
	})
	deadline := time.After(waitLimit)
	for {
		select {
		case line := <-log.writes:
			var entry struct{ Msg, Address, Database, Driver string }
			if err := json.Unmarshal([]byte(line), &entry); err == nil && entry.Msg == "listening" {
				s.address, s.database, s.driver = entry.Address, entry.Database, entry.Driver
				return s
			}
		case <-s.done:
			t.Fatalf("serve ended before listening: %v\n%s", s.err, log)
		case <-deadline:
			t.Fatalf("serve did not log its address:\n%s", log)
		}
	}
}

func (s *runningServe) wait() error {
	s.t.Helper()
	select {
	case <-s.done:
		return s.err
	case <-time.After(waitLimit):
		s.t.Error("serve did not return")
		return errors.New("serve did not return")
	}
}

func (s *runningServe) stop() error {
	s.t.Helper()
	s.cancel()
	return s.wait()
}

type response struct {
	status int
	body   string
	err    error
}

func getHealth(address string) response {
	return get(address, "/v1/health", "")
}

// get sends key as a bearer token unless it is empty.
func get(address, path, key string) response {
	ctx, cancel := context.WithTimeout(context.Background(), waitLimit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+path, nil)
	if err != nil {
		return response{err: err}
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := client.Do(req)
	if err != nil {
		return response{err: err}
	}
	body, err := io.ReadAll(res.Body)
	return response{status: res.StatusCode, body: string(body), err: errors.Join(err, res.Body.Close())}
}

// portFree reports whether nothing listens on address any more.
func portFree(address string) bool {
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", address)
	if err != nil {
		return false
	}
	return ln.Close() == nil
}

// databaseEnv is the environment variable that names the database at path.
func databaseEnv(path string) string {
	return config.EnvVar("storage.path") + "=" + path
}

// withDatabase returns rt with path added to its environment as the database.
func withDatabase(rt Runtime, path string) Runtime {
	rt.Environ = append(slices.Clone(rt.Environ), databaseEnv(path))
	return rt
}

// runServe runs a serve that is expected to fail; the deadline ends one that serves instead.
func runServe(t *testing.T, rt Runtime, args ...string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), waitLimit)
	defer cancel()
	err := Execute(ctx, rt, append([]string{"serve"}, args...))
	if ctx.Err() != nil {
		t.Fatalf("serve ran until the deadline: %v", err)
	}
	return err
}

// assertExitOne checks that err maps to none of the other exit codes.
func assertExitOne(t *testing.T, err error) {
	t.Helper()
	var exit *errs.ExitError
	if err == nil || errors.As(err, &exit) || errors.Is(err, errs.ErrInterrupted) ||
		errors.Is(err, errs.ErrNotImplemented) || errors.Is(err, errs.ErrNeedsHuman) {
		t.Errorf("err = %v, want exit code 1", err)
	}
}

func assertEmptyDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("%s holds %v, want nothing", dir, entries)
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestServeWithoutAProject(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t)
	db := filepath.Join(t.TempDir(), "server.db")
	s := startServe(t, withDatabase(rt, db), nil)
	if s.database != db {
		t.Errorf("logged database = %q, want %q", s.database, db)
	}
	if got := getHealth(s.address); got.err != nil || got.status != http.StatusOK || got.body != `{"status":"ok"}` {
		t.Errorf("health = %+v, want 200", got)
	}
	if err := s.stop(); err != nil {
		t.Errorf("err = %v, want nil", err)
	}
	if !portFree(s.address) {
		t.Errorf("%s is still listening", s.address)
	}
	if _, err := os.Stat(db); err != nil {
		t.Error(err)
	}
	assertEmptyDir(t, rt.WorkDir)
}

func TestServeWithSeveralProjects(t *testing.T) {
	t.Parallel()
	for name, slugs := range map[string][]string{"none": nil, "two": {"alpha", "beta"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rt, _, _ := testRuntime(t)
			embedder := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("start-up asked the embedder for %s", r.URL.Path)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			t.Cleanup(embedder.Close)
			rt.Environ = []string{"RALPH_EMBEDDINGS__PROVIDER=ollama", "RALPH_EMBEDDINGS__OLLAMA__BASE_URL=" + embedder.URL}
			db := filepath.Join(t.TempDir(), "server.db")
			createProjects(t, db, slugs...)
			s := startServe(t, withDatabase(rt, db), nil)
			if got := getHealth(s.address); got.err != nil || got.status != http.StatusOK {
				t.Errorf("health = %+v, want 200", got)
			}
			if err := s.stop(); err != nil {
				t.Error(err)
			}

			st, err := sqlite.Open(context.Background(), db, sqlite.WithoutSync())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = st.Close() }()
			projects, err := st.ListProjects(context.Background())
			if err != nil || len(projects) != len(slugs) {
				t.Errorf("projects = %v, %v; want %d", projects, err, len(slugs))
			}
			if id, err := store.StoreID(context.Background(), st); err != nil || id == "" {
				t.Errorf("store identifier = %q, %v", id, err)
			}
		})
	}
}

func createProjects(t *testing.T, path string, slugs ...string) {
	t.Helper()
	st, err := sqlite.Open(context.Background(), path, sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	}()
	for _, slug := range slugs {
		p := domain.Project{Slug: slug, Name: slug}
		if err := st.CreateProject(context.Background(), &p); err != nil {
			t.Fatal(err)
		}
	}
}

// createKey adds a principal with a key to the database at path and returns the key.
func createKey(t *testing.T, path string) string {
	t.Helper()
	st, err := sqlite.Open(context.Background(), path, sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	}()
	p := domain.Principal{Name: "alice", Kind: domain.PrincipalAPIKey}
	if err := st.CreatePrincipal(context.Background(), &p); err != nil {
		t.Fatal(err)
	}
	key, prefix, hash, err := apikey.Generate(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	k := domain.APIKey{PrincipalID: p.ID, Name: "test", Prefix: prefix, Hash: hash}
	if err := st.CreateAPIKey(context.Background(), &k); err != nil {
		t.Fatal(err)
	}
	return key
}

func TestServeAuthenticatesAgainstItsDatabase(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t)
	db := filepath.Join(t.TempDir(), "server.db")
	key := createKey(t, db)
	s := startServe(t, withDatabase(rt, db), nil)
	if got := get(s.address, "/nope", ""); got.err != nil || got.status != http.StatusUnauthorized {
		t.Errorf("without a key = %+v, want 401", got)
	}
	// No route is found, which only an authenticated request learns.
	if got := get(s.address, "/nope", key); got.err != nil || got.status != http.StatusNotFound {
		t.Errorf("with a key = %+v, want 404", got)
	}
	if err := s.stop(); err != nil {
		t.Error(err)
	}
}

func TestServeNeedsADatabasePath(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t)
	err := runServe(t, rt, "--listen", "127.0.0.1:0")
	assertExitOne(t, err)
	assertNamesDatabaseSetting(t, err)
	assertEmptyDir(t, rt.WorkDir)
}

func assertNamesDatabaseSetting(t *testing.T, err error) {
	t.Helper()
	for _, want := range []string{"storage.path", "--config", config.EnvVar("storage.path")} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want one naming %s", err, want)
		}
	}
}

func TestDatabaseFlagIsUnknown(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"serve", "--db", "x"}, {"server", "--db", "x", "project", "list"}} {
		rt, out, _ := testRuntime(t)
		ctx, cancel := context.WithTimeout(t.Context(), waitLimit)
		defer cancel()
		err := Execute(ctx, withDatabase(rt, "server.db"), args)
		if err == nil || !strings.Contains(err.Error(), "unknown flag: --db") || out.Len() != 0 {
			t.Errorf("%v: %q, %v; want an unknown flag", args, out, err)
		}
		assertEmptyDir(t, rt.WorkDir)
	}
}

func TestServeDatabasePathPrecedence(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		environ []string
		extra   bool
		want    string
	}{
		{name: "user file", want: "file.db"},
		{name: "config file over user file", extra: true, want: "extra.db"},
		{name: "environment over user file", environ: []string{"RALPH_STORAGE__PATH=env.db"}, want: "env.db"},
		{name: "environment over config file", environ: []string{"RALPH_STORAGE__PATH=env.db"}, extra: true, want: "env.db"},
		{name: "listen flag over setting", environ: []string{"RALPH_SERVER__LISTEN=0.0.0.0:1"}, want: "file.db"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rt, _, _ := testRuntime(t)
			configDir := t.TempDir()
			rt.ConfigDir = func() (string, error) { return configDir, nil }
			rt.Environ = tc.environ
			writeFile(t, config.GlobalPath(configDir), "storage:\n  path: file.db\n")

			var args []string
			if tc.extra {
				path := filepath.Join(t.TempDir(), "server.yaml")
				writeFile(t, path, "storage:\n  path: extra.db\n")
				args = []string{"--config", path}
			}

			s := startServe(t, rt, nil, args...)
			want := filepath.Join(rt.WorkDir, tc.want)
			if s.database != want {
				t.Errorf("logged database = %q, want %q", s.database, want)
			}
			if _, err := os.Stat(want); err != nil {
				t.Error(err)
			}
			if err := s.stop(); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestServeAddressRule(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		listen         string
		allow, exposed bool
		refused        bool
	}{
		{listen: "127.0.0.1:0"},
		{listen: "localhost:0", allow: true},
		{listen: "0.0.0.0:8080", refused: true},
		{listen: "0.0.0.0:8080", allow: true, exposed: true},
		{listen: ":8080", allow: true, exposed: true},
	} {
		exposed, err := checkListenAddress(tc.listen, tc.allow)
		if exposed != tc.exposed || (err != nil) != tc.refused {
			t.Errorf("checkListenAddress(%q, %v) = %v, %v", tc.listen, tc.allow, exposed, err)
		}
	}
}

func TestServeAnnouncesExposure(t *testing.T) {
	t.Parallel()
	for _, exposed := range []bool{false, true} {
		var out bytes.Buffer
		announce(slog.New(slog.NewTextHandler(&out, nil)), "0.0.0.0:1", slog.String("database", "/db"), exposed)
		if got := strings.Contains(out.String(), "level=WARN"); got != exposed {
			t.Errorf("exposed %v, warning logged %v:\n%s", exposed, got, out.String())
		}
		if !strings.Contains(out.String(), "msg=listening address=0.0.0.0:1 database=/db") {
			t.Errorf("no listening line:\n%s", out.String())
		}
	}
}

func TestServeRefusesNonLoopbackBeforeOpening(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t)
	err := runServe(t, withDatabase(rt, filepath.Join("data", "server.db")), "--listen", "0.0.0.0:0")
	assertExitOne(t, err)
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "--allow-non-loopback") {
		t.Errorf("err = %v, want one naming --allow-non-loopback", err)
	}
	assertEmptyDir(t, rt.WorkDir)
}

func TestServeAllowNonLoopbackPassesTheCheck(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t)
	// A documentation address no interface holds, so no external port is opened.
	err := runServe(t, withDatabase(rt, "server.db"), "--listen", "192.0.2.1:0", "--allow-non-loopback")
	if op, ok := errors.AsType[*net.OpError](err); !ok || op.Op != "listen" {
		t.Errorf("err = %v, want the listen to fail", err)
	}
	if _, err := os.Stat(filepath.Join(rt.WorkDir, "server.db")); err != nil {
		t.Errorf("database: %v, want start-up to get past the address rule", err)
	}
}

func TestServePortInUse(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t)
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	err = runServe(t, withDatabase(rt, "server.db"), "--listen", ln.Addr().String())
	assertExitOne(t, err)
	if op, ok := errors.AsType[*net.OpError](err); !ok || op.Op != "listen" || !strings.Contains(err.Error(), ln.Addr().String()) {
		t.Errorf("err = %v, want a listen error for %s", err, ln.Addr())
	}
}

// heldServe is a serve with one health request held before it reaches the API.
type heldServe struct {
	*runningServe
	release func()
	got     chan response
}

func startHeldServe(t *testing.T, rt Runtime) heldServe {
	t.Helper()
	entered, released := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(released) })
	s := startServe(t, withDatabase(rt, "server.db"), func(b *builder) {
		b.wrapHandler = func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(entered)
				<-released
				next.ServeHTTP(w, r)
			})
		}
	})
	t.Cleanup(release)
	got := make(chan response, 1)
	go func() { got <- getHealth(s.address) }()
	select {
	case <-entered:
	case <-time.After(waitLimit):
		t.Fatal("the request did not reach the handler")
	}
	return heldServe{runningServe: s, release: release, got: got}
}

func TestServeFinishesRequestsInFlight(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t)
	s := startHeldServe(t, rt)
	s.cancel()

	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	deadline := time.After(waitLimit)
	for !portFree(s.address) {
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatal("serve did not stop accepting")
		}
	}
	select {
	case <-s.done:
		t.Fatalf("serve returned with a request in flight: %v", s.err)
	default:
	}

	s.release()
	// 200 also shows that the store was still open.
	if got := <-s.got; got.err != nil || got.status != http.StatusOK {
		t.Errorf("held request = %+v, want 200", got)
	}
	if err := s.wait(); err != nil {
		t.Errorf("err = %v, want nil", err)
	}
}

func TestServeCutsOffRequestsAfterShutdownTimeout(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t)
	rt.Environ = []string{"RALPH_SERVER__SHUTDOWN_TIMEOUT=10ms"}
	s := startHeldServe(t, rt)
	err := s.stop()
	assertExitOne(t, err)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "server.shutdown_timeout") {
		t.Errorf("err = %v, want the shutdown timeout", err)
	}
	if got := <-s.got; got.err == nil {
		t.Errorf("held request = %+v, want a closed connection", got)
	}
}

func TestServeIgnoresTheProject(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t)
	configDir := t.TempDir()
	rt.ConfigDir = func() (string, error) { return configDir, nil }
	initProject(t, rt)
	projectDB := filepath.Join(rt.WorkDir, names.ProjectDir, "ralph.db")
	before, err := os.ReadFile(projectDB)
	if err != nil {
		t.Fatal(err)
	}

	writeFile(t, config.ProjectPath(rt.WorkDir), "storage:\n  path: project.db\n")
	err = runServe(t, rt, "--listen", "127.0.0.1:0")
	assertNamesDatabaseSetting(t, err)

	writeFile(t, config.ProjectPath(rt.WorkDir), "no_such_setting: true\n")
	db := filepath.Join(t.TempDir(), "server.db")
	s := startServe(t, withDatabase(rt, db), nil, "--project-dir", rt.WorkDir)
	if s.database != db {
		t.Errorf("logged database = %q, want %q", s.database, db)
	}
	if err := s.stop(); err != nil {
		t.Error(err)
	}

	after, err := os.ReadFile(projectDB)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("the project's database changed")
	}
	if _, err := os.Stat(filepath.Join(rt.WorkDir, "project.db")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("project.db: %v, want it absent", err)
	}
}

func TestServeSkipsProjectHooks(t *testing.T) {
	t.Parallel()
	cmd, _, err := newBuilder(Runtime{}).root.Find([]string{"serve"})
	if err != nil {
		t.Fatal(err)
	}
	if !skipsFreshness(cmd) || cmd.Annotations[annotationSkipAuto] == "" {
		t.Error("serve must skip the freshness check and the automatic processing pass")
	}
}

func TestServeRefusesUnsafeFileSystem(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t)
	rt.DetectFileSystem = func(string) (fscheck.Info, error) { return fscheck.Info{Type: "nfs", Unsafe: true}, nil }
	err := runServe(t, withDatabase(rt, filepath.Join("data", "server.db")), "--listen", "127.0.0.1:0")
	assertExitOne(t, err)
	if !errors.Is(err, fscheck.ErrUnsafeFileSystem) {
		t.Errorf("err = %v, want ErrUnsafeFileSystem", err)
	}
	assertEmptyDir(t, rt.WorkDir)

	rt.Environ = []string{"RALPH_STORAGE__ALLOW_UNSAFE_PATH=true"}
	if err := startServe(t, withDatabase(rt, "server.db"), nil).stop(); err != nil {
		t.Error(err)
	}
}

func TestStoreHealth(t *testing.T) {
	t.Parallel()
	st, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "server.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	healthy := storeHealth(st)
	if err := healthy(context.Background()); err != nil {
		t.Errorf("open store: %v", err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := healthy(cancelled); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled request: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if err := healthy(context.Background()); err == nil {
		t.Error("closed store reports healthy")
	}
}

func TestServeGivesTheAPITheReceiveSettings(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t)
	rt.Environ = []string{"RALPH_RECEIVE__CONFIRM_OUTLINE=true", "RALPH_SERVER__PUBLIC_HOSTS=ralph.example"}
	db := filepath.Join(t.TempDir(), "server.db")
	given := make(chan api.Options, 1)
	startServe(t, withDatabase(rt, db), func(b *builder) {
		b.rt.NewAPIHandler = func(o api.Options) http.Handler {
			given <- o
			return api.New(o)
		}
	})
	select {
	case o := <-given:
		if !o.ConfirmOutline {
			t.Error("ConfirmOutline is not set")
		}
		if !slices.Equal(o.PublicHosts, []string{"ralph.example"}) {
			t.Errorf("PublicHosts = %q", o.PublicHosts)
		}
	case <-time.After(waitLimit):
		t.Fatal("serve built no handler")
	}
}
