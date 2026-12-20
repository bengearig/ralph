package main

import (
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
)

type row struct {
	Key  string
	Kind string
	PoC  string
	New  string
}

const (
	kindOnlyPoC = "only-poc"
	kindOnlyNew = "only-new"
	kindChanged = "changed"
)

var exitCodesSentence = regexp.MustCompile(`(?s)Exit codes.*?(?:\n\s*\n|$)`)

func exitCodes(long string) string {
	return strings.TrimSpace(exitCodesSentence.FindString(long))
}

func commandKey(path string) string { return "cli:" + path }

func flagKey(path, name string) string { return "cli:" + path + " --" + name }

func flagByName(flags []cliFlag) map[string]cliFlag {
	m := make(map[string]cliFlag, len(flags))
	for _, f := range flags {
		m[f.Name] = f
	}
	return m
}

func flagSummary(f cliFlag) string {
	s := "--" + f.Name
	if f.Shorthand != "" {
		s = "-" + f.Shorthand + ", " + s
	}
	if f.Type != "" {
		s += " " + f.Type
	}
	if f.Default != "" {
		s += " (default " + f.Default + ")"
	}
	return s
}

func diffInventories(poc, next inventory, renames renameMap) []row {
	var rows []row
	newByPath := make(map[string]command, len(next.Commands))
	for _, c := range next.Commands {
		newByPath[c.Path] = c
	}
	paired := make(map[string]bool)

	for _, pc := range poc.Commands {
		newPath := renames.command(pc.Path)
		nc, ok := newByPath[newPath]
		if !ok {
			rows = append(rows, row{Key: commandKey(pc.Path), Kind: kindOnlyPoC, PoC: pc.Short})
			continue
		}
		paired[newPath] = true
		rows = append(rows, diffCommand(pc, nc, renames)...)
	}
	for _, nc := range next.Commands {
		if !paired[nc.Path] {
			rows = append(rows, row{Key: commandKey(nc.Path), Kind: kindOnlyNew, New: nc.Short})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Key < rows[j].Key })
	return rows
}

func diffCommand(pc, nc command, renames renameMap) []row {
	var rows []row
	if normalize(pc.Args) != normalize(nc.Args) {
		rows = append(rows, row{Key: commandKey(nc.Path) + " args", Kind: kindChanged, PoC: pc.Args, New: nc.Args})
	}
	if pe, ne := exitCodes(pc.Long), exitCodes(nc.Long); normalize(pe) != normalize(ne) {
		rows = append(rows, row{Key: commandKey(nc.Path) + " exit-codes", Kind: kindChanged, PoC: pe, New: ne})
	}

	newFlags := flagByName(nc.Flags)
	paired := make(map[string]bool)
	for _, pf := range pc.Flags {
		name := renames.flag(pc.Path, pf.Name)
		nf, ok := newFlags[name]
		if !ok {
			rows = append(rows, row{Key: flagKey(pc.Path, pf.Name), Kind: kindOnlyPoC, PoC: flagSummary(pf)})
			continue
		}
		paired[name] = true
		key := flagKey(nc.Path, name)
		change := func(prop, a, b string) {
			if normalize(a) != normalize(b) {
				rows = append(rows, row{Key: key + " " + prop, Kind: kindChanged, PoC: a, New: b})
			}
		}
		change("type", pf.Type, nf.Type)
		change("default", pf.Default, nf.Default)
		change("shorthand", pf.Shorthand, nf.Shorthand)
		change("scope", pf.Scope, nf.Scope)
	}
	for _, nf := range nc.Flags {
		if !paired[nf.Name] {
			rows = append(rows, row{Key: flagKey(nc.Path, nf.Name), Kind: kindOnlyNew, New: flagSummary(nf)})
		}
	}
	return rows
}

func cell(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.ReplaceAll(s, "|", `\|`)
}

func writeRows(w io.Writer, rows []row) error {
	if _, err := fmt.Fprint(w, "| Key | Kind | PoC | New | Status | Reference |\n| --- | --- | --- | --- | --- | --- |\n"); err != nil {
		return err
	}
	for _, r := range rows {
		if _, err := fmt.Fprintf(w, "| `%s` | %s | %s | %s |  |  |\n", r.Key, r.Kind, cell(r.PoC), cell(r.New)); err != nil {
			return err
		}
	}
	return nil
}

var (
	tableLine = regexp.MustCompile("^\\|\\s*`([^`]+)`\\s*\\|")
	refAny    = regexp.MustCompile(`[IDMT]-[0-9]+`)
	refTask   = regexp.MustCompile(`T-[0-9]+`)
)

var validStatuses = []string{"planned", "renamed", "dropped", "added", "gap"}

// splitCells splits a Markdown table line on pipes that are not escaped.
func splitCells(line string) []string {
	var cells []string
	var cur strings.Builder
	for i := 0; i < len(line); i++ {
		switch {
		case line[i] == '\\' && i+1 < len(line) && line[i+1] == '|':
			cur.WriteByte('|')
			i++
		case line[i] == '|':
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteByte(line[i])
		}
	}
	cells = append(cells, strings.TrimSpace(cur.String()))
	if len(cells) > 0 && cells[0] == "" {
		cells = cells[1:]
	}
	if n := len(cells); n > 0 && cells[n-1] == "" {
		cells = cells[:n-1]
	}
	return cells
}

type docLine struct {
	file      string
	status    string
	reference string
}

// checkDocuments returns one problem per line for rows that the documents do
// not account for correctly.
func checkDocuments(rows []row, docs map[string]string, final bool) []string {
	current := make(map[string]bool, len(rows))
	for _, r := range rows {
		current[r.Key] = true
	}
	files := make([]string, 0, len(docs))
	for f := range docs {
		files = append(files, f)
	}
	sort.Strings(files)

	found := make(map[string][]docLine)
	for _, f := range files {
		for _, l := range strings.Split(docs[f], "\n") {
			m := tableLine.FindStringSubmatch(l)
			if m == nil {
				continue
			}
			cells := splitCells(l)
			dl := docLine{file: f}
			if len(cells) >= 6 {
				dl.status, dl.reference = cells[len(cells)-2], cells[len(cells)-1]
			}
			found[m[1]] = append(found[m[1]], dl)
		}
	}

	var problems []string
	for _, r := range rows {
		if _, ok := found[r.Key]; !ok {
			problems = append(problems, fmt.Sprintf("%s: missing: no line in the documents", r.Key))
		}
	}
	keys := make([]string, 0, len(found))
	for k := range found {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		lines := found[k]
		if !current[k] {
			problems = append(problems, fmt.Sprintf("%s: stale: not a current row", k))
			continue
		}
		if len(lines) > 1 {
			var where []string
			for _, l := range lines {
				where = append(where, l.file)
			}
			problems = append(problems, fmt.Sprintf("%s: duplicate: appears %d times (%s)", k, len(lines), strings.Join(where, ", ")))
		}
		if msg := checkStatus(lines[0], final); msg != "" {
			problems = append(problems, k+": "+msg)
		}
	}
	sort.Strings(problems)
	return problems
}

func checkStatus(l docLine, final bool) string {
	valid := false
	for _, s := range validStatuses {
		valid = valid || l.status == s
	}
	switch {
	case !valid:
		return fmt.Sprintf("status %q is not one of %s", l.status, strings.Join(validStatuses, ", "))
	case (l.status == "planned" || l.status == "renamed" || l.status == "dropped") && !refAny.MatchString(l.reference):
		return fmt.Sprintf("status %s needs a reference like T-12 (I-, D-, M- or T-)", l.status)
	case final && l.status == "gap" && !refTask.MatchString(l.reference):
		return "status gap needs a task reference like T-12"
	}
	return ""
}
