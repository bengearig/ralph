package cli

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/service"
)

var (
	indexResult   = regexp.MustCompile(`^rechunked (\d+), embedded (\d+), remaining (\d+) \(vector\)\n$`)
	indexProgress = regexp.MustCompile(`(?m)^\[\d+/\d+\]$`)
)

func (e *planEnv) inboxLen() int {
	e.t.Helper()
	ctx := context.Background()
	a, err := openApp(ctx, e.rt, globalFlags(e.t, e.rt))
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	n, err := a.local.st.CountIndexQueue(ctx, a.local.project.Project.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestIndexCommand(t *testing.T) {
	t.Parallel()
	srv := newEmbedServer(t)
	e := newOllamaEnv(t, srv.URL)
	srv.down.Store(true)
	e.mustRun("doc", "create", "Migrations", "--kind", "note", "--body", "how the sqlite migrations run")
	e.mustRun("doc", "create", "Weather", "--kind", "note", "--body", "rain and sun")

	if got := e.inboxLen(); got != 2 {
		t.Errorf("inbox before index = %d, want the 2 written owners", got)
	}
	if _, err := e.run("index"); !errors.Is(err, embed.ErrUnavailable) {
		t.Errorf("down: err = %v, want ErrUnavailable", err)
	}
	if got := e.out.String(); !strings.HasPrefix(got, "rechunked 0, embedded 0, remaining ") {
		t.Errorf("down: output = %q, want the partial counts", got)
	}

	srv.down.Store(false)
	out := e.mustRun("index")
	m := indexResult.FindStringSubmatch(out)
	if m == nil || m[1] != "0" || m[2] == "0" || m[3] != "0" {
		t.Fatalf("output = %q, want embedded chunks and none remaining", out)
	}
	if !indexProgress.MatchString(e.stderr()) {
		t.Errorf("stderr = %q, want progress lines", e.stderr())
	}
	if got := e.inboxLen(); got != 0 {
		t.Errorf("inbox after index = %d, want empty", got)
	}

	out = e.mustRun("index")
	if m := indexResult.FindStringSubmatch(out); m == nil || m[2] != "0" {
		t.Errorf("second run output = %q, want embedded 0", out)
	}

	out = e.mustRun("index", "--rebuild")
	if m := indexResult.FindStringSubmatch(out); m == nil || m[1] == "0" {
		t.Errorf("rebuild output = %q, want a non-zero rechunked count", out)
	}

	var rep service.IndexReport
	e.mustJSON(&rep, "index")
	if rep.Mode != "vector" || rep.Embedded != 0 || rep.Remaining != 0 {
		t.Errorf("report = %+v", rep)
	}
	e.mustJSON(&rep, "index", "--rebuild")
	if rep.Rechunked == 0 {
		t.Errorf("rebuild report = %+v, want rechunked", rep)
	}
}

// seedNotes creates n notes through the service in one store session, so the
// project holds them without a command per note.
func (e *planEnv) seedNotes(n int) {
	e.t.Helper()
	ctx := context.Background()
	a, err := openApp(ctx, e.rt, globalFlags(e.t, e.rt))
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	for i := range n {
		if _, err := a.local.svc.CreateDocument(ctx, service.DocumentInput{
			Kind: domain.DocNote, Title: fmt.Sprintf("Note %d", i), Body: fmt.Sprintf("body %d", i),
		}); err != nil {
			e.t.Fatal(err)
		}
	}
}

func TestIndexProgress(t *testing.T) {
	t.Parallel()
	srv := newEmbedServer(t)
	e := newOllamaEnv(t, srv.URL)
	srv.down.Store(true)
	e.seedNotes(70)
	srv.down.Store(false)

	out := e.mustRun("index")
	if want := "embedding chunks: 70 items\n[32/70]\n[64/70]\n[70/70]\n"; e.stderr() != want {
		t.Errorf("stderr = %q, want %q", e.stderr(), want)
	}
	if !indexResult.MatchString(out) || strings.Contains(out, "[") {
		t.Errorf("stdout = %q, want only the report", out)
	}

	e.mustRun("index")
	if e.stderr() != "" {
		t.Errorf("nothing stale: stderr = %q", e.stderr())
	}

	srv.down.Store(true)
	e.mustRun("doc", "create", "Late", "--kind", "note", "--body", "late")
	srv.down.Store(false)
	e.mustRun("index", "--no-progress")
	if e.stderr() != "" {
		t.Errorf("--no-progress stderr = %q", e.stderr())
	}

	srv.down.Store(true)
	e.mustRun("doc", "create", "Later", "--kind", "note", "--body", "later")
	srv.down.Store(false)
	e.mustRun("index", "--json")
	if e.stderr() != "" {
		t.Errorf("--json stderr = %q", e.stderr())
	}
}
