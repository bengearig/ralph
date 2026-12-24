package config

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/go-viper/mapstructure/v2"
	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/providers/env/v2"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/providers/posflag"
	"github.com/knadh/koanf/v2"
	"github.com/spf13/pflag"

	"github.com/bengearig/ralph/internal/names"
)

//go:embed defaults.yaml
var defaultsYAML []byte

const (
	// EnvPrefix marks environment variables that map onto settings.
	EnvPrefix = "RALPH_"
	// EnvNestingSeparator stands for a dot in a setting key, since single
	// underscores already appear inside key names.
	EnvNestingSeparator = "__"
	delim               = "."
	fileName            = "config.yaml"
)

// notGlobal are the settings the global file may not hold, as they would apply
// to every project on the machine.
var notGlobal = []string{"remote.url"}

// FlagKeys maps flag names to the setting keys they override.
var FlagKeys = map[string]string{
	"log-level": "log.level",
	"listen":    "server.listen",
}

// Sources lists where configuration is read from. An empty file path, a nil
// Environ, or nil Flags skips that layer.
type Sources struct {
	GlobalFile  string
	ProjectFile string
	// ExtraFile must exist when set, because it was asked for explicitly.
	ExtraFile string
	Environ   []string
	Flags     *pflag.FlagSet
}

// Layer describes one configuration source and whether it contributed.
type Layer struct {
	Name    string `json:"name"`
	Path    string `json:"path,omitempty"`
	Present bool   `json:"present"`
}

// Loaded is a validated configuration with the provenance of its layers.
type Loaded struct {
	Config *Config
	Layers []Layer
	k      *koanf.Koanf
}

// GlobalPath returns the user-level config file inside configDir.
func GlobalPath(configDir string) string {
	return filepath.Join(configDir, names.GlobalDir, fileName)
}

// ProjectPath returns the project config file inside projectDir.
func ProjectPath(projectDir string) string {
	return filepath.Join(projectDir, names.ProjectDir, fileName)
}

// EnvVar returns the environment variable that overrides a setting key.
func EnvVar(key string) string {
	return EnvPrefix + strings.ToUpper(strings.ReplaceAll(key, delim, EnvNestingSeparator))
}

// YAML renders the effective merged settings.
func (l *Loaded) YAML() ([]byte, error) {
	return l.k.Marshal(yaml.Parser())
}

// Load merges defaults, the global, project, and extra files, the
// environment, and flags, lowest to highest, then validates the result.
func Load(src Sources) (*Loaded, error) {
	k := koanf.New(delim)
	defaults, err := yaml.Parser().Unmarshal(defaultsYAML)
	if err != nil {
		return nil, fmt.Errorf("parsing built-in defaults: %w", err)
	}
	if err := k.Load(confmap.Provider(defaults, ""), nil); err != nil {
		return nil, fmt.Errorf("loading built-in defaults: %w", err)
	}
	known := make(map[string]bool)
	for _, key := range k.Keys() {
		known[key] = true
	}

	l := &Loaded{k: k, Layers: []Layer{{Name: "defaults", Present: true}}}

	files := []struct {
		name, path string
		required   bool
		refused    []string
	}{
		{"global", src.GlobalFile, false, notGlobal},
		{"project", src.ProjectFile, false, nil},
		{"extra", src.ExtraFile, true, nil},
	}
	for _, f := range files {
		if f.path == "" {
			continue
		}
		present, err := loadFile(k, f.path, f.required, known, f.refused)
		if err != nil {
			return nil, fmt.Errorf("%s config: %w", f.name, err)
		}
		l.Layers = append(l.Layers, Layer{Name: f.name, Path: f.path, Present: present})
	}

	if src.Environ != nil {
		p := env.Provider(delim, env.Opt{
			Prefix:      EnvPrefix,
			EnvironFunc: func() []string { return src.Environ },
			TransformFunc: func(name, value string) (string, any) {
				key := envKey(name)
				if !known[key] {
					return "", nil
				}
				return key, value
			},
		})
		if err := k.Load(p, nil); err != nil {
			return nil, fmt.Errorf("environment config: %w", err)
		}
		l.Layers = append(l.Layers, Layer{Name: "environment", Present: envContributes(src.Environ, known)})
	}

	if src.Flags != nil {
		changed := false
		p := posflag.ProviderWithFlag(src.Flags, delim, k, func(f *pflag.Flag) (string, any) {
			key, ok := FlagKeys[f.Name]
			if !ok || !f.Changed {
				return "", nil
			}
			changed = true
			return key, posflag.FlagVal(src.Flags, f)
		})
		if err := k.Load(p, nil); err != nil {
			return nil, fmt.Errorf("flag config: %w", err)
		}
		l.Layers = append(l.Layers, Layer{Name: "flags", Present: changed})
	}

	var cfg Config
	dc := &mapstructure.DecoderConfig{
		ErrorUnused:      true,
		WeaklyTypedInput: true,
		DecodeHook: mapstructure.ComposeDecodeHookFunc(
			mapstructure.StringToTimeDurationHookFunc(),
			mapstructure.StringToWeakSliceHookFunc(","),
		),
	}
	if err := k.UnmarshalWithConf("", &cfg, koanf.UnmarshalConf{Tag: "koanf", DecoderConfig: dc}); err != nil {
		return nil, fmt.Errorf("decoding config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config:\n%w", err)
	}
	l.Config = &cfg
	return l, nil
}

func loadFile(k *koanf.Koanf, path string, required bool, known map[string]bool, refused []string) (bool, error) {
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist) && !required:
		return false, nil
	case err != nil:
		return false, err
	case info.IsDir():
		return false, fmt.Errorf("%s is a directory", path)
	}
	one := koanf.New(delim)
	if err := one.Load(file.Provider(path), yaml.Parser()); err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	keys := one.Keys()
	slices.Sort(keys)
	var bad []error
	for _, key := range keys {
		if !known[key] && !strings.HasPrefix(key, statusMapKey+delim) {
			bad = append(bad, fmt.Errorf("%s: unknown setting %q", path, key))
		}
	}
	for _, key := range refused {
		if one.Exists(key) {
			bad = append(bad, fmt.Errorf("%s: %s cannot be set in this file; set it in the project's config", path, key))
		}
	}
	if err := errors.Join(bad...); err != nil {
		return false, err
	}
	if err := k.Merge(one); err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	return true, nil
}

func envKey(name string) string {
	key := strings.ToLower(strings.TrimPrefix(name, EnvPrefix))
	return strings.ReplaceAll(key, strings.ToLower(EnvNestingSeparator), delim)
}

func envContributes(environ []string, known map[string]bool) bool {
	for _, kv := range environ {
		name, _, ok := strings.Cut(kv, "=")
		if ok && strings.HasPrefix(name, EnvPrefix) && known[envKey(name)] {
			return true
		}
	}
	return false
}
