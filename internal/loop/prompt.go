package loop

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/service"
)

const promptKey = "loop.prompt_template"

//go:embed prompt.md
var defaultPrompt string

// PromptData is the data available to the iteration prompt template.
type PromptData struct {
	Project, Server string
	Initiative      Ref
	Milestone       Ref
	// OneOff marks a task run on its own; both refs are then the task's.
	OneOff         bool
	Branch         string
	Iteration      int
	MaxIterations  int
	StallThreshold int
	CommitPerTask  bool
	Task           service.TaskView
}

// RenderPrompt renders the iteration prompt from loop.prompt_template, or from
// the built-in template when it is not set. A relative template path is
// relative to projectDir.
func RenderPrompt(cfg *config.Config, projectDir string, data PromptData) (string, error) {
	tmpl, source := defaultPrompt, "built-in prompt template"
	if path := cfg.Loop.PromptTemplate; path != "" {
		if !filepath.IsAbs(path) {
			path = filepath.Join(projectDir, path)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("%s %q: %w", promptKey, path, err)
		}
		tmpl, source = string(b), fmt.Sprintf("%s %q", promptKey, path)
	}
	t, err := template.New("prompt").Option("missingkey=error").Parse(tmpl)
	if err != nil {
		return "", fmt.Errorf("%s: %w", source, err)
	}
	var b strings.Builder
	if err := t.Execute(&b, data); err != nil {
		return "", fmt.Errorf("%s: %w", source, err)
	}
	return b.String(), nil
}
