package ci

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

func cacheSteps(job workflowJob, action string) []workflowStep {
	var steps []workflowStep
	for _, s := range job.Steps {
		if s.Uses == "actions/cache/"+action+"@v4" {
			steps = append(steps, s)
		}
	}
	return steps
}

func checkSetupGo(t *testing.T, job workflowJob) {
	t.Helper()
	for _, s := range job.Steps {
		if strings.HasPrefix(s.Uses, "actions/setup-go@") {
			if s.ID != "go" || s.With["cache"] != "false" {
				t.Errorf("setup-go id = %q, cache = %q, want go and false", s.ID, s.With["cache"])
			}
			return
		}
	}
	t.Error("no setup-go step")
}

func TestCacheWorkflow(t *testing.T) {
	t.Parallel()

	wf := loadWorkflow(t, "cache.yml")
	ci := loadWorkflow(t, "ci.yml")

	t.Run("trigger", func(t *testing.T) {
		t.Parallel()
		push, ok := wf.On["push"]
		if !ok || len(wf.On) != 1 {
			t.Fatalf("on = %v, want push only", slices.Sorted(maps.Keys(wf.On)))
		}
		var p map[string][]string
		if err := push.Decode(&p); err != nil {
			t.Fatal(err)
		}
		if len(p) != 1 || !slices.Equal(p["branches"], []string{"main"}) {
			t.Errorf("push = %v, want branches: [main] only", p)
		}
	})

	t.Run("permissions and concurrency", func(t *testing.T) {
		t.Parallel()
		if len(wf.Permissions) != 1 || wf.Permissions["contents"] != "read" {
			t.Errorf("permissions = %v, want contents: read only", wf.Permissions)
		}
		if wf.Concurrency.Group != "cache-${{ github.ref }}" || !wf.Concurrency.CancelInProgress {
			t.Errorf("concurrency = %+v, want group cache-<ref> with cancelling", wf.Concurrency)
		}
		for name, job := range wf.Jobs {
			if len(job.Permissions) != 0 {
				t.Errorf("%s permissions = %v, want none beyond the top level", name, job.Permissions)
			}
		}
	})

	t.Run("builds without running tests", func(t *testing.T) {
		t.Parallel()
		want := map[string][]string{
			"tests": {
				"go vet ./...",
				"go build ./cmd/ralph",
				"go test -race " + sqliteNoRace + " -exec true ./...",
			},
			"lint":        {"scripts/lint.sh"},
			"cross-build": {"go build -o /dev/null ./cmd/ralph"},
		}
		if len(wf.Jobs) != len(want) {
			t.Errorf("jobs = %v, want %v", slices.Sorted(maps.Keys(wf.Jobs)), slices.Sorted(maps.Keys(want)))
		}
		for name, runs := range want {
			if got := jobRuns(wf.Jobs[name]); !slices.Equal(got, runs) {
				t.Errorf("%s runs = %q, want %q", name, got, runs)
			}
		}
		env := map[string]string{"CGO_ENABLED": "0", "GOOS": "linux", "GOARCH": "amd64"}
		for _, s := range wf.Jobs["cross-build"].Steps {
			if s.Run != "" && !maps.Equal(s.Env, env) {
				t.Errorf("cross-build env = %v, want %v", s.Env, env)
			}
		}
	})

	kinds := []struct {
		kind   string
		ciJobs []string
		paths  []string
	}{
		{"tests", ciTestJobs, []string{"~/.cache/go-build", "~/go/pkg/mod"}},
		{"lint", []string{"lint"}, []string{"~/.cache/go-build", "~/go/pkg/mod", "~/.cache/golangci-lint"}},
		{"cross-build", []string{"cross-build"}, []string{"~/.cache/go-build", "~/go/pkg/mod"}},
	}
	for _, k := range kinds {
		t.Run(k.kind+" cache", func(t *testing.T) {
			t.Parallel()
			prefix := k.kind + "-${{ runner.os }}-${{ runner.arch }}-go${{ steps.go.outputs.go-version }}-"
			key := prefix + "${{ hashFiles('go.sum') }}-${{ github.sha }}"
			restoreKeys := []string{prefix + "${{ hashFiles('go.sum') }}-", prefix}

			check := func(where string, job workflowJob) {
				checkSetupGo(t, job)
				steps := cacheSteps(job, "restore")
				if len(steps) != 1 {
					t.Errorf("%s: %d restore steps, want 1", where, len(steps))
					return
				}
				with := steps[0].With
				if with["key"] != key {
					t.Errorf("%s: key = %q, want %q", where, with["key"], key)
				}
				if got := strings.Split(strings.TrimSpace(with["restore-keys"]), "\n"); !slices.Equal(got, restoreKeys) {
					t.Errorf("%s: restore-keys = %q, want %q", where, with["restore-keys"], restoreKeys)
				}
				if got := strings.Fields(with["path"]); !slices.Equal(got, k.paths) {
					t.Errorf("%s: path = %q, want %q", where, got, k.paths)
				}
			}

			job := wf.Jobs[k.kind]
			check("cache.yml", job)
			saves := cacheSteps(job, "save")
			if len(saves) != 1 {
				t.Fatalf("cache.yml: %d save steps, want 1", len(saves))
			}
			if got := saves[0].With["key"]; got != key {
				t.Errorf("save key = %q, want %q", got, key)
			}
			if got := strings.Fields(saves[0].With["path"]); !slices.Equal(got, k.paths) {
				t.Errorf("save path = %q, want %q", got, k.paths)
			}
			if last := job.Steps[len(job.Steps)-1]; last.Uses != saves[0].Uses {
				t.Errorf("last step = %+v, want the save after the build", last)
			}

			for _, name := range k.ciJobs {
				check("ci.yml "+name, ci.Jobs[name])
				for _, s := range ci.Jobs[name].Steps {
					if strings.HasPrefix(s.Uses, "actions/cache") && s.Uses != "actions/cache/restore@v4" {
						t.Errorf("ci.yml %s uses %s, want restore only", name, s.Uses)
					}
				}
			}
		})
	}
}
