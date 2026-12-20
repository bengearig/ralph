package claudecode

import (
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/names"
)

func TestToolSummary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		input map[string]any
		want  string
	}{
		{"Bash", map[string]any{"command": "go test ./..."}, "Bash go test ./..."},
		{"Edit", map[string]any{"file_path": "/x/a.go"}, "Edit /x/a.go"},
		{"NotebookEdit", map[string]any{"notebook_path": "n.ipynb"}, "NotebookEdit n.ipynb"},
		{"Grep", map[string]any{"pattern": "TODO"}, "Grep TODO"},
		{names.ToolName("task_get"), map[string]any{"id": "T-3"}, names.Binary + " task_get T-3"},
		{names.ToolName("search"), map[string]any{"query": "auth"}, names.Binary + " search auth"},
		{names.ToolName("status"), nil, names.Binary + " status"},
		{"WebFetch", map[string]any{"url": "x"}, "WebFetch"},
		{"Bash", map[string]any{"command": 42}, "Bash"},
	}
	for _, c := range cases {
		if got := toolSummary(c.name, c.input); got != c.want {
			t.Errorf("toolSummary(%s) = %q, want %q", c.name, got, c.want)
		}
	}
	long := toolSummary("Bash", map[string]any{"command": strings.Repeat("x", 500)})
	if n := len([]rune(long)); n != eventTextRunes {
		t.Errorf("long summary has %d runes", n)
	}
}

func TestTailBuffer(t *testing.T) {
	t.Parallel()

	b := &tailBuffer{max: 5}
	_, _ = b.Write([]byte("abc"))
	_, _ = b.Write([]byte("defgh"))
	if b.String() != "defgh" {
		t.Errorf("tail = %q", b.String())
	}
}

func TestParserIgnoresJunk(t *testing.T) {
	t.Parallel()

	p := &streamParser{res: &harness.Result{}}
	for _, line := range []string{"", "{", `{"type":"assistant","message":{"content":"plain string"}}`, `{"type":"unknown"}`} {
		if p.handle([]byte(line)) {
			t.Errorf("line %q stopped the session", line)
		}
	}
}
