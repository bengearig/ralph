package config

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/names"
)

func TestValidateReportsEveryProblem(t *testing.T) {
	t.Parallel()
	c := &Config{Log: LogConfig{Level: "loud", Format: "xml"}}
	err := c.Validate()
	if err == nil {
		t.Fatal("expected an error")
	}
	msg := err.Error()
	for _, want := range []string{
		"log.level", `"loud"`, "debug, info, warn, error",
		"log.format", `"xml"`, "text, json",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q lacks %q", msg, want)
		}
	}
	if lines := strings.Split(msg, "\n"); len(lines) != 2 {
		t.Errorf("want one problem per line, got %q", lines)
	}
}

func TestValidateAcceptsDefaults(t *testing.T) {
	t.Parallel()
	c := &Config{Log: LogConfig{Level: "info", Format: "text"}}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestStoragePath(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(string(filepath.Separator), "work", "proj")
	abs := filepath.Join(string(filepath.Separator), "var", "ralph.db")
	tests := []struct {
		name, path, want string
	}{
		{"empty", "", filepath.Join(dir, names.ProjectDir, "ralph.db")},
		{"relative", "data/plan.db", filepath.Join(dir, "data", "plan.db")},
		{"absolute", abs, abs},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := &Config{Storage: StorageConfig{Path: tc.path}}
			if got := StoragePath(dir, c); got != tc.want {
				t.Errorf("StoragePath(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}
