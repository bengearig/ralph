package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type installInventory struct {
	BinaryVersion string          `json:"binary_version"`
	Paths         []string        `json:"paths"`
	Workflows     []string        `json:"workflows"`
	Servers       []installServer `json:"servers"`
	Permissions   []string        `json:"permissions"`
	Markers       []string        `json:"markers"`
}

type installServer struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

const workflowDir = ".claude/commands/"

var markerLine = regexp.MustCompile(`^<!--.*-->$`)

// snapshotDir maps every file below root, except under .git, to a digest of
// its content; keys are slash-separated paths relative to root.
func snapshotDir(root string) (map[string]string, error) {
	snap := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == ".git" && d.IsDir() {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		snap[filepath.ToSlash(rel)] = fmt.Sprintf("%x", sha256.Sum256(data))
		return nil
	})
	return snap, err
}

func changedPaths(before, after map[string]string) []string {
	paths := []string{}
	for p, sum := range after {
		if old, ok := before[p]; !ok || old != sum {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	return paths
}

// runInit runs "<binary> init" in dir, with --json when its help lists it.
// Only the files it leaves behind are inventoried, so its output is not read.
func runInit(ctx context.Context, r runner) error {
	args := []string{"init"}
	if help, err := r.run(ctx, "init", "--help"); err == nil && strings.Contains(help, "--json") {
		args = append(args, "--json")
	}
	if _, err := r.run(ctx, args...); err != nil {
		return fmt.Errorf("%s: %w", strings.Join(args, " "), err)
	}
	return nil
}

func readJSONFile(dir, name string, v any) (bool, error) {
	data, err := os.ReadFile(filepath.Join(dir, name))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return false, fmt.Errorf("parse %s: %w", name, err)
	}
	return true, nil
}

// describeInstall records what the integration registered in dir.
func describeInstall(dir string, paths []string) (installInventory, error) {
	inv := installInventory{Paths: paths, Workflows: []string{}, Servers: []installServer{}, Permissions: []string{}, Markers: []string{}}
	for _, p := range paths {
		if rest, ok := strings.CutPrefix(p, workflowDir); ok {
			inv.Workflows = append(inv.Workflows, rest)
		}
	}

	var mcpFile struct {
		Servers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if _, err := readJSONFile(dir, ".mcp.json", &mcpFile); err != nil {
		return inv, err
	}
	for name, s := range mcpFile.Servers {
		args := s.Args
		if args == nil {
			args = []string{}
		}
		inv.Servers = append(inv.Servers, installServer{Name: name, Command: s.Command, Args: args})
	}
	sort.Slice(inv.Servers, func(i, j int) bool { return inv.Servers[i].Name < inv.Servers[j].Name })

	var settings struct {
		Permissions struct {
			Allow []string `json:"allow"`
		} `json:"permissions"`
	}
	if _, err := readJSONFile(dir, ".claude/settings.json", &settings); err != nil {
		return inv, err
	}
	inv.Permissions = append(inv.Permissions, settings.Permissions.Allow...)
	sort.Strings(inv.Permissions)

	md, err := os.ReadFile(filepath.Join(dir, "CLAUDE.md"))
	if err != nil && !os.IsNotExist(err) {
		return inv, err
	}
	for _, l := range strings.Split(string(md), "\n") {
		if l = strings.TrimSpace(l); markerLine.MatchString(l) {
			inv.Markers = append(inv.Markers, l)
		}
	}
	return inv, nil
}

// collectInstall runs init in a fresh git repository and records what it
// created or changed; parent supplies PATH.
func collectInstall(ctx context.Context, binary string, parent []string) (installInventory, error) {
	var inv installInventory
	dir, err := os.MkdirTemp("", "parity-install-")
	if err != nil {
		return inv, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	home, err := os.MkdirTemp("", "parity-home-")
	if err != nil {
		return inv, err
	}
	defer func() { _ = os.RemoveAll(home) }()

	r := runner{binary: binary, env: minimalEnv(parent, home), cwd: dir}
	version := "unknown"
	if out, err := r.run(ctx, "version"); err == nil {
		if v := firstLine(out); v != "" {
			version = v
		}
	}
	git := exec.CommandContext(ctx, "git", "init", "-q")
	git.Dir = dir
	git.Env = r.env
	if out, err := git.CombinedOutput(); err != nil {
		return inv, fmt.Errorf("git init: %w: %s", err, bytes.TrimSpace(out))
	}
	before, err := snapshotDir(dir)
	if err != nil {
		return inv, err
	}
	if err := runInit(ctx, r); err != nil {
		return inv, err
	}
	after, err := snapshotDir(dir)
	if err != nil {
		return inv, err
	}
	inv, err = describeInstall(dir, changedPaths(before, after))
	inv.BinaryVersion = version
	return inv, err
}

func writeInstall(path string, inv installInventory) error {
	data, err := json.MarshalIndent(inv, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

func readInstall(path string) (installInventory, error) {
	var inv installInventory
	data, err := os.ReadFile(path)
	if err != nil {
		return inv, err
	}
	if err := json.Unmarshal(data, &inv); err != nil {
		return inv, fmt.Errorf("parse %s: %w", path, err)
	}
	return inv, nil
}

func runInstall(ctx context.Context, args []string, stderr io.Writer, environ []string) error {
	flags := newFlagSet("install", stderr)
	binary := flags.String("binary", "", "path of the binary to run")
	out := flags.String("out", "", "file to write the JSON inventory to")
	if err := flags.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if *binary == "" || *out == "" || flags.NArg() > 0 {
		return usageError{"install needs --binary and --out"}
	}
	inv, err := collectInstall(ctx, *binary, environ)
	if err != nil {
		return err
	}
	return writeInstall(*out, inv)
}
