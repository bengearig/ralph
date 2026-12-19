// Package config loads and validates ralph's layered configuration.
package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/names"
)

var (
	logLevels  = []string{"debug", "info", "warn", "error"}
	logFormats = []string{"text", "json"}
)

// Config is the effective configuration.
type Config struct {
	Log     LogConfig     `koanf:"log" json:"log"`
	Project ProjectConfig `koanf:"project" json:"project"`
	Storage StorageConfig `koanf:"storage" json:"storage"`
	Loop    LoopConfig    `koanf:"loop" json:"loop"`
}

// LoopConfig controls the loop.
type LoopConfig struct {
	StallThreshold int `koanf:"stall_threshold" json:"stall_threshold"`
}

// ProjectConfig names the project.
type ProjectConfig struct {
	Name string `koanf:"name" json:"name"`
}

// ProjectName returns the configured project name, trimmed, or the base name
// of projectDir when it is empty.
func (c *Config) ProjectName(projectDir string) string {
	if n := strings.TrimSpace(c.Project.Name); n != "" {
		return n
	}
	return filepath.Base(projectDir)
}

// StorageConfig locates the database.
type StorageConfig struct {
	Path string `koanf:"path" json:"path"`
}

// StoragePath returns the database file: the default inside the project's
// state directory when unset, else the configured path joined to projectDir
// when relative.
func StoragePath(projectDir string, c *Config) string {
	switch p := c.Storage.Path; {
	case p == "":
		return filepath.Join(projectDir, names.ProjectDir, "ralph.db")
	case filepath.IsAbs(p):
		return p
	default:
		return filepath.Join(projectDir, p)
	}
}

// LogConfig controls logging.
type LogConfig struct {
	Level  string `koanf:"level" json:"level"`
	Format string `koanf:"format" json:"format"`
}

// Validate reports every invalid setting at once, one per line.
func (c *Config) Validate() error {
	var errs []error
	check := func(key, value string, allowed []string) {
		if !slices.Contains(allowed, value) {
			errs = append(errs, fmt.Errorf("%s: %q is not valid; allowed values: %s", key, value, strings.Join(allowed, ", ")))
		}
	}
	check("log.level", c.Log.Level, logLevels)
	check("log.format", c.Log.Format, logFormats)
	if c.Loop.StallThreshold < 0 {
		errs = append(errs, fmt.Errorf("loop.stall_threshold: %d is not valid; it must not be negative", c.Loop.StallThreshold))
	}
	return errors.Join(errs...)
}
