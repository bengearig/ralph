package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const helpTimeout = 30 * time.Second

type inventory struct {
	BinaryVersion string    `json:"binary_version"`
	Commands      []command `json:"commands"`
}

type command struct {
	Path  string    `json:"path"`
	Short string    `json:"short"`
	Args  string    `json:"args"`
	Long  string    `json:"long"`
	Flags []cliFlag `json:"flags"`
}

type cliFlag struct {
	Name        string `json:"name"`
	Shorthand   string `json:"shorthand"`
	Type        string `json:"type"`
	Default     string `json:"default"`
	Scope       string `json:"scope"`
	Description string `json:"description"`
}

const (
	scopeLocal  = "local"
	scopeGlobal = "global"
)

type helpDoc struct {
	Long        string
	UsageLine   string
	Subcommands []string
	Flags       []cliFlag
}

var (
	flagLine    = regexp.MustCompile(`^  (?:-([A-Za-z0-9]), |    )--([A-Za-z0-9][A-Za-z0-9-]*)(?: (\S.*?))?(?:\s{2,}(.*))?$`)
	defaultTail = regexp.MustCompile(`\s*\(default ([^:].*)\)$`)
)

func parseHelp(text string) (helpDoc, error) {
	var doc helpDoc
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	usageAt := -1
	for i, l := range lines {
		if l == "Usage:" {
			usageAt = i
			break
		}
	}
	if usageAt < 0 {
		return doc, errors.New("no Usage: section in help")
	}
	doc.Long = strings.TrimSpace(strings.Join(lines[:usageAt], "\n"))

	section := ""
	for _, l := range lines[usageAt:] {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if l[0] != ' ' {
			if strings.HasSuffix(l, ":") {
				section = strings.TrimSuffix(l, ":")
			} else {
				section = ""
			}
			continue
		}
		switch section {
		case "Usage":
			if doc.UsageLine == "" {
				doc.UsageLine = strings.TrimSpace(l)
			}
		case "Available Commands":
			if name := strings.Fields(l)[0]; name != "help" {
				doc.Subcommands = append(doc.Subcommands, name)
			}
		case "Flags", "Global Flags":
			scope := scopeLocal
			if section == "Global Flags" {
				scope = scopeGlobal
			}
			if m := flagLine.FindStringSubmatch(l); m != nil {
				doc.Flags = append(doc.Flags, cliFlag{Shorthand: m[1], Name: m[2], Type: m[3], Scope: scope, Description: m[4]})
			} else if n := len(doc.Flags); n > 0 && doc.Flags[n-1].Scope == scope {
				doc.Flags[n-1].Description += " " + strings.TrimSpace(l)
			} else {
				return doc, fmt.Errorf("unrecognised flag line %q", l)
			}
		}
	}
	if doc.UsageLine == "" {
		return doc, errors.New("empty Usage: section in help")
	}
	for i := range doc.Flags {
		f := &doc.Flags[i]
		f.Description = strings.TrimSpace(f.Description)
		if m := defaultTail.FindStringSubmatch(f.Description); m != nil {
			f.Default = normalizeDefault(m[1])
			f.Description = strings.TrimSpace(strings.TrimSuffix(f.Description, m[0]))
		}
		if f.Type == "" {
			f.Type = "bool"
		}
	}
	return doc, nil
}

func normalizeDefault(s string) string {
	s = strings.TrimSpace(s)
	if s == "[]" {
		return ""
	}
	if u, err := strconv.Unquote(s); err == nil {
		return u
	}
	return s
}

// usageArgs returns the words after the command path on the usage line,
// without the [flags] and [command] markers.
func usageArgs(usage, path string) (string, error) {
	words := strings.Fields(usage)
	pathWords := strings.Fields(path)
	if len(words) < 1+len(pathWords) {
		return "", fmt.Errorf("usage line %q is shorter than the command path", usage)
	}
	for i, w := range pathWords {
		if words[1+i] != w {
			return "", fmt.Errorf("usage line %q does not match the command path", usage)
		}
	}
	var args []string
	for _, w := range words[1+len(pathWords):] {
		if w != "[flags]" && w != "[command]" {
			args = append(args, w)
		}
	}
	return strings.Join(args, " "), nil
}

// minimalEnv keeps only PATH from the parent environment so that no user
// configuration, including RALPH_ variables, reaches the binary.
func minimalEnv(parent []string, home string) []string {
	env := []string{"HOME=" + home}
	for _, kv := range parent {
		if strings.HasPrefix(kv, "PATH=") {
			env = append(env, kv)
		}
	}
	return env
}

type runner struct {
	binary string
	env    []string
	cwd    string
}

func (r runner) run(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, helpTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.binary, args...)
	cmd.Dir = r.cwd
	cmd.Env = r.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("%w: %s", err, msg)
		}
		return "", err
	}
	return stdout.String(), nil
}

func displayPath(path string) string {
	if path == "" {
		return "<root>"
	}
	return path
}

// collectInventory inventories binary from an empty directory with a
// temporary HOME; parent supplies PATH.
func collectInventory(ctx context.Context, binary string, parent []string) (inventory, error) {
	var inv inventory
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
	inv.BinaryVersion = "unknown"
	if out, err := r.run(ctx, "version"); err == nil {
		if first, _, _ := strings.Cut(strings.TrimSpace(out), "\n"); first != "" {
			inv.BinaryVersion = strings.TrimSpace(first)
		}
	}

	var visit func(path string) error
	visit = func(path string) error {
		args := append(strings.Fields(path), "--help")
		out, err := r.run(ctx, args...)
		if err != nil {
			return fmt.Errorf("command %q: run %s: %w", displayPath(path), strings.Join(args, " "), err)
		}
		doc, err := parseHelp(out)
		if err != nil {
			return fmt.Errorf("command %q: parse help: %w", displayPath(path), err)
		}
		cargs, err := usageArgs(doc.UsageLine, path)
		if err != nil {
			return fmt.Errorf("command %q: %w", displayPath(path), err)
		}
		short, _, _ := strings.Cut(doc.Long, "\n")
		inv.Commands = append(inv.Commands, command{Path: path, Short: short, Args: cargs, Long: doc.Long, Flags: orEmpty(doc.Flags)})
		for _, sub := range doc.Subcommands {
			next := sub
			if path != "" {
				next = path + " " + sub
			}
			if err := visit(next); err != nil {
				return err
			}
		}
		return nil
	}
	if err := visit(""); err != nil {
		return inventory{}, err
	}
	sort.Slice(inv.Commands, func(i, j int) bool { return inv.Commands[i].Path < inv.Commands[j].Path })
	return inv, nil
}

func writeInventory(path string, inv inventory) error {
	data, err := json.MarshalIndent(inv, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

func readInventory(path string) (inventory, error) {
	var inv inventory
	data, err := os.ReadFile(path)
	if err != nil {
		return inv, err
	}
	if err := json.Unmarshal(data, &inv); err != nil {
		return inv, fmt.Errorf("parse %s: %w", path, err)
	}
	return inv, nil
}

func orEmpty(f []cliFlag) []cliFlag {
	if f == nil {
		return []cliFlag{}
	}
	return f
}
