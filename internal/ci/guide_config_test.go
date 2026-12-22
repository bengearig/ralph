package ci

import (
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

	"go.yaml.in/yaml/v3"
)

const (
	configPagesDir = guideDir + "/configuration"
	defaultsPath   = "internal/config/defaults.yaml"
)

const canonicalDefaults = "write defaults as in " + defaultsPath + " but unquoted, with `\"\"` for an empty string, " +
	"`[]` for an empty list, `[a, b]` for a list and `{}` for an empty map"

var (
	dottedKey = regexp.MustCompile("^`([a-z0-9_]+(?:\\.[A-Za-z0-9_]+)+)`$")
	codeCell  = regexp.MustCompile("^`([^`]+)`$")
)

// flattenDefaults maps each dotted leaf key to its default in canonical form.
func flattenDefaults(data []byte) (map[string]string, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("the defaults are not a map")
	}
	out := map[string]string{}
	var walk func(prefix string, m *yaml.Node)
	walk = func(prefix string, m *yaml.Node) {
		for i := 0; i+1 < len(m.Content); i += 2 {
			key, value := prefix+m.Content[i].Value, m.Content[i+1]
			if value.Kind == yaml.MappingNode && len(value.Content) > 0 {
				walk(key+".", value)
				continue
			}
			out[key] = canonicalValue(value)
		}
	}
	walk("", doc.Content[0])
	return out, nil
}

func canonicalValue(n *yaml.Node) string {
	switch n.Kind {
	case yaml.SequenceNode:
		items := make([]string, len(n.Content))
		for i, c := range n.Content {
			items[i] = canonicalValue(c)
		}
		return "[" + strings.Join(items, ", ") + "]"
	case yaml.MappingNode:
		return "{}"
	default:
		if n.Value == "" {
			return `""`
		}
		return n.Value
	}
}

// tableCells splits a table row, honouring escaped pipes; other lines yield nil.
func tableCells(line string) []string {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "|") {
		return nil
	}
	const escaped = "\x00"
	line = strings.ReplaceAll(line[1:], `\|`, escaped)
	cells := strings.Split(strings.TrimSuffix(line, "|"), "|")
	for i, c := range cells {
		cells[i] = strings.TrimSpace(strings.ReplaceAll(c, escaped, "|"))
	}
	return cells
}

// checkConfigKeys compares the rows whose first cell is a dotted key, in any table outside a code fence,
// with the defaults. pages maps a path to its content.
func checkConfigKeys(defaults []byte, pages map[string][]byte) ([]guideProblem, error) {
	want, err := flattenDefaults(defaults)
	if err != nil {
		return nil, err
	}
	var problems []guideProblem
	documented := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(pages)) {
		fence := ""
		for i, line := range strings.Split(string(pages[name]), "\n") {
			trimmed := strings.TrimSpace(line)
			if fence != "" {
				if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
					fence = ""
				}
				continue
			}
			if m := mdFence.FindStringSubmatch(trimmed); m != nil {
				fence = m[1]
				continue
			}
			cells := tableCells(line)
			if len(cells) == 0 {
				continue
			}
			m := dottedKey.FindStringSubmatch(cells[0])
			if m == nil {
				continue
			}
			key := m[1]
			report := func(format string, args ...any) {
				problems = append(problems, guideProblem{name, i + 1, fmt.Sprintf(format, args...)})
			}
			def, known := want[key]
			if !known {
				report("%s is not a key of %s; remove or rename the row", key, defaultsPath)
				continue
			}
			if at, dup := documented[key]; dup {
				report("%s already has a row in %s; keep one", key, at)
				continue
			}
			documented[key] = name
			if len(cells) != 3 || cells[2] == "" {
				report("the row of %s is not | `key` | `default` | meaning |", key)
				continue
			}
			if got := codeCell.FindStringSubmatch(cells[1]); got == nil || got[1] != def {
				report("%s has the default %s, want `%s`; %s", key, cells[1], def, canonicalDefaults)
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(want)) {
		if _, ok := documented[key]; !ok {
			problems = append(problems, guideProblem{configPagesDir, 1, fmt.Sprintf(
				"%s has no row; add | `%s` | `%s` | meaning | to a page there; %s", key, key, want[key], canonicalDefaults)})
		}
	}
	return problems, nil
}

func configPages(t *testing.T) (defaults []byte, pages map[string][]byte) {
	t.Helper()
	root := repoRoot(t)
	defaults, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(defaultsPath)))
	if err != nil {
		t.Fatal(err)
	}
	pages = map[string][]byte{}
	err = fs.WalkDir(os.DirFS(root), configPagesDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(p) != ".md" {
			return err
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		pages[p] = data
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return defaults, pages
}

func TestGuideConfigKeys(t *testing.T) {
	t.Parallel()
	problems, err := checkConfigKeys(configPages(t))
	if err != nil {
		t.Fatal(err)
	}
	reportGuideProblems(t, problems)
}

func TestGuideConfigKeysAddedDefault(t *testing.T) {
	t.Parallel()
	defaults, pages := configPages(t)
	problems, err := checkConfigKeys(append(slices.Clone(defaults), "added_section:\n  added_key: 7\n"...), pages)
	if err != nil {
		t.Fatal(err)
	}
	wantGuideProblems(t, problems, [][2]string{{configPagesDir + ":1", "added_section.added_key has no row"}})
}

func TestGuideConfigKeyChecks(t *testing.T) {
	t.Parallel()
	const (
		page     = "docs/guide/configuration/page.md"
		defaults = "a:\n  # comment\n  text: \"x: {{.Y}}\"\n  empty: \"\"\n  list: [one, two words]\n  none: []\n  deep:\n    map: {}\n    number: 0\n"
	)
	rows := []string{
		"| Key | Default | Meaning |",
		"|---|---|---|",
		"| `a.text` | `x: {{.Y}}` | m |",
		"| `a.empty` | `\"\"` | m \\| n |",
		"| `a.list` | `[one, two words]` | m |",
		"| `a.none` | `[]` | m |",
		"| `a.deep.map` | `{}` | m |",
		"| `a.deep.number` | `0` | m |",
		"| `RALPH_A__TEXT` | not a key row |",
		"```",
		"| `a.fenced` | `1` | an example |",
		"```",
	}
	replaced := func(old, new string) []string {
		out := slices.Clone(rows)
		out[slices.Index(out, old)] = new
		return out
	}
	const number = "| `a.deep.number` | `0` | m |"
	cases := []struct {
		name string
		rows []string
		want [][2]string
	}{
		{"complete", rows, nil},
		{"missing key", replaced(number, ""), [][2]string{{configPagesDir + ":1", "a.deep.number has no row"}}},
		{"wrong default", replaced(number, "| `a.deep.number` | `1` | m |"), [][2]string{{page + ":8", "want `0`"}}},
		{"quoted default", replaced(number, "| `a.deep.number` | `\"0\"` | m |"), [][2]string{{page + ":8", "want `0`"}}},
		{"default not code", replaced(number, "| `a.deep.number` | 0 | m |"), [][2]string{{page + ":8", "want `0`"}}},
		{"no meaning", replaced(number, "| `a.deep.number` | `0` | |"), [][2]string{{page + ":8", "is not | `key`"}}},
		{"unknown row", append(slices.Clone(rows), "| `a.gone` | `1` | m |"), [][2]string{{page + ":13", "a.gone is not a key"}}},
		{"duplicate row", append(slices.Clone(rows), number), [][2]string{{page + ":13", "already has a row"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := checkConfigKeys([]byte(defaults), map[string][]byte{page: []byte(strings.Join(tc.rows, "\n"))})
			if err != nil {
				t.Fatal(err)
			}
			wantGuideProblems(t, got, tc.want)
		})
	}
}
