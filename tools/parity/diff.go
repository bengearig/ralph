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
		if !current[k] && !hasManualPrefix(k) {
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

// manualPrefixes mark rows that machines cannot extract; a document may
// record them without the diff producing them.
var manualPrefixes = []string{"config-validate:", "config-env:", "config-layer:"}

func hasManualPrefix(key string) bool {
	for _, p := range manualPrefixes {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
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

func mcpToolKey(name string) string { return "mcp:tool " + name }

// renamed returns the new name for key when the map renames it; the map
// value is either the full new key or just the new name after prefix.
func (m renameMap) renamed(key, prefix, name string) string {
	to, ok := m[key]
	if !ok {
		return name
	}
	return strings.TrimPrefix(to, prefix)
}

func annotationSummary(a mcpAnnotations) string {
	return fmt.Sprintf("read-only=%t destructive=%t idempotent=%t open-world=%t", a.ReadOnly, a.Destructive, a.Idempotent, a.OpenWorld)
}

func propertySummary(p mcpProperty) string {
	s := p.Type
	if p.Items != "" {
		s += " of " + p.Items
	}
	if p.Required {
		s += " (required)"
	}
	if len(p.Enum) > 0 {
		s += " enum " + strings.Join(p.Enum, "|")
	}
	return s
}

func normalizedStrings(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = normalize(s)
	}
	sort.Strings(out)
	return out
}

func propertiesByName(props []mcpProperty) map[string]mcpProperty {
	m := make(map[string]mcpProperty, len(props))
	for _, p := range props {
		p.Name = normalize(p.Name)
		p.Enum = normalizedStrings(p.Enum)
		m[p.Name] = p
	}
	return m
}

// diffProperties compares two flat property lists under prefix, for example
// "mcp:tool task_get input"; the key of a PoC property is renamed through the
// map entry "<prefix> <name>".
func diffProperties(prefix string, poc, next []mcpProperty, renames renameMap) []row {
	var rows []row
	newProps := propertiesByName(next)
	paired := make(map[string]bool)
	for _, pp := range propertiesByName(poc) {
		name := renames.renamed(prefix+" "+pp.Name, prefix+" ", pp.Name)
		np, ok := newProps[name]
		if !ok {
			rows = append(rows, row{Key: prefix + " " + pp.Name, Kind: kindOnlyPoC, PoC: propertySummary(pp)})
			continue
		}
		paired[name] = true
		key := prefix + " " + name
		if pp.Type != np.Type {
			rows = append(rows, row{Key: key + " type", Kind: kindChanged, PoC: pp.Type, New: np.Type})
		}
		if pp.Items != np.Items {
			rows = append(rows, row{Key: key + " items", Kind: kindChanged, PoC: pp.Items, New: np.Items})
		}
		if pp.Required != np.Required {
			rows = append(rows, row{Key: key + " required", Kind: kindChanged, PoC: fmt.Sprint(pp.Required), New: fmt.Sprint(np.Required)})
		}
		if a, b := strings.Join(pp.Enum, "|"), strings.Join(np.Enum, "|"); a != b {
			rows = append(rows, row{Key: key + " enum", Kind: kindChanged, PoC: a, New: b})
		}
	}
	for name, np := range newProps {
		if !paired[name] {
			rows = append(rows, row{Key: prefix + " " + name, Kind: kindOnlyNew, New: propertySummary(np)})
		}
	}
	return rows
}

func diffMCP(poc, next mcpInventory, renames renameMap) []row {
	var rows []row

	newTools := make(map[string]mcpTool, len(next.Tools))
	for _, t := range next.Tools {
		newTools[normalize(t.Name)] = t
	}
	pairedTools := make(map[string]bool)
	for _, pt := range poc.Tools {
		pname := normalize(pt.Name)
		name := renames.renamed(mcpToolKey(pname), mcpToolKey(""), pname)
		nt, ok := newTools[name]
		if !ok {
			rows = append(rows, row{Key: mcpToolKey(pname), Kind: kindOnlyPoC, PoC: pt.Title})
			continue
		}
		pairedTools[name] = true
		key := mcpToolKey(name)
		if pt.Annotations != nt.Annotations {
			rows = append(rows, row{Key: key + " annotations", Kind: kindChanged, PoC: annotationSummary(pt.Annotations), New: annotationSummary(nt.Annotations)})
		}
		rows = append(rows, diffProperties(key+" input", pt.Input, nt.Input, renamesUnder(renames, mcpToolKey(pname)+" input", key+" input"))...)
		switch {
		case pt.Output == outputNone && nt.Output == outputNone:
		case pt.Output == outputNone:
			rows = append(rows, row{Key: key + " output", Kind: kindOnlyNew, New: outputSchema})
		case nt.Output == outputNone:
			rows = append(rows, row{Key: key + " output", Kind: kindOnlyPoC, PoC: outputSchema})
		default:
			rows = append(rows, diffProperties(key+" output", pt.OutputFields, nt.OutputFields, renamesUnder(renames, mcpToolKey(pname)+" output", key+" output"))...)
		}
	}
	for _, nt := range next.Tools {
		if name := normalize(nt.Name); !pairedTools[name] {
			rows = append(rows, row{Key: mcpToolKey(name), Kind: kindOnlyNew, New: nt.Title})
		}
	}

	rows = append(rows, diffPrompts(poc.Prompts, next.Prompts)...)

	newResources := make(map[string]bool, len(next.Resources))
	for _, r := range next.Resources {
		newResources[normalize(r.URI)] = true
	}
	pocResources := make(map[string]bool, len(poc.Resources))
	for _, r := range poc.Resources {
		uri := normalize(r.URI)
		pocResources[uri] = true
		if !newResources[uri] {
			rows = append(rows, row{Key: "mcp:resource " + uri, Kind: kindOnlyPoC})
		}
	}
	for uri := range newResources {
		if !pocResources[uri] {
			rows = append(rows, row{Key: "mcp:resource " + uri, Kind: kindOnlyNew})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Key < rows[j].Key })
	return rows
}

// renamesUnder rebases the map entries for the properties of one tool, keyed
// by the PoC tool name, onto the new tool name so diffProperties can look
// them up with the prefix it is given.
func renamesUnder(renames renameMap, pocPrefix, newPrefix string) renameMap {
	if pocPrefix == newPrefix {
		return renames
	}
	out := make(renameMap, len(renames))
	for k, v := range renames {
		out[k] = v
	}
	for k, v := range renames {
		if rest, ok := strings.CutPrefix(k, pocPrefix+" "); ok {
			out[newPrefix+" "+rest] = v
		}
	}
	return out
}

func promptArgs(args []mcpPromptArg) map[string]mcpPromptArg {
	m := make(map[string]mcpPromptArg, len(args))
	for _, a := range args {
		m[normalize(a.Name)] = a
	}
	return m
}

func diffPrompts(poc, next []mcpPrompt) []row {
	var rows []row
	newPrompts := make(map[string]mcpPrompt, len(next))
	for _, p := range next {
		newPrompts[normalize(p.Name)] = p
	}
	paired := make(map[string]bool)
	for _, pp := range poc {
		name := normalize(pp.Name)
		key := "mcp:prompt " + name
		np, ok := newPrompts[name]
		if !ok {
			rows = append(rows, row{Key: key, Kind: kindOnlyPoC})
			continue
		}
		paired[name] = true
		newArgs := promptArgs(np.Arguments)
		pairedArgs := make(map[string]bool)
		for argName, pa := range promptArgs(pp.Arguments) {
			na, ok := newArgs[argName]
			if !ok {
				rows = append(rows, row{Key: key + " arg " + argName, Kind: kindOnlyPoC, PoC: requiredWord(pa.Required)})
				continue
			}
			pairedArgs[argName] = true
			if pa.Required != na.Required {
				rows = append(rows, row{Key: key + " arg " + argName + " required", Kind: kindChanged, PoC: fmt.Sprint(pa.Required), New: fmt.Sprint(na.Required)})
			}
		}
		for argName, na := range newArgs {
			if !pairedArgs[argName] {
				rows = append(rows, row{Key: key + " arg " + argName, Kind: kindOnlyNew, New: requiredWord(na.Required)})
			}
		}
	}
	for name := range newPrompts {
		if !paired[name] {
			rows = append(rows, row{Key: "mcp:prompt " + name, Kind: kindOnlyNew})
		}
	}
	return rows
}

func requiredWord(required bool) string {
	if required {
		return "required"
	}
	return "optional"
}

var timestampName = regexp.MustCompile(`[0-9]{8}T[0-9]{6}Z`)

func normalizePath(p string) string {
	return timestampName.ReplaceAllString(normalize(p), "<timestamp>")
}

func serverSummary(s installServer) string {
	return strings.TrimSpace(normalize(s.Command + " " + strings.Join(s.Args, " ")))
}

func diffStringSets(prefix string, poc, next []string, normalizeFn func(string) string) []row {
	var rows []row
	newSet := make(map[string]bool, len(next))
	for _, s := range next {
		newSet[normalizeFn(s)] = true
	}
	pocSet := make(map[string]bool, len(poc))
	for _, s := range poc {
		s = normalizeFn(s)
		pocSet[s] = true
		if !newSet[s] {
			rows = append(rows, row{Key: prefix + s, Kind: kindOnlyPoC})
		}
	}
	for s := range newSet {
		if !pocSet[s] {
			rows = append(rows, row{Key: prefix + s, Kind: kindOnlyNew})
		}
	}
	return rows
}

// diffInstall compares what the harness integration installs. Workflow
// command files are paths under .claude/commands and so are compared by name
// with the other installed paths.
func diffInstall(poc, next installInventory) []row {
	rows := diffStringSets("init:", poc.Paths, next.Paths, normalizePath)
	rows = append(rows, diffStringSets("init:permission ", poc.Permissions, next.Permissions, normalize)...)
	rows = append(rows, diffStringSets("init:marker ", poc.Markers, next.Markers, normalize)...)

	newServers := make(map[string]installServer, len(next.Servers))
	for _, s := range next.Servers {
		newServers[normalize(s.Name)] = s
	}
	pairedServers := make(map[string]bool)
	for _, ps := range poc.Servers {
		name := normalize(ps.Name)
		key := "init:server " + name
		ns, ok := newServers[name]
		if !ok {
			rows = append(rows, row{Key: key, Kind: kindOnlyPoC, PoC: serverSummary(ps)})
			continue
		}
		pairedServers[name] = true
		if a, b := serverSummary(ps), serverSummary(ns); a != b {
			rows = append(rows, row{Key: key + " command", Kind: kindChanged, PoC: a, New: b})
		}
	}
	for name, ns := range newServers {
		if !pairedServers[name] {
			rows = append(rows, row{Key: "init:server " + name, Kind: kindOnlyNew, New: serverSummary(ns)})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Key < rows[j].Key })
	return rows
}
