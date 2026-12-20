// Package harness abstracts the agent harness (such as Claude Code) that
// ralph wires into projects. Installers register themselves by config name.
package harness

import (
	"fmt"
	"sort"
	"sync"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/names"
)

// Change records what an Installer did to one file.
type Change struct {
	Path   string `json:"path"`
	Action string `json:"action"`
	Note   string `json:"note,omitempty"`
}

// Change actions.
const (
	Created   = "created"
	Updated   = "updated"
	Unchanged = "unchanged"
	Skipped   = "skipped"
)

// InstallOptions controls project wiring.
type InstallOptions struct {
	// RalphCommand is how the harness launches ralph; empty means names.Binary.
	RalphCommand string
	// Force overwrites files the user may have customized.
	Force bool
	// DryRun returns the changes a real run would make without writing any
	// file or creating any directory.
	DryRun bool
	// KeepMCPCommand treats an existing MCP entry of type stdio with args
	// ["mcp"] as current whatever its command is.
	KeepMCPCommand bool
	// Ignore lists project-relative, slash-separated paths the installer
	// leaves alone; each is reported unchanged.
	Ignore []string
}

// Command returns the command to register, applying the default.
func (o InstallOptions) Command() string {
	if o.RalphCommand == "" {
		return names.Binary
	}
	return o.RalphCommand
}

// Installer wires a harness into a project so interactive sessions can use
// ralph.
type Installer interface {
	Install(root string, opts InstallOptions) ([]Change, error)
}

// InstallerFactory builds an installer from configuration.
type InstallerFactory func(cfg *config.Config) (Installer, error)

var (
	mu         sync.RWMutex
	installers = map[string]InstallerFactory{}
)

// RegisterInstaller makes an installer available under name. It panics on a
// duplicate name, which is a programming error.
func RegisterInstaller(name string, f InstallerFactory) {
	mu.Lock()
	defer mu.Unlock()
	if _, dup := installers[name]; dup {
		panic("harness: duplicate installer registration of " + name)
	}
	installers[name] = f
}

// ReplaceInstaller swaps the factory registered under name. It exists for
// tests that need an installer built differently; it panics if name is not
// registered.
func ReplaceInstaller(name string, f InstallerFactory) {
	mu.Lock()
	defer mu.Unlock()
	if _, ok := installers[name]; !ok {
		panic("harness: replacing unregistered installer " + name)
	}
	installers[name] = f
}

// NewInstaller builds the named installer.
func NewInstaller(name string, cfg *config.Config) (Installer, error) {
	mu.RLock()
	f, ok := installers[name]
	mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("unknown harness %q (registered: %v)", name, InstallerNames())
	}
	return f(cfg)
}

// InstallerNames lists the registered installers, sorted.
func InstallerNames() []string {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]string, 0, len(installers))
	for n := range installers {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
