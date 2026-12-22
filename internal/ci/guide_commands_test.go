package ci

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/names"
)

var (
	builtBinary     string
	builtBinaryDir  string
	builtBinaryErr  error
	buildBinaryOnce sync.Once
)

func TestMain(m *testing.M) {
	code := m.Run()
	if builtBinaryDir != "" {
		_ = os.RemoveAll(builtBinaryDir)
	}
	os.Exit(code)
}

// newBinary builds cmd/ralph once per test binary.
func newBinary(t *testing.T) string {
	t.Helper()
	buildBinaryOnce.Do(func() {
		dir, err := os.MkdirTemp("", "ralph-ci-bin-")
		if err != nil {
			builtBinaryErr = err
			return
		}
		builtBinaryDir = dir
		path := filepath.Join(dir, names.Binary)
		cmd := exec.CommandContext(context.Background(), "go", "build", "-o", path, "./cmd/ralph")
		cmd.Dir = repoRoot(t)
		if out, err := cmd.CombinedOutput(); err != nil {
			builtBinaryErr = fmt.Errorf("go build: %w\n%s", err, out)
			return
		}
		builtBinary = path
	})
	if builtBinaryErr != nil {
		t.Fatal(builtBinaryErr)
	}
	return builtBinary
}

func skipCommandCheck(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("checking commands builds and runs the binary")
	}
	if runtime.GOOS == "windows" {
		t.Skip("commands are checked on POSIX systems")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not found")
	}
}

var (
	envAssignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	helpFlag      = regexp.MustCompile(`^\s+(?:-(\w), )?--([\w-]+)( [^\s]+)?(?:\s{2,}|$)`)
)

// commandPrefixes may precede a command in a shell line.
var commandPrefixes = []string{"sudo", "nohup", "time", "env", "exec", "if", "then", "else", "do", "while", "!"}

// ralphCalls returns the arguments of every ralph invocation in a line of shell or an inline code span.
func ralphCalls(snippet string) [][]string {
	snippet = strings.TrimPrefix(strings.TrimSpace(snippet), "$ ")
	var calls [][]string
	for _, words := range shellCommands(snippet) {
		for len(words) > 0 && (envAssignment.MatchString(words[0]) || slices.Contains(commandPrefixes, words[0])) {
			words = words[1:]
		}
		if len(words) == 0 {
			continue
		}
		switch words[0] {
		case names.Binary, "./" + names.Binary, names.Binary + ".exe", `.\` + names.Binary + ".exe":
			calls = append(calls, words[1:])
		}
	}
	return calls
}

// shellCommands splits a line into simple commands, keeping <placeholders> whole and dropping redirections.
func shellCommands(line string) [][]string {
	var (
		commands [][]string
		words    []string
		word     strings.Builder
		inWord   bool
		skipWord bool
		parens   int
		brackets int
	)
	endWord := func() {
		if inWord {
			if !skipWord {
				words = append(words, word.String())
			}
			skipWord = false
		}
		word.Reset()
		inWord = false
	}
	endCommand := func() {
		endWord()
		if len(words) > 0 {
			commands = append(commands, words)
		}
		words, skipWord = nil, false
	}
	add := func(s string) {
		word.WriteString(s)
		inWord = true
	}
	for i := 0; i < len(line); i++ {
		switch c := line[i]; c {
		case ' ', '\t':
			endWord()
		case '\'', '"':
			end := strings.IndexByte(line[i+1:], c)
			if end < 0 {
				add(line[i+1:])
				i = len(line)
				break
			}
			add(line[i+1 : i+1+end])
			i += end + 1
		case '#':
			if !inWord {
				endCommand()
				return commands
			}
			add("#")
		case '<':
			end := strings.IndexByte(line[i:], '>')
			if end > 1 && line[i+1] != ' ' && line[i+1] != '<' {
				add(line[i : i+end+1])
				i += end
				break
			}
			endWord()
			skipWord = true
		case '>':
			if inWord && (word.String() == "1" || word.String() == "2") {
				word.Reset()
				inWord = false
			}
			endWord()
			for i+1 < len(line) && (line[i+1] == '>' || line[i+1] == '&') {
				i++
			}
			skipWord = true
		case '(':
			if word.String() == "$" {
				word.Reset()
				inWord = false
				endCommand()
				break
			}
			endWord()
			if len(words) == 0 {
				endCommand()
				break
			}
			parens++
		case ')':
			if parens > 0 {
				parens--
				endWord()
				break
			}
			endCommand()
		case '|':
			// Inside a usage group, | separates alternatives rather than commands.
			if parens > 0 || brackets > 0 {
				endWord()
				break
			}
			endCommand()
		case '&', ';', '`':
			endCommand()
		case '[':
			brackets++
			add("[")
		case ']':
			brackets = max(brackets-1, 0)
			add("]")
		default:
			add(line[i : i+1])
		}
	}
	endCommand()
	return commands
}

type cliCommand struct {
	subcommands []string
	// flags maps a long name or shorthand to whether it takes a value.
	flags map[string]bool
}

// cliHelp reads the command tree from a binary's --help output.
type cliHelp struct {
	bin   string
	mu    sync.Mutex
	cache map[string]cliCommand
}

func newCLIHelp(t *testing.T) *cliHelp {
	t.Helper()
	return &cliHelp{bin: newBinary(t), cache: map[string]cliCommand{}}
}

func (h *cliHelp) command(path []string) (cliCommand, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := strings.Join(path, " ")
	if got, ok := h.cache[key]; ok {
		return got, nil
	}
	cmd := exec.CommandContext(context.Background(), h.bin, append(slices.Clone(path), "--help")...)
	cmd.Dir = filepath.Dir(h.bin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return cliCommand{}, fmt.Errorf("%s %s --help: %w\n%s", names.Binary, key, err, out)
	}
	got := cliCommand{flags: map[string]bool{}}
	section := ""
	for _, line := range strings.Split(string(out), "\n") {
		switch {
		case line == "Available Commands:" || line == "Flags:" || line == "Global Flags:":
			section = line
		case strings.TrimSpace(line) == "" || !strings.HasPrefix(line, " "):
			section = ""
		case section == "Available Commands:":
			got.subcommands = append(got.subcommands, strings.Fields(line)[0])
		case section != "":
			if m := helpFlag.FindStringSubmatch(line); m != nil {
				got.flags[m[2]] = m[3] != ""
				if m[1] != "" {
					got.flags[m[1]] = m[3] != ""
				}
			}
		}
	}
	h.cache[key] = got
	return got, nil
}

// check returns what is wrong with the arguments of one ralph invocation.
func (h *cliHelp) check(args []string) ([]string, error) {
	var path, flags []string
	current, err := h.command(path)
	if err != nil {
		return nil, err
	}
	resolved := false
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSuffix(args[i], "...")
		if strings.HasPrefix(arg, "[-") {
			arg = arg[1:]
		}
		if arg == "--" {
			break
		}
		flagName, _, _ := strings.Cut(arg, "=")
		// A quoted argument with spaces is text, even when it starts with a dash.
		if len(arg) > 1 && arg[0] == '-' && (arg[1] < '0' || arg[1] > '9') && !strings.Contains(flagName, " ") {
			arg = strings.TrimRight(arg, "]")
			name, _, inline := strings.Cut(strings.TrimLeft(arg, "-"), "=")
			used := []string{name}
			if !strings.HasPrefix(arg, "--") {
				// A shorthand cluster ends at the first flag that takes a value.
				used = nil
				for j, r := range name {
					used = append(used, string(r))
					if current.flags[string(r)] {
						inline = inline || j+1 < len(name)
						break
					}
				}
			}
			flags = append(flags, used...)
			if len(used) > 0 && current.flags[used[len(used)-1]] && !inline {
				i++
			}
			continue
		}
		if resolved || len(current.subcommands) == 0 {
			resolved = true
			continue
		}
		if arg == "" || arg == "…" || arg[0] == '<' || arg[0] == '[' {
			resolved = true
			continue
		}
		if !slices.Contains(current.subcommands, arg) {
			parent := strings.TrimSpace(names.Binary + " " + strings.Join(path, " "))
			return []string{fmt.Sprintf("%q is not a command of `%s`; use one of: %s", arg, parent, strings.Join(current.subcommands, ", "))}, nil
		}
		path = append(path, arg)
		if len(path) == 1 && arg == "help" {
			path = nil
		}
		if current, err = h.command(path); err != nil {
			return nil, err
		}
	}
	var problems []string
	for _, f := range flags {
		if _, ok := current.flags[f]; !ok {
			command := strings.TrimSpace(names.Binary + " " + strings.Join(path, " "))
			dashes := "--"
			if len(f) == 1 {
				dashes = "-"
			}
			problems = append(problems, fmt.Sprintf("`%s` has no flag %s%s; see `%s --help`", command, dashes, f, command))
		}
	}
	return problems, nil
}
