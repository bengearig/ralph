// Package config loads and validates ralph's layered configuration.
package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

var (
	logLevels  = []string{"debug", "info", "warn", "error"}
	logFormats = []string{"text", "json"}
)

// Config is the effective configuration.
type Config struct {
	Log LogConfig `koanf:"log" json:"log"`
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
	return errors.Join(errs...)
}
