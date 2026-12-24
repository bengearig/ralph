package ci

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/store/postgres/postgrestest"
)

// runsTests reports whether a script runs tests rather than only compiling them.
func runsTests(script string) bool {
	for _, line := range strings.Split(script, "\n") {
		if strings.Contains(line, "slowest-tests.sh") ||
			strings.Contains(line, "go test") && !strings.Contains(line, "-exec true") {
			return true
		}
	}
	return false
}

func TestEveryTestJobHasPostgres(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob(filepath.Join("..", "..", ".github", "workflows", "*.y*ml"))
	if err != nil {
		t.Fatal(err)
	}
	var tested []string
	for _, file := range files {
		name := filepath.Base(file)
		for jobName, job := range loadWorkflow(t, name).Jobs {
			var steps []workflowStep
			for _, s := range job.Steps {
				if runsTests(s.Run) {
					steps = append(steps, s)
				}
			}
			if len(steps) == 0 {
				continue
			}
			where := name + " " + jobName
			tested = append(tested, where)

			svc := job.Services["postgres"]
			if svc.Image != "pgvector/pgvector:pg16" {
				t.Errorf("%s: postgres service image = %q, want pgvector/pgvector:pg16", where, svc.Image)
			}
			if !strings.Contains(svc.Options, `--health-cmd "pg_isready `) {
				t.Errorf("%s: postgres service options %q lack the health check", where, svc.Options)
			}
			if !slices.Equal(svc.Ports, []string{"5432:5432"}) {
				t.Errorf("%s: postgres service ports = %q, want 5432:5432", where, svc.Ports)
			}
			url := "postgres://postgres:" + svc.Env["POSTGRES_PASSWORD"] + "@127.0.0.1:5432/postgres?sslmode=disable"
			for _, s := range steps {
				env := map[string]string{}
				maps.Copy(env, job.Env)
				maps.Copy(env, s.Env)
				if got := env[postgrestest.URLVar]; got != url {
					t.Errorf("%s: %s = %q, want %q", where, postgrestest.URLVar, got, url)
				}
				if got := env[postgrestest.RequireVar]; got != "1" {
					t.Errorf("%s: %s = %q, want 1", where, postgrestest.RequireVar, got)
				}
			}
		}
	}
	for _, want := range []string{"ci.yml test", "ci.yml test-cli", "release.yml check"} {
		if !slices.Contains(tested, want) {
			t.Errorf("%s was not found to run tests; found %q", want, tested)
		}
	}
}

func TestRunsTests(t *testing.T) {
	t.Parallel()
	for script, want := range map[string]bool{
		"go test ./...":                  true,
		"set -e\ngo test ./internal/cli": true,
		"scripts/slowest-tests.sh":       true,
		"go test -race -exec true ./...": false,
		"go vet ./...":                   false,
	} {
		if got := runsTests(script); got != want {
			t.Errorf("runsTests(%q) = %v, want %v", script, got, want)
		}
	}
}
