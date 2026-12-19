package cli

import (
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/service"
)

var (
	indexResult   = regexp.MustCompile(`^rechunked (\d+), embedded (\d+), remaining (\d+) \(vector\)\n$`)
	indexProgress = regexp.MustCompile(`(?m)^embedded \d+/\d+$`)
)

func TestIndexCommand(t *testing.T) {
	t.Parallel()
	srv := newEmbedServer(t)
	e := newOllamaEnv(t, srv.URL)
	srv.down.Store(true)
	e.mustRun("doc", "create", "Migrations", "--kind", "note", "--body", "how the sqlite migrations run")
	e.mustRun("doc", "create", "Weather", "--kind", "note", "--body", "rain and sun")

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
