package api

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

func publicly(hosts ...string) func(*Options, *sqlite.Store) {
	return func(o *Options, _ *sqlite.Store) { o.PublicHosts = hosts }
}

// initialize sends an initialize request that names host and has the headers.
func (f *mcpFixture) initialize(method, host, key string, header ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequestWithContext(f.t.Context(), method, f.url("alpha"), strings.NewReader(initializeBody))
	req.Host = host
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	f.http.Config.Handler.ServeHTTP(w, req)
	return w
}

func TestMCPHosts(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t, publicly("Ralph.Example", "ported.example:8443", "[2001:DB8:0::1]", "[2001:db8::2]:443", "192.0.2.7"))
	_, key := f.member("alice", domain.RoleWrite, f.alpha)

	for host, accepted := range map[string]bool{
		"localhost":      true,
		"LocalHost:8080": true,
		"127.0.0.1":      true,
		"127.0.0.1:8080": true,
		"127.9.8.7:1":    true,
		"[::1]":          true,
		"[::1]:8080":     true,

		"ralph.example":           true,
		"RALPH.EXAMPLE:443":       true,
		"ralph.example:8080":      true,
		"ported.example:8443":     true,
		"Ported.Example:8443":     true,
		"[2001:db8::1]":           true,
		"[2001:db8::1]:9000":      true,
		"[2001:db8:0:0::2]:443":   true,
		"192.0.2.7:80":            true,
		"ported.example":          false,
		"ported.example:443":      false,
		"[2001:db8::2]":           false,
		"[2001:db8::3]":           false,
		"evil.example":            false,
		"evil.example:8080":       false,
		"ralph.example.evil.test": false,
		"sub.ralph.example":       false,
		"ralph.example.":          false,
		"localhost.evil.example":  false,
		"127.0.0.1.evil.example":  false,
		"0.0.0.0:8080":            false,
		"192.0.2.8":               false,
		"::1":                     false,
		"ralph.example:":          false,
		"ralph.example:x":         false,
		"":                        false,
	} {
		t.Run(host, func(t *testing.T) {
			t.Parallel()
			w := f.initialize(http.MethodPost, host, key)
			if !accepted {
				wantError(t, w, http.StatusForbidden, codeForbidden)
			} else if w.Code != http.StatusOK {
				t.Errorf("got %d %s", w.Code, w.Body)
			}
		})
	}
}

func TestMCPAcceptsOnlyLoopbackHostsByDefault(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	_, key := f.member("alice", domain.RoleWrite, f.alpha)
	if w := f.initialize(http.MethodPost, "localhost", key); w.Code != http.StatusOK {
		t.Errorf("localhost: got %d %s", w.Code, w.Body)
	}
	wantError(t, f.initialize(http.MethodPost, "ralph.example", key), http.StatusForbidden, codeForbidden)
}

func TestMCPOrigins(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t, publicly("ralph.example"))
	_, key := f.member("alice", domain.RoleWrite, f.alpha)

	for name, tt := range map[string]struct {
		header   []string
		accepted bool
	}{
		"no Origin":                       {nil, true},
		"the same origin":                 {[]string{"Origin", "https://ralph.example"}, true},
		"same-origin fetch":               {[]string{"Sec-Fetch-Site", "same-origin"}, true},
		"made by the user":                {[]string{"Sec-Fetch-Site", "none"}, true},
		"another origin":                  {[]string{"Origin", "https://evil.example"}, false},
		"an opaque origin":                {[]string{"Origin", "null"}, false},
		"cross-site fetch":                {[]string{"Sec-Fetch-Site", "cross-site"}, false},
		"same-site fetch":                 {[]string{"Sec-Fetch-Site", "same-site"}, false},
		"cross-site fetch with an Origin": {[]string{"Sec-Fetch-Site", "cross-site", "Origin", "https://ralph.example"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := f.initialize(http.MethodPost, "ralph.example", key, tt.header...)
			if !tt.accepted {
				wantError(t, w, http.StatusForbidden, codeForbidden)
			} else if w.Code != http.StatusOK {
				t.Errorf("got %d %s", w.Code, w.Body)
			}
		})
	}
}

func TestMCPRefusesHostsAndOriginsBeforeAuthentication(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	p, key := f.member("alice", domain.RoleWrite, f.alpha)

	for name, w := range map[string]*httptest.ResponseRecorder{
		"no key, host":   f.initialize(http.MethodPost, "evil.example", ""),
		"no key, origin": f.initialize(http.MethodPost, "localhost", "", "Origin", "https://evil.example"),
		"GET":            f.initialize(http.MethodGet, "evil.example", key),
		"key as host":    f.initialize(http.MethodPost, key, ""),
	} {
		t.Run(name, func(t *testing.T) {
			wantError(t, w, http.StatusForbidden, codeForbidden)
			if w.Header().Get(requestIDHeader) == "" {
				t.Error("no request ID")
			}
			wantNoSecret(t, "the answer", w.Body.String(), key)
		})
	}
	stored, err := f.store.ListAPIKeys(t.Context(), p.ID)
	if err != nil || len(stored) == 0 {
		t.Fatal(err)
	}
	for _, k := range stored {
		if k.LastUsedAt != nil {
			t.Errorf("the key %s was used", k.Prefix)
		}
	}
}

func TestMCPGuardsNoOtherRoute(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t)
	for _, path := range []string{"/v1/health", "/v1/openapi.yaml"} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, f.url("alpha"), nil)
		req.URL.Path, req.Host = path, "evil.example"
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		w := httptest.NewRecorder()
		f.http.Config.Handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Errorf("%s: got %d %s", path, w.Code, w.Body)
		}
	}
}

// proxied sends requests with the Host of a public name to the address they are for.
type proxied struct {
	host string
	next http.RoundTripper
}

func (p proxied) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Host = p.host
	return p.next.RoundTrip(r)
}

func TestMCPThroughAReverseProxy(t *testing.T) {
	t.Parallel()
	f := newMCPFixture(t, publicly("ralph.example"))
	_, key := f.member("alice", domain.RoleWrite, f.alpha)
	if addr, ok := f.http.Listener.Addr().(*net.TCPAddr); !ok || !addr.IP.IsLoopback() {
		t.Fatalf("listening on %s, want loopback", f.http.Listener.Addr())
	}

	cs, err := f.dialThrough(t.Context(), "alpha", proxied{"ralph.example", bearer(key)}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	mustCallTool(t, cs, "task_quick", map[string]any{"title": "Fix"})
	if got := mustCallTool(t, cs, "status", nil); got == "" {
		t.Error("no status")
	}
	if len(f.events(f.alpha)) == 0 {
		t.Error("nothing was written")
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.url("alpha"), strings.NewReader(initializeBody))
	if err != nil {
		t.Fatal(err)
	}
	res, err := (&http.Client{Transport: proxied{"evil.example", bearer(key)}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusForbidden || !strings.Contains(string(body), `"code":"forbidden"`) {
		t.Errorf("an unlisted host got %d %s", res.StatusCode, body)
	}
}
