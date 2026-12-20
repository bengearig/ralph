package names

import (
	"strings"
	"testing"
)

func TestIntegrationNames(t *testing.T) {
	t.Parallel()
	if Binary != "ralph" || ProjectDir != ".ralph" || GlobalDir != "ralph" {
		t.Errorf("Binary = %q, ProjectDir = %q, GlobalDir = %q", Binary, ProjectDir, GlobalDir)
	}
	if got, want := ToolName("status"), "mcp__ralph__status"; got != want {
		t.Errorf("ToolName = %q, want %q", got, want)
	}
	if MCPServerName != Binary || CommandNamespace != Binary {
		t.Errorf("MCPServerName = %q, CommandNamespace = %q, want %q", MCPServerName, CommandNamespace, Binary)
	}
	if got, want := ToolName("doc_get"), "mcp__ralph__doc_get"; got != want {
		t.Errorf("ToolName = %q, want %q", got, want)
	}
	if ClaudeMDBegin != "<!-- ralph:begin -->" || ClaudeMDEnd != "<!-- ralph:end -->" {
		t.Errorf("markers = %q, %q", ClaudeMDBegin, ClaudeMDEnd)
	}
	for _, m := range []string{ClaudeMDBegin, ClaudeMDEnd} {
		if !strings.Contains(m, CommandNamespace) {
			t.Errorf("marker %q does not contain the namespace %q", m, CommandNamespace)
		}
	}
}
