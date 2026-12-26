package workflow_test

import (
	"testing"

	"github.com/bengearig/ralph/internal/harness/claudecode"
	"github.com/bengearig/ralph/internal/workflow"
)

func TestShippedCommandsListCurrent(t *testing.T) {
	t.Parallel()
	for _, w := range workflow.List() {
		content, err := workflow.RenderCommand(w.Name)
		if err != nil {
			t.Fatalf("%s: %v", w.Name, err)
		}
		if file := w.Name + ".md"; !claudecode.IsShipped(file, content) {
			t.Errorf("%s: digest %s is not listed; add it to shippedCommands in internal/harness/claudecode/previous.go",
				file, claudecode.CommandDigest(content))
		}
	}
}
