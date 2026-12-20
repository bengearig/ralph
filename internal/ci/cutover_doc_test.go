package ci

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	docScriptPath = regexp.MustCompile(`scripts/[A-Za-z0-9_.-]*[A-Za-z0-9_]`)
	docInlineCode = regexp.MustCompile("`([^`\n]+)`")
)

var cutoverDocHeadings = []string{
	"What changes and what does not",
	"Before you start",
	"Get the new binary",
	"Dry run",
	"Cutover",
	"Make it the daily binary",
	"Rollback",
	"What is not part of the cutover",
}

func TestCutoverDocCommands(t *testing.T) {
	t.Parallel()
	skipCutoverTest(t)
	root := repoRoot(t)
	body, err := os.ReadFile(filepath.Join(root, "docs", "cutover.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)

	var headings []string
	var commands []string
	inFence := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			if cmd, ok := strings.CutPrefix(strings.TrimSpace(line), "ralph "); ok {
				commands = append(commands, cmd)
			}
			continue
		}
		if h, ok := strings.CutPrefix(line, "## "); ok {
			headings = append(headings, h)
		}
		for _, m := range docInlineCode.FindAllStringSubmatch(line, -1) {
			if cmd, ok := strings.CutPrefix(m[1], "ralph "); ok {
				commands = append(commands, cmd)
			}
		}
	}

	if strings.Join(headings, "|") != strings.Join(cutoverDocHeadings, "|") {
		t.Errorf("docs/cutover.md sections = %q, want %q", headings, cutoverDocHeadings)
	}

	scripts := docScriptPath.FindAllString(text, -1)
	for _, want := range []string{"scripts/cutover.sh", "scripts/rollback-cutover.sh"} {
		found := false
		for _, s := range scripts {
			found = found || s == want
		}
		if !found {
			t.Errorf("docs/cutover.md does not name %s", want)
		}
	}
	for _, s := range scripts {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(s))); err != nil {
			t.Errorf("docs/cutover.md names %s, which does not exist", s)
		}
	}

	bin := newBinary(t)
	cache := map[string][]string{}
	subcommands := func(path []string) []string {
		key := strings.Join(path, " ")
		if got, ok := cache[key]; ok {
			return got
		}
		out, _ := exec.CommandContext(context.Background(), bin, append(append([]string{}, path...), "--help")...).CombinedOutput()
		var names []string
		in := false
		for _, line := range strings.Split(string(out), "\n") {
			switch {
			case strings.TrimSpace(line) == "Available Commands:":
				in = true
			case in && strings.HasPrefix(line, "  ") && strings.TrimSpace(line) != "":
				names = append(names, strings.Fields(line)[0])
			case in:
				in = false
			}
		}
		cache[key] = names
		return names
	}
	for _, cmd := range commands {
		var path []string
		for _, word := range strings.Fields(cmd) {
			if strings.HasPrefix(word, "-") || strings.HasPrefix(word, "<") || strings.HasPrefix(word, "\"") {
				break
			}
			subs := subcommands(path)
			if len(subs) == 0 {
				break
			}
			found := false
			for _, s := range subs {
				found = found || s == word
			}
			if !found {
				t.Errorf("docs/cutover.md names `ralph %s`, but %q is not a command of `ralph %s`", cmd, word, strings.Join(path, " "))
				break
			}
			path = append(path, word)
		}
	}
	if len(commands) == 0 {
		t.Error("docs/cutover.md names no ralph command")
	}
}
