// Package config loads and validates ralph's layered configuration.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"text/template"
	"time"
	"unicode"

	"github.com/bengearig/ralph/internal/names"
)

const minChunkChars = 100

// Values of init.update.
const (
	InitUpdateAuto   = "auto"
	InitUpdateManual = "manual"
)

// Values of git.stale_base.
const (
	StaleBaseRefuse = "refuse"
	StaleBaseSync   = "sync"
)

var (
	logLevels  = []string{"debug", "info", "warn", "error"}
	logFormats = []string{"text", "json"}

	embeddingProviders = []string{"ollama", "none"}
	initUpdates        = []string{InitUpdateAuto, InitUpdateManual}
	staleBases         = []string{StaleBaseRefuse, StaleBaseSync}
)

// Config is the effective configuration.
type Config struct {
	Log     LogConfig     `koanf:"log" json:"log"`
	Project ProjectConfig `koanf:"project" json:"project"`
	Storage StorageConfig `koanf:"storage" json:"storage"`
	Loop    LoopConfig    `koanf:"loop" json:"loop"`
	Receive ReceiveConfig `koanf:"receive" json:"receive"`
	Git     GitConfig     `koanf:"git" json:"git"`
	Harness HarnessConfig `koanf:"harness" json:"harness"`
	Init    InitConfig    `koanf:"init" json:"init"`
	Import  ImportConfig  `koanf:"import" json:"import"`

	Embeddings EmbeddingsConfig `koanf:"embeddings" json:"embeddings"`
	Search     SearchConfig     `koanf:"search" json:"search"`
}

// GitConfig controls how ralph names branches and commits and talks to git.
type GitConfig struct {
	BranchTemplate string `koanf:"branch_template" json:"branch_template"`
	CommitTemplate string `koanf:"commit_template" json:"commit_template"`
	CommitTrailer  bool   `koanf:"commit_trailer" json:"commit_trailer"`
	Remote         string `koanf:"remote" json:"remote"`
	StaleBase      string `koanf:"stale_base" json:"stale_base"`
}

// ImportConfig controls ralph import.
type ImportConfig struct {
	MaxFileBytes int `koanf:"max_file_bytes" json:"max_file_bytes"`
}

// HarnessConfig selects the agent harness.
type HarnessConfig struct {
	Default string `koanf:"default" json:"default"`
}

// InitConfig controls ralph init.
type InitConfig struct {
	Update string   `koanf:"update" json:"update"`
	Ignore []string `koanf:"ignore" json:"ignore"`
}

// SearchConfig controls search.
type SearchConfig struct {
	Limit int `koanf:"limit" json:"limit"`
}

// EmbeddingsConfig controls how entity text is embedded for search.
type EmbeddingsConfig struct {
	Provider string        `koanf:"provider" json:"provider"`
	Timeout  time.Duration `koanf:"timeout" json:"timeout"`
	Chunk    ChunkConfig   `koanf:"chunk" json:"chunk"`
	Ollama   OllamaConfig  `koanf:"ollama" json:"ollama"`
}

// OllamaConfig locates the Ollama server and model used when the provider is
// ollama.
type OllamaConfig struct {
	BaseURL        string `koanf:"base_url" json:"base_url"`
	Model          string `koanf:"model" json:"model"`
	QueryPrefix    string `koanf:"query_prefix" json:"query_prefix"`
	DocumentPrefix string `koanf:"document_prefix" json:"document_prefix"`
}

// ChunkConfig sizes the pieces entity text is split into.
type ChunkConfig struct {
	MaxChars     int `koanf:"max_chars" json:"max_chars"`
	OverlapChars int `koanf:"overlap_chars" json:"overlap_chars"`
}

// ReceiveConfig controls the Receive workflow.
type ReceiveConfig struct {
	ConfirmOutline bool `koanf:"confirm_outline" json:"confirm_outline"`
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
	checkTemplate := func(key, value string) {
		if strings.TrimSpace(value) == "" {
			errs = append(errs, fmt.Errorf("%s: must not be blank", key))
		} else if _, err := template.New(key).Option("missingkey=error").Parse(value); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", key, err))
		}
	}
	checkTemplate("git.branch_template", c.Git.BranchTemplate)
	checkTemplate("git.commit_template", c.Git.CommitTemplate)
	if c.Git.Remote == "" || strings.IndexFunc(c.Git.Remote, unicode.IsSpace) >= 0 {
		errs = append(errs, fmt.Errorf("git.remote: %q is not valid; it must be non-blank and contain no whitespace", c.Git.Remote))
	}
	check("git.stale_base", c.Git.StaleBase, staleBases)
	if c.Embeddings.Chunk.MaxChars < minChunkChars {
		errs = append(errs, fmt.Errorf("embeddings.chunk.max_chars: %d is not valid; it must be at least %d", c.Embeddings.Chunk.MaxChars, minChunkChars))
	}
	if o := c.Embeddings.Chunk.OverlapChars; o < 0 || o >= c.Embeddings.Chunk.MaxChars {
		errs = append(errs, fmt.Errorf("embeddings.chunk.overlap_chars: %d is not valid; it must be at least 0 and less than embeddings.chunk.max_chars (%d)", o, c.Embeddings.Chunk.MaxChars))
	}
	check("embeddings.provider", c.Embeddings.Provider, embeddingProviders)
	if c.Embeddings.Timeout <= 0 {
		errs = append(errs, fmt.Errorf("embeddings.timeout: %s is not valid; it must be positive", c.Embeddings.Timeout))
	}
	if c.Embeddings.Provider == "ollama" {
		if u, err := url.Parse(c.Embeddings.Ollama.BaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			errs = append(errs, fmt.Errorf("embeddings.ollama.base_url: %q is not valid; it must be an http or https URL with a host", c.Embeddings.Ollama.BaseURL))
		}
		if strings.TrimSpace(c.Embeddings.Ollama.Model) == "" {
			errs = append(errs, errors.New("embeddings.ollama.model: must not be blank"))
		}
	}
	if strings.TrimSpace(c.Harness.Default) == "" {
		errs = append(errs, errors.New("harness.default: must not be blank"))
	}
	check("init.update", c.Init.Update, initUpdates)
	for _, p := range c.Init.Ignore {
		if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, `\`) || slices.Contains(strings.Split(p, "/"), "..") {
			errs = append(errs, fmt.Errorf("init.ignore: %q must be a non-empty, slash-separated path relative to the project root and must not contain '..'", p))
		}
	}
	if c.Search.Limit < 1 {
		errs = append(errs, fmt.Errorf("search.limit: %d is not valid; it must be at least 1", c.Search.Limit))
	}
	if c.Import.MaxFileBytes < 1 {
		errs = append(errs, fmt.Errorf("import.max_file_bytes: %d is not valid; it must be at least 1", c.Import.MaxFileBytes))
	}
	return errors.Join(errs...)
}
