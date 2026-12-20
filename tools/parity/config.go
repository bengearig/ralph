package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

type configInventory struct {
	BinaryVersion string      `json:"binary_version"`
	Keys          []configKey `json:"keys"`
}

// configKey records one leaf of the effective configuration. A null value
// marks a value that depends on the machine and is not compared.
type configKey struct {
	Key   string          `json:"key"`
	Type  string          `json:"type"`
	Value json.RawMessage `json:"value"`
}

// machineKeys hold values that depend on the machine or the project.
var machineKeys = map[string]bool{
	"project.name": true,
	"storage.path": true,
}

// snakeCase turns a Go field name such as BaseURL or MaxBudgetUSD into the
// YAML name base_url or max_budget_usd; the proof of concept's config show
// prints field names, the new build prints YAML names.
func snakeCase(s string) string {
	rs := []rune(s)
	var b strings.Builder
	for i, r := range rs {
		if unicode.IsUpper(r) && i > 0 {
			prev := rs[i-1]
			nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				b.WriteByte('_')
			}
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return strings.ReplaceAll(b.String(), "git_hub", "github")
}

// flattenConfig appends the leaf keys of v under path; arrays and empty
// objects are leaves.
func flattenConfig(path string, v any, machine func(string, any) bool, out *[]configKey) error {
	if m, ok := v.(map[string]any); ok && len(m) > 0 {
		for name, child := range m {
			key := snakeCase(name)
			if path != "" {
				key = path + "." + key
			}
			if err := flattenConfig(key, child, machine, out); err != nil {
				return err
			}
		}
		return nil
	}
	value := json.RawMessage("null")
	if !machine(path, v) {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		value = data
	}
	*out = append(*out, configKey{Key: path, Type: jsonType(v), Value: value})
	return nil
}

// parseConfigShow reads the output of "config show --json". Strings that
// contain one of the machine paths are treated as machine-dependent.
func parseConfigShow(data []byte, machinePaths []string) ([]configKey, error) {
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse config show output: %w", err)
	}
	machine := func(key string, v any) bool {
		if machineKeys[key] {
			return true
		}
		s, ok := v.(string)
		if !ok {
			return false
		}
		for _, p := range machinePaths {
			if p != "" && strings.Contains(s, p) {
				return true
			}
		}
		return false
	}
	keys := []configKey{}
	if err := flattenConfig("", doc, machine, &keys); err != nil {
		return nil, err
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].Key < keys[j].Key })
	for i := 1; i < len(keys); i++ {
		if keys[i].Key == keys[i-1].Key {
			return nil, fmt.Errorf("config show prints two keys that both read %q", keys[i].Key)
		}
	}
	return keys, nil
}

// collectConfig runs "config show --json" in projectDir with a minimal
// environment; parent supplies PATH.
func collectConfig(ctx context.Context, binary, projectDir string, parent []string) (configInventory, error) {
	var inv configInventory
	home, err := os.MkdirTemp("", "parity-home-")
	if err != nil {
		return inv, err
	}
	defer func() { _ = os.RemoveAll(home) }()
	abs, err := filepath.Abs(projectDir)
	if err != nil {
		return inv, err
	}
	r := runner{binary: binary, env: minimalEnv(parent, home), cwd: abs}
	inv.BinaryVersion = "unknown"
	if out, err := r.run(ctx, "version"); err == nil {
		if v := firstLine(out); v != "" {
			inv.BinaryVersion = v
		}
	}
	out, err := r.run(ctx, "--project-dir", abs, "config", "show", "--json")
	if err != nil {
		return inv, fmt.Errorf("config show --json: %w", err)
	}
	inv.Keys, err = parseConfigShow([]byte(out), []string{abs, home})
	return inv, err
}

func writeConfig(path string, inv configInventory) error {
	data, err := json.MarshalIndent(inv, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

func readConfig(path string) (configInventory, error) {
	var inv configInventory
	data, err := os.ReadFile(path)
	if err != nil {
		return inv, err
	}
	if err := json.Unmarshal(data, &inv); err != nil {
		return inv, fmt.Errorf("parse %s: %w", path, err)
	}
	return inv, nil
}

func runConfig(ctx context.Context, args []string, stderr io.Writer, environ []string) error {
	fs := newFlagSet("config", stderr)
	binary := fs.String("binary", "", "path of the binary to run")
	projectDir := fs.String("project-dir", "", "initialised project directory")
	out := fs.String("out", "", "file to write the JSON inventory to")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if *binary == "" || *projectDir == "" || *out == "" || fs.NArg() > 0 {
		return usageError{"config needs --binary, --project-dir and --out"}
	}
	inv, err := collectConfig(ctx, *binary, *projectDir, environ)
	if err != nil {
		return err
	}
	return writeConfig(*out, inv)
}

func configRowKey(key string) string { return "config:" + key }

// normalizedValue renders a value for comparison, with the built-in name
// normalisation applied to its strings.
func normalizedValue(raw json.RawMessage) string {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return normalize(string(raw))
	}
	data, err := json.Marshal(normalizeStrings(v))
	if err != nil {
		return normalize(string(raw))
	}
	return string(data)
}

func normalizeStrings(v any) any {
	switch t := v.(type) {
	case string:
		return normalize(t)
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = normalizeStrings(e)
		}
		return out
	}
	return v
}

func configSummary(k configKey) string {
	if string(k.Value) == "null" && k.Type != "null" {
		return k.Type + " (machine-dependent)"
	}
	return k.Type + " " + string(k.Value)
}

// diffConfig compares two config inventories. A rename entry maps
// "config:<key>" to "config:<new key>" (or just the new key).
func diffConfig(poc, next configInventory, renames renameMap) []row {
	var rows []row
	newKeys := make(map[string]configKey, len(next.Keys))
	for _, k := range next.Keys {
		newKeys[k.Key] = k
	}
	paired := make(map[string]bool)
	for _, pk := range poc.Keys {
		name := renames.renamed(configRowKey(pk.Key), "config:", pk.Key)
		nk, ok := newKeys[name]
		if !ok {
			rows = append(rows, row{Key: configRowKey(pk.Key), Kind: kindOnlyPoC, PoC: configSummary(pk)})
			continue
		}
		paired[name] = true
		key := configRowKey(name)
		if pk.Type != nk.Type {
			rows = append(rows, row{Key: key + " type", Kind: kindChanged, PoC: pk.Type, New: nk.Type})
			continue
		}
		if string(pk.Value) == "null" && pk.Type != "null" || string(nk.Value) == "null" && nk.Type != "null" {
			continue
		}
		if a, b := normalizedValue(pk.Value), normalizedValue(nk.Value); a != b {
			rows = append(rows, row{Key: key + " default", Kind: kindChanged, PoC: a, New: b})
		}
	}
	for _, nk := range next.Keys {
		if !paired[nk.Key] {
			rows = append(rows, row{Key: configRowKey(nk.Key), Kind: kindOnlyNew, New: configSummary(nk)})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Key < rows[j].Key })
	return rows
}
