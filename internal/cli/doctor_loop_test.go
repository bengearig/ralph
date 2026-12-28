package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bengearig/ralph/internal/integration"
	"github.com/bengearig/ralph/internal/names"
)

func inProject(e *planEnv, path string) string {
	return filepath.Join(e.rt.WorkDir, filepath.FromSlash(path))
}

func setMCPServer(t *testing.T, e *planEnv, server string) {
	t.Helper()
	writeFile(t, inProject(e, ".mcp.json"), `{"mcpServers":{"ralph":`+server+`}}`)
}

func stdioServer(command string) string {
	return `{"type":"stdio","command":"` + command + `","args":["mcp"]}`
}

func TestDoctorHarnessBinary(t *testing.T) {
	t.Parallel()
	binary := func(path string) string { return "harness:\n  claude_code:\n    binary: " + path + "\n" }
	for name, c := range map[string]struct {
		setup func(*testing.T, *planEnv)
		want  expected
	}{
		"not on PATH": {
			setup: func(t *testing.T, e *planEnv) { setConfig(t, e, binary("no-such-claude")) },
			want: want(doctorFailure, `binary "no-such-claude"`, "not found on PATH",
				"harness.claude_code.binary"),
		},
		"no PATH": {
			setup: func(_ *testing.T, e *planEnv) { e.rt.Environ = append(e.rt.Environ, "PATH=") },
			want:  want(doctorFailure, `binary "claude"`, "not found on PATH"),
		},
		"relative to the project": {
			setup: func(t *testing.T, e *planEnv) {
				writeProgram(t, inProject(e, "tools/claude"))
				setConfig(t, e, binary("tools/claude"))
			},
			want: want(doctorOK, filepath.Join("tools", "claude")),
		},
		"missing relative path": {
			setup: func(t *testing.T, e *planEnv) { setConfig(t, e, binary("tools/claude")) },
			want:  want(doctorFailure, `binary "tools/claude"`),
		},
		"not executable": {
			setup: func(t *testing.T, e *planEnv) {
				writeFile(t, inProject(e, "tools/claude"), "#!/bin/sh\n")
				setConfig(t, e, binary("./tools/claude"))
			},
			want: want(doctorFailure, "permission denied"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _ := doctorProject(t)
			c.setup(t, e)
			doctorExpect(e, map[string]expected{"loop.harness": c.want})
		})
	}
}

func TestDoctorIntegration(t *testing.T) {
	t.Parallel()
	useEarlierHarness()
	receive := filepath.ToSlash(filepath.Join(commandsDir, "receive.md"))
	status := filepath.ToSlash(filepath.Join(commandsDir, "status.md"))
	stale := func(t *testing.T, e *planEnv) { writeFile(t, inProject(e, receive), earlierReceive) }
	customize := func(t *testing.T, e *planEnv) { writeFile(t, inProject(e, status), "mine\n") }
	ignore := func(t *testing.T, e *planEnv, paths string) {
		setConfig(t, e, "init:\n  update: auto\n  ignore: ["+paths+"]\n")
	}
	current := want(doctorOK, "current")
	served := want(doctorOK, `server runs `)
	for name, c := range map[string]struct {
		setup            func(*testing.T, *planEnv)
		integration, mcp expected
	}{
		"stale command file": {
			setup: func(t *testing.T, e *planEnv) {
				ignore(t, e, "")
				stale(t, e)
			},
			integration: want(doctorWarning, "out of date: "+receive, `"ralph init"`),
			mcp:         served,
		},
		"customized file": {
			setup: customize,
			integration: want(doctorWarning, "customized: "+status, `"ralph init --force"`, "init.ignore",
				"resets .ralph/config.yaml"),
			mcp: served,
		},
		"customized file and an ignored configuration": {
			setup: func(t *testing.T, e *planEnv) {
				ignore(t, e, ".ralph/config.yaml")
				customize(t, e)
			},
			integration: want(doctorWarning, "list them in init.ignore"),
			mcp:         served,
		},
		"stale and customized": {
			setup: func(t *testing.T, e *planEnv) {
				stale(t, e)
				customize(t, e)
			},
			integration: want(doctorWarning, "out of date: "+receive+"; customized: "+status),
			mcp:         served,
		},
		"ignored files": {
			setup: func(t *testing.T, e *planEnv) {
				stale(t, e)
				customize(t, e)
				ignore(t, e, receive+", "+status)
			},
			integration: current,
			mcp:         served,
		},
		"no MCP entry": {
			setup:       func(t *testing.T, e *planEnv) { writeFile(t, inProject(e, ".mcp.json"), `{"mcpServers":{}}`) },
			integration: want(doctorWarning, "out of date: .mcp.json"),
			mcp:         want(doctorFailure, `has no "ralph" server`, `"ralph init"`),
		},
		"no .mcp.json": {
			setup:       func(t *testing.T, e *planEnv) { removeFile(t, inProject(e, ".mcp.json")) },
			integration: want(doctorWarning, "out of date: .mcp.json"),
			mcp:         want(doctorFailure, `has no "ralph" server`),
		},
		"no entry in an ignored .mcp.json": {
			setup: func(t *testing.T, e *planEnv) {
				writeFile(t, inProject(e, ".mcp.json"), "")
				ignore(t, e, ".mcp.json")
			},
			integration: current,
			mcp:         want(doctorFailure, `has no "ralph" server`, `add a "ralph" server`),
		},
		"unresolvable command": {
			setup:       func(t *testing.T, e *planEnv) { setMCPServer(t, e, stdioServer("no-such-ralph")) },
			integration: current,
			mcp:         want(doctorFailure, `command "no-such-ralph"`, "not found on PATH", "set the command"),
		},
		"command relative to the project": {
			setup: func(t *testing.T, e *planEnv) {
				writeProgram(t, inProject(e, "tools/ralph"))
				setMCPServer(t, e, stdioServer("./tools/ralph"))
			},
			integration: current,
			mcp:         served,
		},
		"command with a variable": {
			setup: func(t *testing.T, e *planEnv) {
				writeProgram(t, inProject(e, "tools/ralph"))
				e.rt.Environ = append(e.rt.Environ, "TOOLS="+inProject(e, "tools"))
				setMCPServer(t, e, stdioServer("${TOOLS}/ralph"))
			},
			integration: current,
			mcp:         served,
		},
		"command with a default": {
			setup:       func(t *testing.T, e *planEnv) { setMCPServer(t, e, stdioServer("${NO_SUCH_VARIABLE:-ralph}")) },
			integration: current,
			mcp:         served,
		},
		"command with an unset variable": {
			setup:       func(t *testing.T, e *planEnv) { setMCPServer(t, e, stdioServer("${NO_SUCH_VARIABLE}")) },
			integration: current,
			mcp:         want(doctorFailure, `command "${NO_SUCH_VARIABLE}"`),
		},
		"no command": {
			setup:       func(t *testing.T, e *planEnv) { setMCPServer(t, e, `{"type":"stdio"}`) },
			integration: want(doctorWarning, "customized: .mcp.json"),
			mcp:         want(doctorFailure, "names no command"),
		},
		"server that is not an object": {
			setup:       func(t *testing.T, e *planEnv) { setMCPServer(t, e, `"ralph mcp"`) },
			integration: want(doctorWarning, "customized: .mcp.json"),
			mcp:         want(doctorFailure, `cannot parse the "ralph" server`),
		},
		"server over HTTP": {
			setup: func(t *testing.T, e *planEnv) {
				setMCPServer(t, e, `{"type":"http","url":"http://127.0.0.1:1/mcp"}`)
			},
			integration: want(doctorWarning, "customized: .mcp.json"),
			mcp:         want(doctorOK, "reached over http"),
		},
		"invalid .mcp.json": {
			setup:       func(t *testing.T, e *planEnv) { writeFile(t, inProject(e, ".mcp.json"), "{") },
			integration: want(doctorFailure, ".mcp.json is not a JSON object"),
			mcp:         want(doctorSkipped, "needs loop.integration"),
		},
		"invalid ignored .mcp.json": {
			setup: func(t *testing.T, e *planEnv) {
				writeFile(t, inProject(e, ".mcp.json"), "{")
				ignore(t, e, ".mcp.json")
			},
			integration: current,
			mcp:         want(doctorFailure, "cannot parse .mcp.json"),
		},
		"unbalanced CLAUDE.md markers": {
			setup: func(t *testing.T, e *planEnv) {
				writeFile(t, inProject(e, "CLAUDE.md"), names.ClaudeMDBegin+"\n")
			},
			integration: want(doctorFailure, "unbalanced"),
			mcp:         served,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _ := doctorProject(t)
			c.setup(t, e)
			doctorExpect(e, map[string]expected{"loop.integration": c.integration, "loop.mcp": c.mcp})
		})
	}
}

func TestDoctorWithoutIntegration(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		setup            func(*testing.T, *planEnv)
		integration, mcp expected
	}{
		"none": {
			integration: want(doctorWarning, "no integration files are installed", `"ralph init"`),
			mcp:         want(doctorSkipped, "no integration files"),
		},
		"invalid .mcp.json": {
			setup:       func(t *testing.T, e *planEnv) { writeFile(t, inProject(e, ".mcp.json"), "{") },
			integration: want(doctorFailure, "cannot parse .mcp.json"),
			mcp:         want(doctorSkipped, "no integration files"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := doctorEnv(t)
			initRepo(t, e.rt.WorkDir)
			e.mustRun("init", "--no-harness")
			if c.setup != nil {
				c.setup(t, e)
			}
			doctorExpect(e, map[string]expected{
				"loop.integration": c.integration,
				"loop.mcp":         c.mcp,
				"loop.gitignore":   want(doctorOK),
			})
			removeFile(t, inProject(e, integration.GitignoreFile))
			doctorExpect(e, map[string]expected{
				"loop.integration": c.integration,
				"loop.gitignore":   want(doctorWarning, "/.ralph/ralph.db*", "/.ralph/loop.lock", `"ralph init"`),
			})
		})
	}
}

func TestDoctorIgnoreLines(t *testing.T) {
	t.Parallel()
	lines := integration.IgnoreLines(false)
	for name, c := range map[string]struct {
		setup func(*testing.T, *planEnv)
		want  expected
	}{
		"one missing": {
			setup: func(t *testing.T, e *planEnv) {
				writeFile(t, inProject(e, integration.GitignoreFile), lines[0]+"\n"+lines[1]+"\n")
			},
			want: want(doctorWarning, ".gitignore lacks: "+lines[2]),
		},
		"ignored": {
			setup: func(t *testing.T, e *planEnv) {
				removeFile(t, inProject(e, integration.GitignoreFile))
				setConfig(t, e, "init:\n  ignore: [.gitignore]\n")
			},
			want: want(doctorOK, "init.ignore lists .gitignore"),
		},
		"unreadable": {
			setup: func(t *testing.T, e *planEnv) {
				path := inProject(e, integration.GitignoreFile)
				removeFile(t, path)
				if err := os.Mkdir(path, 0o755); err != nil {
					t.Fatal(err)
				}
			},
			want: want(doctorFailure, "is a directory"),
		},
		"connected": {
			setup: func(t *testing.T, e *planEnv) {
				setConfig(t, e, "remote:\n  url: http://127.0.0.1:1\n  project: plan\n")
			},
			want: want(doctorWarning, integration.IgnoreLines(true)[0], "/.ralph/unreported.json"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _ := doctorProject(t)
			c.setup(t, e)
			doctorExpect(e, map[string]expected{
				"loop.integration": want(doctorOK),
				"loop.gitignore":   c.want,
			})
		})
	}
}
