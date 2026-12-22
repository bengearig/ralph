package ci

import (
	"os"
	"path/filepath"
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

	t.Run("cross-build matrix", func(t *testing.T) {
		t.Parallel()
		matrix := wf.Jobs["cross-build"].Strategy.Matrix
		want := map[string]string{
			"goos":   `${{ fromJSON(github.event_name == 'pull_request' && '["linux"]' || '["linux","darwin","windows"]') }}`,
			"goarch": `${{ fromJSON(github.event_name == 'pull_request' && '["amd64"]' || '["amd64","arm64"]') }}`,
		}
		for key, expr := range want {
			if matrix[key] != expr {
				t.Errorf("matrix %s = %v, want %s", key, matrix[key], expr)
			}
		}
		if len(matrix) != len(want) {
			t.Errorf("matrix = %v, want goos and goarch only", matrix)
		}
	})

	t.Run("test step", func(t *testing.T) {
		t.Parallel()
		const want = `${{ github.event_name == 'pull_request' && '1' || '' }}`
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
