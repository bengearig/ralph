package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// builtinRenames lists the deliberate name differences between the proof of
// concept and the new build; longer names come first so they win.
var builtinRenames = [][2]string{
	{".ralph-next/", ".ralph/"},
	{"ralph-next", "ralph"},
}

func normalize(s string) string {
	for _, r := range builtinRenames {
		s = strings.ReplaceAll(s, r[0], r[1])
	}
	return strings.Join(strings.Fields(s), " ")
}

// renameMap holds intentional renames: a PoC command path maps to the new
// path, and "<path> --<flag>" maps to "<new path> --<new flag>".
type renameMap map[string]string

func loadRenameMap(path string) (renameMap, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m renameMap
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return m, nil
}

func (m renameMap) command(path string) string {
	if to, ok := m[path]; ok {
		return to
	}
	return path
}

// flag returns the new flag name for a PoC flag, or its own name when it was
// not renamed.
func (m renameMap) flag(path, name string) string {
	to, ok := m[path+" --"+name]
	if !ok {
		return name
	}
	if _, after, found := strings.Cut(to, " --"); found {
		return after
	}
	return strings.TrimPrefix(to, "--")
}
