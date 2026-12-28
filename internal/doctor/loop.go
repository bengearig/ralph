package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/integration"
	"github.com/bengearig/ralph/internal/names"
)

const (
	checkLoopHarness     = "loop.harness"
	checkLoopIntegration = "loop.integration"
	checkLoopMCP         = "loop.mcp"
	checkLoopGitignore   = "loop.gitignore"
)

// The file the headless run reads ralph's MCP server from.
const mcpFile = ".mcp.json"

// A reference Claude Code expands in mcpFile: ${NAME} or ${NAME:-default}.
var variableReference = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(:-[^}]*)?\}`)

// readiness is what the loop checks read and share.
type readiness struct {
	dir       string
	cfg       *config.Config
	lookupEnv func(string) (string, bool)

	installed  bool
	unreadable bool
}

func (r *readiness) harness(context.Context) Finding {
	h, step, err := harness.ForStep(r.cfg, config.StepLoop)
	if err != nil {
		return failure(err.Error(), "set steps.loop.harness or harness.default to one of: "+strings.Join(config.Harnesses(), ", "))
	}
	binary := h.Command(harness.Request{})[0]
	found, err := r.find(binary)
	if err != nil {
		return failure(fmt.Sprintf("cannot run the %s binary %q: %v", step.Harness, binary, err),
			fmt.Sprintf("install it and put it on PATH, or set harness.%s.binary to its path", step.Harness))
	}
	return ok(fmt.Sprintf("%s binary %s", step.Harness, found))
}

// find resolves command as starting it from the project directory does, with
// the PATH of the runtime.
func (r *readiness) find(command string) (string, error) {
	if filepath.Base(command) != command {
		if !filepath.IsAbs(command) {
			command = filepath.Join(r.dir, command)
		}
		return exec.LookPath(command)
	}
	path, set := r.lookupEnv("PATH")
	if !set && runtime.GOOS == "windows" {
		path, _ = r.lookupEnv("Path")
	}
	for _, entry := range filepath.SplitList(path) {
		// os/exec refuses to run what a relative entry finds.
		if !filepath.IsAbs(entry) {
			continue
		}
		if found, err := exec.LookPath(filepath.Join(entry, command)); err == nil {
			return found, nil
		}
	}
	return "", errors.New("not found on PATH")
}

func (r *readiness) integrationFiles(ctx context.Context) Finding {
	// loop.gitignore reports the ignore file.
	cfg := *r.cfg
	cfg.Init.Ignore = append(slices.Clone(cfg.Init.Ignore), integration.GitignoreFile)
	res, err := integration.Check(ctx, r.dir, &cfg)
	// Only an installed integration is read far enough to fail.
	r.installed = err != nil || res.Installed
	initialise := fmt.Sprintf("run %q", names.Binary+" init")
	unparsed := func(err error) Finding {
		r.unreadable = true
		return failure(err.Error(), fmt.Sprintf("fix what the message names, then run %q", names.Binary+" init"))
	}
	if err != nil {
		return unparsed(err)
	}
	if !res.Installed {
		if !slices.Contains(r.cfg.Init.Ignore, mcpFile) {
			if _, _, err := r.mcpEntry(); err != nil {
				return unparsed(err)
			}
		}
		return warning("no integration files are installed", initialise)
	}

	var messages, fixes []string
	if len(res.Stale) > 0 {
		messages = append(messages, "out of date: "+changedPaths(res.Stale))
		fixes = append(fixes, initialise+" to bring the files up to date")
	}
	if len(res.Customized) > 0 {
		messages = append(messages, "customized: "+changedPaths(res.Customized))
		fix := fmt.Sprintf("run %q to replace the customized files, or list them in init.ignore", names.Binary+" init --force")
		configFile := filepath.ToSlash(config.ProjectPath(""))
		if r.cfg.Remote.URL == "" && !slices.Contains(r.cfg.Init.Ignore, configFile) {
			fix += fmt.Sprintf(" (--force also resets %s unless init.ignore lists it)", configFile)
		}
		fixes = append(fixes, fix)
	}
	if len(messages) > 0 {
		return warning(strings.Join(messages, "; "), strings.Join(fixes, "; "))
	}
	return ok("integration files are current")
}

func changedPaths(changes []harness.Change) string {
	paths := make([]string, len(changes))
	for i, c := range changes {
		paths[i] = c.Path
	}
	return strings.Join(paths, ", ")
}

// mcpEntry returns ralph's server in mcpFile; a missing or blank file has none.
func (r *readiness) mcpEntry() (entry json.RawMessage, found bool, err error) {
	data, err := os.ReadFile(filepath.Join(r.dir, mcpFile))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, false, nil
	case err != nil:
		return nil, false, err
	case len(strings.TrimSpace(string(data))) == 0:
		return nil, false, nil
	}
	var file struct {
		Servers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, false, fmt.Errorf("cannot parse %s: %w", mcpFile, err)
	}
	entry, found = file.Servers[names.MCPServerName]
	return entry, found, nil
}

func (r *readiness) mcp(context.Context) Finding {
	if !r.installed {
		return skipped("no integration files are installed")
	}
	entry, found, err := r.mcpEntry()
	switch {
	case err != nil && r.unreadable:
		return needs(checkLoopIntegration)
	case err != nil:
		return failure(err.Error(), "fix "+mcpFile)
	case !found:
		fix := fmt.Sprintf("run %q", names.Binary+" init")
		if slices.Contains(r.cfg.Init.Ignore, mcpFile) {
			fix = fmt.Sprintf("add a %q server to %s, which init.ignore keeps init from writing", names.MCPServerName, mcpFile)
		}
		return failure(fmt.Sprintf("%s has no %q server", mcpFile, names.MCPServerName), fix)
	}

	edit := fmt.Sprintf("set the command of the %q server in %s to one that runs", names.MCPServerName, mcpFile)
	var server struct {
		Type    string `json:"type"`
		Command string `json:"command"`
	}
	if err := json.Unmarshal(entry, &server); err != nil {
		return failure(fmt.Sprintf("cannot parse the %q server in %s: %v", names.MCPServerName, mcpFile, err), edit)
	}
	switch server.Type {
	case "http", "sse", "ws":
		return ok(fmt.Sprintf("the %q server is reached over %s", names.MCPServerName, server.Type))
	}
	if server.Command == "" {
		return failure(fmt.Sprintf("the %q server in %s names no command", names.MCPServerName, mcpFile), edit)
	}
	command := variableReference.ReplaceAllStringFunc(server.Command, func(reference string) string {
		m := variableReference.FindStringSubmatch(reference)
		if value, set := r.lookupEnv(m[1]); set {
			return value
		}
		if m[2] != "" {
			return strings.TrimPrefix(m[2], ":-")
		}
		return reference
	})
	path, err := r.find(command)
	if err != nil {
		return failure(fmt.Sprintf("cannot run the command %q of the %q server: %v", server.Command, names.MCPServerName, err),
			fmt.Sprintf("install it and put it on PATH, or %s", edit))
	}
	return ok(fmt.Sprintf("the %q server runs %s", names.MCPServerName, path))
}

func (r *readiness) gitignore(context.Context) Finding {
	if slices.Contains(r.cfg.Init.Ignore, integration.GitignoreFile) {
		return ok("init.ignore lists " + integration.GitignoreFile)
	}
	path := filepath.Join(r.dir, integration.GitignoreFile)
	var missing []string
	for _, line := range integration.IgnoreLines(r.cfg.Remote.URL != "") {
		action, err := integration.AppendIgnore(path, true, line)
		if err != nil {
			return failure(err.Error(), "make "+integration.GitignoreFile+" a readable file")
		}
		if action != harness.Unchanged {
			missing = append(missing, line)
		}
	}
	if len(missing) > 0 {
		return warning(fmt.Sprintf("%s lacks: %s", integration.GitignoreFile, strings.Join(missing, ", ")),
			fmt.Sprintf("run %q", names.Binary+" init"))
	}
	return ok(integration.GitignoreFile + " has ralph's lines")
}
