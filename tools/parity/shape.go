package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
)

type shapeInventory struct {
	BinaryVersion string         `json:"binary_version"`
	Shapes        []commandShape `json:"shapes"`
}

type commandShape struct {
	Command  string      `json:"command"`
	ExitCode int         `json:"exit_code"`
	Error    string      `json:"error"`
	Paths    []shapePath `json:"paths"`
}

type shapePath struct {
	Path     string   `json:"path"`
	Types    []string `json:"types"`
	Optional bool     `json:"optional"`
}

const rootPath = "."

type pathInfo struct {
	types    map[string]bool
	optional bool
}

func jsonType(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case float64:
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	default:
		return "object"
	}
}

func isContainer(v any) bool {
	t := jsonType(v)
	return t == "object" || t == "array"
}

func (p *pathInfo) add(t string) {
	if p.types == nil {
		p.types = make(map[string]bool)
	}
	p.types[t] = true
}

// walkShape records the type of v at path and of everything below it.
func walkShape(path string, v any, out map[string]*pathInfo) {
	info := out[path]
	if info == nil {
		info = &pathInfo{}
		out[path] = info
	}
	info.add(jsonType(v))

	switch x := v.(type) {
	case map[string]any:
		prefix := path
		if path == rootPath {
			prefix = ""
		}
		for k, child := range x {
			walkShape(prefix+"."+k, child, out)
		}
	case []any:
		prefix := path
		if path == rootPath {
			prefix = ""
		}
		elem := prefix + "[]"
		perElement := make([]map[string]*pathInfo, len(x))
		containers := 0
		for i, child := range x {
			perElement[i] = make(map[string]*pathInfo)
			walkShape(elem, child, perElement[i])
			if isContainer(child) {
				containers++
			}
		}
		present := make(map[string]int)
		for _, m := range perElement {
			for p, pi := range m {
				present[p]++
				dst := out[p]
				if dst == nil {
					dst = &pathInfo{}
					out[p] = dst
				}
				for t := range pi.types {
					dst.add(t)
				}
				dst.optional = dst.optional || pi.optional
			}
		}
		for p, n := range present {
			if p != elem && n < containers {
				out[p].optional = true
			}
		}
	}
}

// flattenShape returns the key paths of one JSON document, sorted by path.
func flattenShape(doc any) []shapePath {
	m := make(map[string]*pathInfo)
	walkShape(rootPath, doc, m)
	paths := make([]shapePath, 0, len(m))
	for p, info := range m {
		types := make([]string, 0, len(info.types))
		for t := range info.types {
			types = append(types, t)
		}
		sort.Strings(types)
		paths = append(paths, shapePath{Path: p, Types: types, Optional: info.optional})
	}
	sort.Slice(paths, func(i, j int) bool { return paths[i].Path < paths[j].Path })
	return paths
}

func parseJSONDocument(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	var doc any
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("no output")
		}
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("more than one JSON document")
	}
	return doc, nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}

// splitWords splits a line like a POSIX shell without expansions: single
// quotes are literal, double quotes allow backslash escapes, and a backslash
// outside quotes escapes the next character.
func splitWords(line string) ([]string, error) {
	var words []string
	var cur strings.Builder
	inWord := false
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote == '\'':
			if c == '\'' {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
		case quote == '"':
			switch {
			case c == '"':
				quote = 0
			case c == '\\' && i+1 < len(line) && strings.IndexByte("\"\\$`", line[i+1]) >= 0:
				i++
				cur.WriteByte(line[i])
			default:
				cur.WriteByte(c)
			}
		case c == '\'' || c == '"':
			quote = c
			inWord = true
		case c == '\\':
			if i+1 == len(line) {
				return nil, errors.New("trailing backslash")
			}
			i++
			cur.WriteByte(line[i])
			inWord = true
		case c == ' ' || c == '\t':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteByte(c)
			inWord = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("unterminated %c quote", quote)
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words, nil
}

// readCommands returns the command lines of a commands file, skipping blank
// lines and comments.
func readCommands(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, l := range strings.Split(string(data), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		lines = append(lines, l)
	}
	return lines, nil
}

func shapeOf(ctx context.Context, r runner, projectDir, line string) (commandShape, error) {
	shape := commandShape{Command: line, Paths: []shapePath{}}
	words, err := splitWords(line)
	if err != nil {
		return shape, fmt.Errorf("command %q: %w", line, err)
	}
	if len(words) == 0 {
		return shape, fmt.Errorf("command %q: empty", line)
	}
	args := append([]string{"--project-dir", projectDir}, words...)
	args = append(args, "--json")

	ctx, cancel := context.WithTimeout(ctx, helpTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.binary, args...)
	cmd.Dir = r.cwd
	cmd.Env = r.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()

	var exitErr *exec.ExitError
	switch {
	case runErr == nil:
	case errors.As(runErr, &exitErr):
		shape.ExitCode = exitErr.ExitCode()
	default:
		shape.ExitCode = -1
	}
	if runErr != nil {
		shape.Error = firstLine(stderr.String())
		if shape.Error == "" {
			shape.Error = runErr.Error()
		}
		return shape, nil
	}
	doc, err := parseJSONDocument(stdout.Bytes())
	if err != nil {
		shape.Error = firstLine(stderr.String())
		if shape.Error == "" {
			shape.Error = "output is not JSON: " + err.Error()
		}
		return shape, nil
	}
	shape.Paths = flattenShape(doc)
	return shape, nil
}

// collectShapes runs every command line against binary from an empty
// directory with a temporary HOME; parent supplies PATH.
func collectShapes(ctx context.Context, binary, projectDir string, lines []string, parent []string) (shapeInventory, error) {
	inv := shapeInventory{BinaryVersion: "unknown", Shapes: []commandShape{}}
	cwd, err := os.MkdirTemp("", "parity-cwd-")
	if err != nil {
		return inv, err
	}
	defer func() { _ = os.RemoveAll(cwd) }()
	home, err := os.MkdirTemp("", "parity-home-")
	if err != nil {
		return inv, err
	}
	defer func() { _ = os.RemoveAll(home) }()

	r := runner{binary: binary, env: minimalEnv(parent, home), cwd: cwd}
	if out, err := r.run(ctx, "version"); err == nil {
		if v := firstLine(out); v != "" {
			inv.BinaryVersion = v
		}
	}
	for _, line := range lines {
		s, err := shapeOf(ctx, r, projectDir, line)
		if err != nil {
			return shapeInventory{}, err
		}
		inv.Shapes = append(inv.Shapes, s)
	}
	sort.SliceStable(inv.Shapes, func(i, j int) bool { return inv.Shapes[i].Command < inv.Shapes[j].Command })
	return inv, nil
}

func writeShapes(path string, inv shapeInventory) error {
	data, err := json.MarshalIndent(inv, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

func readShapes(path string) (shapeInventory, error) {
	var inv shapeInventory
	data, err := os.ReadFile(path)
	if err != nil {
		return inv, err
	}
	if err := json.Unmarshal(data, &inv); err != nil {
		return inv, fmt.Errorf("parse %s: %w", path, err)
	}
	return inv, nil
}

func runShape(ctx context.Context, args []string, stderr io.Writer, environ []string) error {
	fs := newFlagSet("shape", stderr)
	binary := fs.String("binary", "", "path of the binary to run")
	projectDir := fs.String("project-dir", "", "project directory passed to the binary")
	commands := fs.String("commands", "", "file with one command per line")
	out := fs.String("out", "", "file to write the JSON inventory to")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if *binary == "" || *projectDir == "" || *commands == "" || *out == "" || fs.NArg() > 0 {
		return usageError{"shape needs --binary, --project-dir, --commands and --out"}
	}
	lines, err := readCommands(*commands)
	if err != nil {
		return err
	}
	inv, err := collectShapes(ctx, *binary, *projectDir, lines, environ)
	if err != nil {
		return err
	}
	return writeShapes(*out, inv)
}

func typeList(types []string) string { return strings.Join(types, ", ") }

func shapeKey(command, path string) string { return "json:" + command + ":" + path }

// splitShapeKey splits "<command>:<path>" at the first colon that starts a
// path, which begins with "." or "[".
func splitShapeKey(s string) (command, path string) {
	for i := 0; i+1 < len(s); i++ {
		if s[i] == ':' && (s[i+1] == '.' || s[i+1] == '[') {
			return s[:i], s[i+1:]
		}
	}
	return s, ""
}

// diffShapes compares the shape inventories of the two binaries.
func diffShapes(poc, next shapeInventory, renames renameMap) []row {
	var rows []row
	newByCmd := make(map[string]commandShape, len(next.Shapes))
	for _, s := range next.Shapes {
		newByCmd[s.Command] = s
	}
	pocByCmd := make(map[string]bool, len(poc.Shapes))
	for _, s := range poc.Shapes {
		pocByCmd[s.Command] = true
	}
	newPaths := make(map[string]map[string]shapePath)
	for _, s := range next.Shapes {
		m := make(map[string]shapePath, len(s.Paths))
		for _, p := range s.Paths {
			m[p.Path] = p
		}
		newPaths[s.Command] = m
	}
	paired := make(map[string]bool)

	for _, ps := range poc.Shapes {
		ns, ok := newByCmd[ps.Command]
		if !ok {
			rows = append(rows, row{Key: "json:" + ps.Command, Kind: kindOnlyPoC, PoC: "no shape recorded"})
			continue
		}
		key := "json:" + ps.Command
		switch {
		case ps.Error != "" && ns.Error == "":
			rows = append(rows, row{Key: key, Kind: kindOnlyPoC, PoC: ps.Error})
		case ps.Error == "" && ns.Error != "":
			rows = append(rows, row{Key: key, Kind: kindOnlyNew, New: ns.Error})
		}
		if ps.Error != "" || ns.Error != "" {
			continue
		}
		for _, pp := range ps.Paths {
			target := shapeKeyTarget(renames, ps.Command, pp.Path)
			tc, tp := splitShapeKey(target)
			np, ok := newPaths[tc][tp]
			if !ok {
				rows = append(rows, row{Key: shapeKey(ps.Command, pp.Path), Kind: kindOnlyPoC, PoC: typeList(pp.Types)})
				continue
			}
			paired[shapeKey(tc, tp)] = true
			if typeList(pp.Types) != typeList(np.Types) {
				rows = append(rows, row{Key: shapeKey(tc, tp) + " type", Kind: kindChanged, PoC: typeList(pp.Types), New: typeList(np.Types)})
			}
		}
	}
	for _, ns := range next.Shapes {
		if !pocByCmd[ns.Command] {
			rows = append(rows, row{Key: "json:" + ns.Command, Kind: kindOnlyNew, New: "no shape recorded"})
			continue
		}
		if ns.Error != "" || shapeFailed(poc, ns.Command) {
			continue
		}
		for _, np := range ns.Paths {
			if !paired[shapeKey(ns.Command, np.Path)] {
				rows = append(rows, row{Key: shapeKey(ns.Command, np.Path), Kind: kindOnlyNew, New: typeList(np.Types)})
			}
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Key < rows[j].Key })
	return rows
}

func shapeFailed(inv shapeInventory, command string) bool {
	for _, s := range inv.Shapes {
		if s.Command == command {
			return s.Error != ""
		}
	}
	return false
}

// shapeKeyTarget returns "<command>:<path>" in the new build for a PoC path.
func shapeKeyTarget(renames renameMap, command, path string) string {
	k := command + ":" + path
	if to, ok := renames[k]; ok {
		return to
	}
	return k
}
