package cli

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/bengearig/ralph/internal/names"
)

var updateReference = flag.Bool("update", false, "rewrite the generated CLI reference")

const (
	referenceDir     = "../../docs/guide/reference"
	referencePages   = "cli"
	referenceRewrite = "go test ./internal/cli -run Reference -update"
	// referenceOrder is the section's place in the guide's root index.
	referenceOrder = 9
)

var (
	mdLineMarker  = regexp.MustCompile(`^(?:#{1,6}(?:\s|$)|[-+](?:\s|$)|>|=+\s*$|-[-\s]*$)`)
	mdOrderedItem = regexp.MustCompile(`^(\d{1,9})([.)](?:\s|$))`)
)

// renderReference returns the generated files, keyed by their slash separated path under referenceDir.
func renderReference(root *cobra.Command) map[string]string {
	commands := documentedCommands(root)
	index := []string{
		"# Command line",
		fmt.Sprintf("Every `%s` command, with its usage and flags. Each command also prints this with `--help`.", names.Binary),
		"## Commands",
		commandList(commands, func(c *cobra.Command) string { return c.Name() + ".md" }),
		"## Global flags",
		"Every command takes these.",
		flagTable(visibleFlags(root.PersistentFlags(), nil)),
	}
	files := map[string]string{
		"README.md": referencePage("Reference", referenceOrder,
			"# Reference",
			"Exact details to look things up in.",
			"- [Command line]("+referencePages+"/README.md): every command, its usage and its flags."),
		path.Join(referencePages, "README.md"): referencePage("Command line", 1, index...),
	}
	for i, c := range commands {
		files[path.Join(referencePages, c.Name()+".md")] = referencePage(c.CommandPath(), i+1, commandPage(c)...)
	}
	return files
}

func referencePage(title string, order int, blocks ...string) string {
	head := []string{
		fmt.Sprintf("---\ntitle: %s\norder: %d\n---", title, order),
		"<!-- Generated from the command tree; do not edit. Rewrite with: " + referenceRewrite + " -->",
	}
	return strings.Join(append(head, blocks...), "\n\n") + "\n"
}

func commandPage(c *cobra.Command) []string {
	blocks := []string{"# " + c.CommandPath(), "The [global flags](README.md#global-flags) apply here too."}
	blocks = append(blocks, commandBlocks(c)...)
	subcommands := descendants(c)
	if len(subcommands) > 0 {
		blocks = append(blocks, "Subcommands:", commandList(subcommands, func(s *cobra.Command) string {
			return "#" + strings.ReplaceAll(s.CommandPath(), " ", "-")
		}))
	}
	for _, s := range subcommands {
		blocks = append(blocks, "## "+s.CommandPath())
		blocks = append(blocks, commandBlocks(s)...)
	}
	return blocks
}

func commandBlocks(c *cobra.Command) []string {
	// Merges the parents' persistent flags, so the usage line reads as --help prints it.
	c.InheritedFlags()
	var blocks []string
	blocks = append(blocks, markdownBlocks(c.Short)...)
	blocks = append(blocks, fenced("text", []string{c.UseLine()}))
	blocks = append(blocks, markdownBlocks(c.Long)...)
	if c.Example != "" {
		blocks = append(blocks, "Examples:", fenced("sh", dedent(strings.Split(c.Example, "\n"))))
	}
	if flags := visibleFlags(c.Flags(), c.Root().PersistentFlags()); len(flags) > 0 {
		blocks = append(blocks, flagTable(flags))
	}
	return blocks
}

func documentedCommands(c *cobra.Command) []*cobra.Command {
	return slices.DeleteFunc(slices.Clone(c.Commands()), func(s *cobra.Command) bool {
		return s.Hidden || s.Deprecated != "" || s.Name() == "help" || s.Name() == "completion"
	})
}

// descendants lists the commands under c depth first.
func descendants(c *cobra.Command) []*cobra.Command {
	var out []*cobra.Command
	for _, s := range documentedCommands(c) {
		out = append(append(out, s), descendants(s)...)
	}
	return out
}

func commandList(commands []*cobra.Command, target func(*cobra.Command) string) string {
	lines := make([]string, len(commands))
	for i, c := range commands {
		lines[i] = fmt.Sprintf("- [%s](%s): %s", c.CommandPath(), target(c), markdownInline(strings.Join(strings.Fields(c.Short), " ")))
	}
	return strings.Join(lines, "\n")
}

func visibleFlags(flags, global *pflag.FlagSet) []*pflag.Flag {
	var out []*pflag.Flag
	flags.VisitAll(func(f *pflag.Flag) {
		if f.Hidden || f.Name == "help" || (global != nil && global.Lookup(f.Name) == f) {
			return
		}
		out = append(out, f)
	})
	return out
}

func flagTable(flags []*pflag.Flag) string {
	rows := []string{"| Flag | Shorthand | Type | Default | Description |", "|---|---|---|---|---|"}
	for _, f := range flags {
		var shorthand, def string
		if f.Shorthand != "" {
			shorthand = tableCode("-" + f.Shorthand)
		}
		if f.DefValue != "" {
			def = tableCode(f.DefValue)
		}
		rows = append(rows, fmt.Sprintf("| %s | %s | %s | %s | %s |",
			tableCode("--"+f.Name), shorthand, f.Value.Type(), def, tableText(f.Usage)))
	}
	return strings.Join(rows, "\n")
}

// escapePipes keeps a cell whole: a table splits on bare pipes even inside code spans.
func escapePipes(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, `\|`, "|"), "|", `\|`)
}

func tableText(s string) string {
	return escapePipes(markdownInline(strings.Join(strings.Fields(s), " ")))
}

func tableCode(s string) string {
	fence := "`"
	for strings.Contains(s, fence) {
		fence += "`"
	}
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		s = " " + s + " "
	}
	return fence + escapePipes(strings.ReplaceAll(s, "\n", " ")) + fence
}

// markdownBlocks turns help text into paragraphs, keeping indented lines as literal blocks.
func markdownBlocks(text string) []string {
	var blocks, paragraph, literal []string
	flushParagraph := func() {
		if len(paragraph) == 0 {
			return
		}
		lines := strings.Split(markdownInline(strings.Join(paragraph, "\n")), "\n")
		for i, line := range lines {
			lines[i] = escapeLineStart(strings.TrimSpace(line))
		}
		blocks = append(blocks, strings.Join(lines, "\n"))
		paragraph = nil
	}
	flushLiteral := func() {
		if len(literal) > 0 {
			blocks = append(blocks, fenced("text", dedent(literal)))
			literal = nil
		}
	}
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.TrimSpace(line) == "":
			flushParagraph()
			flushLiteral()
		case strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "\t"):
			flushParagraph()
			literal = append(literal, strings.TrimRight(line, " \t"))
		default:
			flushLiteral()
			paragraph = append(paragraph, line)
		}
	}
	flushParagraph()
	flushLiteral()
	return blocks
}

// markdownInline escapes inline syntax, leaving the text's own code spans as they are.
func markdownInline(s string) string {
	run := func(i int) int {
		n := 0
		for i+n < len(s) && s[i+n] == '`' {
			n++
		}
		return n
	}
	closing := func(from, n int) int {
		for j := from; j < len(s); j++ {
			if m := run(j); m == n {
				return j
			} else if m > 0 {
				j += m - 1
			}
		}
		return -1
	}
	word := func(i int) bool {
		if i < 0 || i >= len(s) {
			return false
		}
		c := s[i]
		return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '`':
			n := run(i)
			if end := closing(i+n, n); end >= 0 {
				b.WriteString(s[i : end+n])
				i = end + n - 1
			} else {
				b.WriteString(strings.Repeat("\\`", n))
				i += n - 1
			}
			continue
		case '\\', '*', '[', ']', '<', '|', '&', '~':
			b.WriteByte('\\')
		case '_':
			if !word(i-1) || !word(i+1) {
				b.WriteByte('\\')
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// escapeLineStart stops a wrapped line from reading as a heading, list item or quote.
func escapeLineStart(line string) string {
	if mdLineMarker.MatchString(line) {
		return `\` + line
	}
	return mdOrderedItem.ReplaceAllString(line, `$1\$2`)
}

func dedent(lines []string) []string {
	indent := -1
	for _, line := range lines {
		if trimmed := strings.TrimLeft(line, " \t"); trimmed != "" {
			if n := len(line) - len(trimmed); indent < 0 || n < indent {
				indent = n
			}
		}
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = line[min(max(indent, 0), len(line)):]
	}
	return out
}

func fenced(language string, lines []string) string {
	body := strings.Join(lines, "\n")
	fence := "```"
	for strings.Contains(body, fence) {
		fence += "`"
	}
	return fence + language + "\n" + body + "\n" + fence
}

// readReference reads the generated files that exist under dir.
func readReference(dir string) (map[string]string, error) {
	files := map[string]string{}
	read := func(rel string) error {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		files[rel] = strings.ReplaceAll(string(data), "\r\n", "\n")
		return nil
	}
	if err := read("README.md"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	err := filepath.WalkDir(filepath.Join(dir, referencePages), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		return read(filepath.ToSlash(rel))
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return files, nil
}

// writeReference writes want under dir and removes the other files among the command pages.
func writeReference(dir string, want map[string]string) error {
	have, err := readReference(dir)
	if err != nil {
		return err
	}
	pages := filepath.Join(dir, referencePages)
	for rel := range have {
		if _, ok := want[rel]; ok {
			continue
		}
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.Remove(p); err != nil {
			return err
		}
		// A folder left empty would be a guide folder without an index; removing a non-empty one fails.
		for d := filepath.Dir(p); d != pages && os.Remove(d) == nil; d = filepath.Dir(d) {
		}
	}
	for rel, body := range want {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// compareReference describes every difference between the generated files and the ones on disk.
func compareReference(want, have map[string]string) []string {
	all := maps.Clone(want)
	maps.Copy(all, have)
	var problems []string
	for _, rel := range slices.Sorted(maps.Keys(all)) {
		expected, wanted := want[rel]
		actual, present := have[rel]
		var what string
		switch {
		case !present:
			what = "page is missing"
		case !wanted:
			what = "extra file, no command generates it"
		case expected != actual:
			what = "page is out of date"
		default:
			continue
		}
		command := names.Binary
		if name, ok := strings.CutPrefix(rel, referencePages+"/"); ok && name != "README.md" {
			command += " " + strings.TrimSuffix(name, ".md")
		}
		problems = append(problems, fmt.Sprintf("%s (command %q): %s; run %s", rel, command, what, referenceRewrite))
	}
	return problems
}

func TestReferenceIsCurrent(t *testing.T) {
	t.Parallel()
	want := renderReference(newBuilder(Runtime{}).root)
	if *updateReference {
		if err := writeReference(referenceDir, want); err != nil {
			t.Fatal(err)
		}
	}
	have, err := readReference(referenceDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range compareReference(want, have) {
		t.Error(p)
	}
}

func TestReferenceComparison(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		command func(*cobra.Command)
		files   func(map[string]string)
		want    []string
	}{
		{name: "unchanged"},
		{
			name: "changed help string",
			command: func(root *cobra.Command) {
				c, _, err := root.Find([]string{"task", "create"})
				if err == nil {
					c.Flags().Lookup("criteria").Usage = "changed"
				}
			},
			want: []string{`cli/task.md (command "ralph task"): page is out of date`},
		},
		{
			name:  "removed page",
			files: func(have map[string]string) { delete(have, "cli/version.md") },
			want:  []string{`cli/version.md (command "ralph version"): page is missing`},
		},
		{
			name:  "extra file",
			files: func(have map[string]string) { have["cli/gone.md"] = "" },
			want:  []string{`cli/gone.md (command "ralph gone"): extra file`},
		},
		{
			name:  "removed index",
			files: func(have map[string]string) { delete(have, "cli/README.md") },
			want:  []string{`cli/README.md (command "ralph"): page is missing`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			have := renderReference(newBuilder(Runtime{}).root)
			if tc.files != nil {
				tc.files(have)
			}
			root := newBuilder(Runtime{}).root
			if tc.command != nil {
				tc.command(root)
			}
			got := compareReference(renderReference(root), have)
			ok := len(got) == len(tc.want)
			for i := 0; ok && i < len(got); i++ {
				ok = strings.HasPrefix(got[i], tc.want[i]) && strings.HasSuffix(got[i], "run "+referenceRewrite)
			}
			if !ok {
				t.Errorf("problems = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReferenceRewriteRemovesStaleFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	stale := map[string]string{"cli/gone.md": "old", "cli/nested/gone.md": "old", "cli/kept.md": "old"}
	if err := writeReference(dir, stale); err != nil {
		t.Fatal(err)
	}
	byHand := filepath.Join(dir, "by-hand.md")
	if err := os.WriteFile(byHand, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"README.md": "index", "cli/kept.md": "new"}
	if err := writeReference(dir, want); err != nil {
		t.Fatal(err)
	}
	have, err := readReference(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(have, want) {
		t.Errorf("files = %q, want %q", have, want)
	}
	if _, err := os.Stat(filepath.Join(dir, referencePages, "nested")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("emptied folder: %v, want it removed", err)
	}
	if _, err := os.Stat(byHand); err != nil {
		t.Errorf("file outside the command pages: %v", err)
	}
}

func TestReferenceSameEverywhere(t *testing.T) { // allow-serial: changes HOME and the working directory
	generate := func() map[string]string {
		home, work := t.TempDir(), t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
		t.Chdir(work)
		return renderReference(newBuilder(Runtime{WorkDir: work, Environ: os.Environ()}).root)
	}
	first, second := generate(), generate()
	for _, p := range compareReference(first, second) {
		t.Error(p)
	}
}

func TestReferenceSkipsAndEscapes(t *testing.T) {
	t.Parallel()
	run := func(*cobra.Command, []string) {}
	root := &cobra.Command{Use: names.Binary}
	shown := &cobra.Command{
		Use:   "shown <id>",
		Short: "Show <id> | *all*",
		Long:  "Takes <id> and loop.max_iterations, see `a <b>`.\n20. Not a list\n- nor this\n# nor a heading\n\nCodes:\n  0  done\n    ```",
		Run:   run,
	}
	shown.Flags().String("mode", "a|b", "one of a|b or `x|y`")
	shown.Flags().String("secret", "", "hidden")
	if err := shown.Flags().MarkHidden("secret"); err != nil {
		t.Fatal(err)
	}
	root.AddCommand(shown,
		&cobra.Command{Use: "hidden", Hidden: true, Run: run},
		&cobra.Command{Use: "old", Deprecated: "gone", Run: run},
		&cobra.Command{Use: "help", Run: run},
		&cobra.Command{Use: "completion", Run: run},
	)
	files := renderReference(root)
	wantFiles := []string{"README.md", "cli/README.md", "cli/shown.md"}
	if got := slices.Sorted(maps.Keys(files)); !slices.Equal(got, wantFiles) {
		t.Fatalf("files = %q, want %q", got, wantFiles)
	}
	page := files["cli/shown.md"]
	for _, want := range []string{
		"Show \\<id> \\| \\*all\\*",
		"ralph shown <id> [flags]",
		"Takes \\<id> and loop.max_iterations, see `a <b>`.\n20\\. Not a list\n\\- nor this\n\\# nor a heading",
		"````text\n0  done\n  ```\n````",
		"| `--mode` |  | string | `a\\|b` | one of a\\|b or `x\\|y` |",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page does not contain %q:\n%s", want, page)
		}
	}
	if strings.Contains(page, "secret") {
		t.Errorf("page shows a hidden flag:\n%s", page)
	}
}
