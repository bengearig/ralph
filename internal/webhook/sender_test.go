package webhook

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/event"
)

var testEvent = event.Event{
	ID: 5, ProjectID: 1, Type: event.TaskCreated, Version: 1, Kind: "task", ResourceID: 9,
	Payload: json.RawMessage(`{"x":1}`), CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
}

func testSender() *Sender {
	s := NewSender()
	s.Now = func() time.Time { return time.Unix(1700000000, 0).UTC() }
	return s
}

func send(s *Sender, url string) Result {
	return s.Send(context.Background(), Subscription{Name: "alerts", URL: url}, "s3cret", testEvent, "5.1")
}

func TestSignKnownVector(t *testing.T) {
	t.Parallel()
	got := Sign([]byte("s3cret"), "1700000000", []byte(`{"a":1}`))
	want := "sha256=1698a50bc74d1ff1db85c4e0a5297c2ad9fdba245d5737cdb789e4cc6e098940"
	if got != want {
		t.Errorf("Sign = %q, want %q", got, want)
	}
}

func TestDeliveryID(t *testing.T) {
	t.Parallel()
	if got := DeliveryID(42, 7); got != "42.7" {
		t.Errorf("DeliveryID = %q, want 42.7", got)
	}
}

func TestSendPostsSignedEvent(t *testing.T) {
	t.Parallel()
	var method string
	var header http.Header
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, header = r.Method, r.Header.Clone()
		body, _ = io.ReadAll(r.Body)
	}))
	defer srv.Close()

	res := send(testSender(), srv.URL)
	if res.Status != 200 || res.Err != nil {
		t.Fatalf("Send = %+v, want 200 and nil", res)
	}
	want, _ := json.Marshal(testEvent)
	if method != http.MethodPost || string(body) != string(want) {
		t.Errorf("method %q body %q, want POST %q", method, body, want)
	}
	for k, v := range map[string]string{
		"Content-Type":      "application/json",
		"User-Agent":        "ralph-webhook",
		"X-Ralph-Event":     "task.created",
		"X-Ralph-Delivery":  "5.1",
		"X-Ralph-Timestamp": "1700000000",
	} {
		if got := header.Get(k); got != v {
			t.Errorf("header %s = %q, want %q", k, got, v)
		}
	}
	if got, want := header.Get("X-Ralph-Signature"), Sign([]byte("s3cret"), header.Get("X-Ralph-Timestamp"), body); got != want {
		t.Errorf("signature = %q, want %q", got, want)
	}
}

func TestSendAccepts2xx(t *testing.T) {
	t.Parallel()
	for _, code := range []int{200, 202, 204} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) }))
		res := send(testSender(), srv.URL)
		srv.Close()
		if res.Status != code || res.Err != nil {
			t.Errorf("status %d: Send = %+v", code, res)
		}
	}
}

func TestSendFailsOnNon2xx(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 600)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(500)
		_, _ = io.WriteString(w, long)
	}))
	defer srv.Close()

	res := send(testSender(), srv.URL)
	if res.Status != 500 || res.Err == nil {
		t.Fatalf("Send = %+v", res)
	}
	msg := res.Err.Error()
	if !strings.Contains(msg, "HTTP 500") || !strings.HasSuffix(msg, ": "+long[:512]) {
		t.Errorf("Err = %q", msg)
	}
	res = send(testSender(), srv.URL+"/missing")
	if res.Status != 404 || res.Err == nil || strings.HasSuffix(res.Err.Error(), ":") || res.Err.Error() != "webhook alerts: HTTP 404" {
		t.Errorf("Send = %+v", res)
	}
}

func TestSendDoesNotFollowRedirects(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer second.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, second.URL, http.StatusMovedPermanently)
	}))
	defer first.Close()

	res := send(testSender(), first.URL)
	if res.Err == nil || !strings.Contains(res.Err.Error(), "HTTP 301") {
		t.Errorf("Send = %+v", res)
	}
	if hits.Load() != 0 {
		t.Error("redirect target was called")
	}
}

func slowServer() (*httptest.Server, chan struct{}) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	return srv, release
}

func TestSendTimesOut(t *testing.T) {
	t.Parallel()
	srv, release := slowServer()
	defer srv.Close()
	defer close(release)
	s := testSender()
	s.Timeout = 50 * time.Millisecond

	res := send(s, srv.URL)
	if res.Status != 0 || res.Err == nil {
		t.Errorf("Send = %+v", res)
	}
}

func TestSendNetworkError(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()

	res := send(testSender(), url)
	if res.Status != 0 || res.Err == nil || !strings.Contains(res.Err.Error(), "webhook alerts") {
		t.Errorf("Send = %+v", res)
	}
}

func TestSendRefusesEmptySecret(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer srv.Close()

	res := testSender().Send(context.Background(), Subscription{Name: "alerts", URL: srv.URL}, "", testEvent, "5.1")
	if res.Err == nil || !strings.Contains(res.Err.Error(), "secret is empty") || hits.Load() != 0 {
		t.Errorf("Send = %+v, hits %d", res, hits.Load())
	}
}

func TestErrorsHideURLSecrets(t *testing.T) {
	t.Parallel()
	check := func(name string, res Result) {
		t.Helper()
		if res.Err == nil {
			t.Errorf("%s: no error", name)
			return
		}
		if msg := res.Err.Error(); strings.Contains(msg, "pass") || strings.Contains(msg, "abc") {
			t.Errorf("%s: Err leaks the URL: %q", name, msg)
		}
	}
	withSecrets := func(raw string) string {
		return strings.Replace(raw, "http://", "http://user:pass@", 1) + "/hook?token=abc"
	}

	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	check("500", send(testSender(), withSecrets(fail.URL)))
	fail.Close()
	check("network", send(testSender(), withSecrets(fail.URL)))

	srv, release := slowServer()
	defer srv.Close()
	defer close(release)
	s := testSender()
	s.Timeout = 50 * time.Millisecond
	check("timeout", send(s, withSecrets(srv.URL)))
	check("bad url", send(testSender(), "http://user:pass@host:bad/hook?token=abc"))
}

func TestResponseBodyIsLimited(t *testing.T) {
	t.Parallel()
	var written atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		chunk := []byte(strings.Repeat("y", 1024))
		for range 4096 {
			n, err := w.Write(chunk)
			written.Add(int64(n))
			if err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	s := testSender()
	s.MaxResponse = 2048

	res := send(s, srv.URL)
	if res.Err == nil || res.Status != 500 {
		t.Fatalf("Send = %+v", res)
	}
	if got := written.Load(); got >= 4096*1024 {
		t.Errorf("receiver wrote %d bytes, want the read bounded", got)
	}
}

func TestSendRedactsAnEchoedSecret(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		// The second one straddles the limit of the error body.
		_, _ = io.WriteString(w, "s3cret"+strings.Repeat("x", errorBodyLimit-len("[redacted]")-3)+"s3cret")
	}))
	t.Cleanup(srv.Close)
	res := send(testSender(), srv.URL)
	if res.Err == nil || !strings.Contains(res.Err.Error(), "[redacted]") || strings.Contains(res.Err.Error(), "s3c") {
		t.Errorf("error = %v", res.Err)
	}
}

func TestSendRedactsAnEchoedURL(t *testing.T) {
	t.Parallel()
	const path, decoded = "/services/T0%20x/k3y-9f", "/services/T0 x/k3y-9f"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		user, password, _ := r.BasicAuth()
		_, _ = io.WriteString(w, strings.Join([]string{
			"no route", r.RequestURI, r.URL.EscapedPath(), r.URL.Path, r.URL.RawQuery, r.URL.Query().Get("token"),
			r.Header.Get("Authorization"), user, password,
		}, " | "))
	}))
	t.Cleanup(srv.Close)

	for name, c := range map[string]struct {
		userInfo, query string
		hidden          []string
	}{
		"password":      {"bob:pw-77@", "?token=q%2Bv", []string{"pw-77", "token=q"}},
		"token as user": {"tok-55@", "", []string{"tok-55"}},
	} {
		res := send(testSender(), strings.Replace(srv.URL, "http://", "http://"+c.userInfo, 1)+path+c.query)
		if res.Err == nil || res.Status != 404 {
			t.Fatalf("%s: Send = %+v", name, res)
		}
		msg := res.Err.Error()
		if !strings.Contains(msg, "no route | [redacted]") {
			t.Errorf("%s: Err = %q", name, msg)
		}
		basic := base64.StdEncoding.EncodeToString([]byte(strings.TrimSuffix(c.userInfo, "@")))
		if c.userInfo == "tok-55@" {
			basic = base64.StdEncoding.EncodeToString([]byte("tok-55:"))
		}
		for _, h := range append(c.hidden, path, decoded, "k3y-9f", basic) {
			if strings.Contains(msg, h) {
				t.Errorf("%s: Err repeats %q: %q", name, h, msg)
			}
		}
	}
}

func TestSendKeepsABareSlashInTheError(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "see /docs")
	}))
	t.Cleanup(srv.Close)
	for _, suffix := range []string{"", "/"} {
		if res := send(testSender(), srv.URL+suffix); res.Err == nil || res.Err.Error() != "webhook alerts: HTTP 404: see /docs" {
			t.Errorf("%q: error = %v", suffix, res.Err)
		}
	}
}

// Redacting shrinks the body, which would bring a part cut off by the read
// limit within the error.
func TestSendDropsAPartCutOffByTheReadLimit(t *testing.T) {
	t.Parallel()
	const path = "/services/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, strings.Repeat(r.URL.Path, 3))
	}))
	t.Cleanup(srv.Close)
	s := testSender()
	s.MaxResponse = int64(2*len(path) + 30)

	res := send(s, srv.URL+path)
	if res.Err == nil || res.Err.Error() != "webhook alerts: HTTP 404: [redacted][redacted]" {
		t.Errorf("error = %v", res.Err)
	}
}

func TestSendRedactsATransportError(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// net/http quotes a Location it cannot parse.
		w.Header().Set("Location", "http://[bad"+r.URL.Path)
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(srv.Close)

	res := send(testSender(), srv.URL+"/services/k3y-9f")
	if res.Err == nil || !strings.Contains(res.Err.Error(), "[redacted]") || strings.Contains(res.Err.Error(), "k3y") {
		t.Errorf("error = %v", res.Err)
	}
}
