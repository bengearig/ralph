package ci

import (
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestCIWorkflowLimitsPullRequestBuilds(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf workflowFile
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}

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

	t.Run("test step", func(t *testing.T) {
		t.Parallel()
		const want = "1"
		for _, s := range wf.Jobs["test"].Steps {
			if s.Name != "Test" {
				continue
			}
			if got := s.Env[nativeOnlyEnv]; got != want {
				t.Errorf("Test step %s = %q, want %q", nativeOnlyEnv, got, want)
			}
			return
		}
		t.Error("no step named Test")
	})
}
