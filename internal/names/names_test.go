package names

import (
	"strings"
	"testing"
)

func TestIntegrationNames(t *testing.T) {
	t.Parallel()
	if MCPServerName != Binary || CommandNamespace != Binary {
		t.Errorf("MCPServerName = %q, CommandNamespace = %q, want %q", MCPServerName, CommandNamespace, Binary)
	}
	if got, want := ToolName("doc_get"), "mcp__ralph-next__doc_get"; got != want {
		t.Errorf("ToolName = %q, want %q", got, want)
	}
	if ClaudeMDBegin != "<!-- ralph-next:begin -->" || ClaudeMDEnd != "<!-- ralph-next:end -->" {
		t.Errorf("markers = %q, %q", ClaudeMDBegin, ClaudeMDEnd)
	}
	for _, m := range []string{ClaudeMDBegin, ClaudeMDEnd} {
		if !strings.Contains(m, CommandNamespace) {
			t.Errorf("marker %q does not contain the namespace %q", m, CommandNamespace)
		}
	}
}
