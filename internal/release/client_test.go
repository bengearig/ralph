package release

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/version"
)

const releaseFixture = `{"tag_name":"v1.2.3","draft":false,"prerelease":false,"assets":[
 {"name":"ralph-next_v1.2.3_linux_amd64.tar.gz","browser_download_url":"https://example.test/a.tar.gz","size":42},
 {"name":"checksums.txt","browser_download_url":"https://example.test/checksums.txt","size":7}]}`

func checkHeaders(t *testing.T, r *http.Request) {
	t.Helper()
	for k, want := range map[string]string{
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
		"User-Agent":           names.Binary + "/" + version.Version,
	} {
		if got := r.Header.Get(k); got != want {
			t.Errorf("header %s = %q, want %q", k, got, want)
		}
	}
	if r.Header.Get("Authorization") != "" {
		t.Error("request carries credentials")
	}
}

func TestLatestAndByTag(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkHeaders(t, r)
		switch r.URL.Path {
		case "/repos/bengearig/ralph/releases/latest", "/repos/bengearig/ralph/releases/tags/v1.2.3":
			_, _ = fmt.Fprint(w, releaseFixture)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL+"/", nil)

	for name, get := range map[string]func() (Release, error){
		"Latest": func() (Release, error) { return c.Latest(context.Background()) },
		"ByTag":  func() (Release, error) { return c.ByTag(context.Background(), "v1.2.3") },
	} {
		rel, err := get()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if rel.Tag != "v1.2.3" || rel.Prerelease || len(rel.Assets) != 2 {
			t.Fatalf("%s: unexpected release %+v", name, rel)
		}
		a, ok := rel.Asset("ralph-next_v1.2.3_linux_amd64.tar.gz")
		if !ok || a.URL != "https://example.test/a.tar.gz" || a.Size != 42 {
			t.Errorf("%s: asset = %+v, %v", name, a, ok)
		}
		if _, ok := rel.Asset("nope"); ok {
			t.Errorf("%s: found a missing asset", name)
		}
	}

	if _, err := c.ByTag(context.Background(), "v9.9.9"); !errors.Is(err, ErrNotFound) {
		t.Errorf("ByTag missing = %v, want ErrNotFound", err)
	}
}

func TestStatusErrors(t *testing.T) {
	t.Parallel()
	reset := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	cases := []struct {
		name    string
		handler http.HandlerFunc
		want    []string
		notFnd  bool
	}{
		{"404", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }, nil, true},
		{"403 rate limit", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", fmt.Sprint(reset.Unix()))
			w.WriteHeader(http.StatusForbidden)
		}, []string{"rate limit", "403", "2030-01-02T03:04:05Z"}, false},
		{"429", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
		}, []string{"rate limit", "429", "resets at"}, false},
		{"403 other", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-RateLimit-Remaining", "10")
			w.WriteHeader(http.StatusForbidden)
		}, []string{"403"}, false},
		{"500", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprint(w, "boom")
		}, []string{"500", "boom"}, false},
		{"oversize", func(w http.ResponseWriter, r *http.Request) {
			_, _ = fmt.Fprint(w, `{"tag_name":"`+strings.Repeat("a", maxJSONBody)+`"}`)
		}, []string{"exceeds"}, false},
		{"bad json", func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(w, "{") }, []string{"decode"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			_, err := NewClient(srv.URL, nil).Latest(context.Background())
			if err == nil {
				t.Fatal("no error")
			}
			if errors.Is(err, ErrNotFound) != tc.notFnd {
				t.Errorf("ErrNotFound match = %v, error %v", !tc.notFnd, err)
			}
			if tc.name == "403 other" && strings.Contains(err.Error(), "rate limit") {
				t.Errorf("non-rate-limit 403 reported as rate limit: %v", err)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
}

func TestCancellation(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	c := NewClient(srv.URL, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.Latest(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Latest error = %v, want deadline exceeded", err)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel2()
	if _, err := c.Download(ctx2, srv.URL+"/x", &bytes.Buffer{}, 10); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Download error = %v, want deadline exceeded", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Error("cancellation was not prompt")
	}
}

func TestNewest(t *testing.T) {
	t.Parallel()
	const list = `[
 {"tag_name":"v3.0.0","draft":true,"prerelease":false},
 {"tag_name":"v2.0.0-rc.1","draft":false,"prerelease":true},
 {"tag_name":"v1.9.0","draft":false,"prerelease":false},
 {"tag_name":"v1.10.0","draft":false,"prerelease":false},
 {"tag_name":"nightly","draft":false,"prerelease":false}]`
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkHeaders(t, r)
		query = r.URL.RawQuery
		if r.URL.Path != "/repos/bengearig/ralph/releases" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprint(w, list)
	}))
	defer srv.Close()
	c := NewClient(srv.URL, nil)

	if r, err := c.Newest(context.Background(), false); err != nil || r.Tag != "v1.10.0" {
		t.Errorf("Newest(false) = %q, %v", r.Tag, err)
	}
	if query != "per_page=100" {
		t.Errorf("query = %q", query)
	}
	if r, err := c.Newest(context.Background(), true); err != nil || r.Tag != "v2.0.0-rc.1" {
		t.Errorf("Newest(true) = %q, %v", r.Tag, err)
	}

	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `[{"tag_name":"v1.0.0","draft":true},{"tag_name":"nightly"},{"tag_name":"v1.1.0-rc.1","prerelease":true}]`)
	}))
	defer empty.Close()
	if _, err := NewClient(empty.URL, nil).Newest(context.Background(), false); !errors.Is(err, ErrNotFound) {
		t.Errorf("Newest with nothing eligible = %v, want ErrNotFound", err)
	}
}

func TestReleaseBodyDecodes(t *testing.T) {
	t.Parallel()
	const withBody = `{"tag_name":"v1.2.3","body":"* notes\n* more"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, withBody)
	}))
	defer srv.Close()
	c := NewClient(srv.URL, nil)
	for name, get := range map[string]func() (Release, error){
		"Latest": func() (Release, error) { return c.Latest(context.Background()) },
		"ByTag":  func() (Release, error) { return c.ByTag(context.Background(), "v1.2.3") },
	} {
		rel, err := get()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if rel.Body != "* notes\n* more" {
			t.Errorf("%s: body = %q", name, rel.Body)
		}
	}
}

func TestBetween(t *testing.T) {
	t.Parallel()
	const list = `[
 {"tag_name":"v1.4.0","body":"b1.4.0"},
 {"tag_name":"nightly","body":"bn"},
 {"tag_name":"v1.3.0","body":"page1.3.0"},
 {"tag_name":"v1.2.0-rc.1","prerelease":true,"body":"b1.2.0-rc.1"},
 {"tag_name":"v1.2.0","body":"b1.2.0"},
 {"tag_name":"v1.1.5","draft":true,"body":"draft"},
 {"tag_name":"v1.1.0","body":"b1.1.0"},
 {"tag_name":"v1.0.0","body":"b1.0.0"},
 {"tag_name":"v0.9.0","body":"b0.9.0"}]`
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkHeaders(t, r)
		query = r.URL.RawQuery
		if r.URL.Path != "/repos/bengearig/ralph/releases" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprint(w, list)
	}))
	defer srv.Close()
	c := NewClient(srv.URL, nil)
	ctx := context.Background()

	type tb struct{ tag, body string }
	got := func(rels []Release) []tb {
		var out []tb
		for _, r := range rels {
			out = append(out, tb{r.Tag, r.Body})
		}
		return out
	}
	check := func(name string, rels []Release, err error, want ...tb) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		g := got(rels)
		if len(g) != len(want) {
			t.Fatalf("%s: got %v, want %v", name, g, want)
		}
		for i := range want {
			if g[i] != want[i] {
				t.Fatalf("%s: got %v, want %v", name, g, want)
			}
		}
	}

	v100 := mustVersion(t, "v1.0.0")
	target := Release{Tag: "v1.3.0", Body: "target1.3.0"}

	rels, err := c.Between(ctx, v100, target, false)
	check("stable", rels, err, tb{"v1.1.0", "b1.1.0"}, tb{"v1.2.0", "b1.2.0"}, tb{"v1.3.0", "target1.3.0"})
	if query != "per_page=100" {
		t.Errorf("query = %q", query)
	}

	rels, err = c.Between(ctx, v100, target, true)
	check("with pre-releases", rels, err, tb{"v1.1.0", "b1.1.0"}, tb{"v1.2.0-rc.1", "b1.2.0-rc.1"}, tb{"v1.2.0", "b1.2.0"}, tb{"v1.3.0", "target1.3.0"})

	absent := Release{Tag: "v1.3.1", Body: "absent"}
	rels, err = c.Between(ctx, mustVersion(t, "v1.2.0"), absent, false)
	check("target off the page", rels, err, tb{"v1.3.0", "page1.3.0"}, tb{"v1.3.1", "absent"})

	rels, err = c.Between(ctx, v100, Release{Tag: "v1.3.0", Prerelease: true, Body: "pre target"}, false)
	check("pre-release target", rels, err, tb{"v1.1.0", "b1.1.0"}, tb{"v1.2.0", "b1.2.0"}, tb{"v1.3.0", "pre target"})

	rels, err = c.Between(ctx, mustVersion(t, "v1.3.0"), target, false)
	check("target equals after", rels, err, tb{"v1.3.0", "target1.3.0"})

	if _, err := c.Between(ctx, v100, Release{Tag: "nightly"}, false); err == nil {
		t.Error("non-release target accepted")
	}

	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer fail.Close()
	rels, err = NewClient(fail.URL, nil).Between(ctx, v100, target, false)
	if err == nil || !strings.Contains(err.Error(), "500") || rels != nil {
		t.Errorf("server error = %v, %v", rels, err)
	}
}

func TestDownload(t *testing.T) {
	t.Parallel()
	body := bytes.Repeat([]byte("ralph"), 1000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkHeaders(t, r)
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/nocontent" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	c := NewClient(srv.URL, nil)

	want := sha256.Sum256(body)
	var buf bytes.Buffer
	sum, err := c.Download(context.Background(), srv.URL+"/a", &buf, int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	if sum != hex.EncodeToString(want[:]) || !bytes.Equal(buf.Bytes(), body) {
		t.Errorf("sum = %s, copied %d bytes", sum, buf.Len())
	}

	buf.Reset()
	if _, err := c.Download(context.Background(), srv.URL+"/a", &buf, int64(len(body))-1); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("one byte over max: %v", err)
	}
	if int64(buf.Len()) > int64(len(body))-1 {
		t.Errorf("wrote %d bytes past the cap", buf.Len())
	}
	if _, err := c.Download(context.Background(), srv.URL+"/missing", &buf, 1<<20); !errors.Is(err, ErrNotFound) {
		t.Errorf("404 = %v", err)
	}
	if _, err := c.Download(context.Background(), srv.URL+"/nocontent", &buf, 1<<20); err == nil {
		t.Error("204 accepted")
	}
}

func TestRepositoryMatchesModule(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	want := "module github.com/" + Owner + "/" + Repo
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == want {
			return
		}
	}
	t.Errorf("go.mod has no line %q", want)
}
