package ci

import (
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const sqliteNoRace = "-gcflags='modernc.org/sqlite/lib=-race=false'"

var ciTestJobs = []string{"test", "test-cli"}

func loadWorkflow(t *testing.T, name string) workflowFile {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", name))
	if err != nil {
		t.Fatal(err)
	}
	var wf workflowFile
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}
	return wf
}

func jobRuns(job workflowJob) []string {
	var runs []string
	for _, s := range job.Steps {
		if s.Run != "" {
			runs = append(runs, s.Run)
		}
	}
	return runs
}

func namedStep(t *testing.T, job workflowJob, name string) workflowStep {
	t.Helper()
	for _, s := range job.Steps {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no step named %s", name)
	return workflowStep{}
}

func TestCIWorkflowLimitsPullRequestBuilds(t *testing.T) {
	t.Parallel()

	wf := loadWorkflow(t, "ci.yml")

	t.Run("trigger", func(t *testing.T) {
		t.Parallel()
		if _, ok := wf.On["pull_request"]; !ok || len(wf.On) != 1 {
			t.Errorf("on = %v, want pull_request only", slices.Sorted(maps.Keys(wf.On)))
		}
	})

	t.Run("cross-build matrix", func(t *testing.T) {
		t.Parallel()
		matrix := wf.Jobs["cross-build"].Strategy.Matrix
		want := map[string]any{
			"goos":   []any{"linux"},
			"goarch": []any{"amd64"},
		}
		for key, values := range want {
			if !reflect.DeepEqual(matrix[key], values) {
				t.Errorf("matrix %s = %v, want %v", key, matrix[key], values)
			}
		}
		if len(matrix) != len(want) {
			t.Errorf("matrix = %v, want goos and goarch only", matrix)
		}
	})

	t.Run("test steps", func(t *testing.T) {
		t.Parallel()
		for _, job := range ciTestJobs {
			s := namedStep(t, wf.Jobs[job], "Test")
			if got := s.Env[nativeOnlyEnv]; got != "1" {
				t.Errorf("%s: Test step %s = %q, want 1", job, nativeOnlyEnv, got)
			}
			if s.Shell != "bash" {
				t.Errorf("%s: Test step shell = %q, want bash, which sets pipefail", job, s.Shell)
			}
			if want := "go test -race " + sqliteNoRace + " -count=1 -json "; !strings.Contains(s.Run, want) {
				t.Errorf("%s: Test step lacks %q", job, want)
			}
		}
	})

	t.Run("checks outside the tests", func(t *testing.T) {
		t.Parallel()
		runs := jobRuns(wf.Jobs["test"])
		for _, want := range []string{"go vet ./...", "scripts/check-test-conventions.sh"} {
			if !slices.Contains(runs, want) {
				t.Errorf("test job does not run %q", want)
			}
		}
		for _, run := range jobRuns(wf.Jobs["test-cli"]) {
			for _, bad := range []string{"go vet", "check-test-conventions.sh"} {
				if strings.Contains(run, bad) {
					t.Errorf("test-cli job runs %s", bad)
				}
			}
		}
		for _, job := range ciTestJobs {
			for _, run := range jobRuns(wf.Jobs[job]) {
				if strings.Contains(run, "go build") {
					t.Errorf("%s job runs go build: %q", job, run)
				}
			}
		}
	})
}

func TestWorkflowsDoNotRaceSQLite(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"ci.yml", "cache.yml", "release.yml"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			found := false
			for job, j := range loadWorkflow(t, name).Jobs {
				for _, run := range jobRuns(j) {
					for _, line := range strings.Split(run, "\n") {
						if !strings.Contains(line, "go test") {
							continue
						}
						found = true
						if !strings.Contains(line, "-race "+sqliteNoRace+" ") {
							t.Errorf("job %s: %q lacks -race %s", job, line, sqliteNoRace)
						}
					}
				}
			}
			if !found {
				t.Error("no go test command")
			}
		})
	}
}
