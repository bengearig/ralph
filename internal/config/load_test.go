package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/spf13/pflag"

	"github.com/bengearig/ralph/internal/names"
)

func writeFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func levelFlags(t *testing.T, args ...string) *pflag.FlagSet {
	t.Helper()
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	fs.String("log-level", "", "")
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	return fs
}

func layerNames(l *Loaded) []string {
	var out []string
	for _, layer := range l.Layers {
		if layer.Present {
			out = append(out, layer.Name)
		}
	}
	return out
}

func TestLoadDefaults(t *testing.T) {
	t.Parallel()
	l, err := Load(Sources{})
	if err != nil {
		t.Fatal(err)
	}
	if l.Config.Log.Level != "info" || l.Config.Log.Format != "text" || l.Config.Storage.Path != "" {
		t.Errorf("got %+v", l.Config.Log)
	}
	if len(l.Layers) != 1 || l.Layers[0].Name != "defaults" || !l.Layers[0].Present {
		t.Errorf("layers = %+v", l.Layers)
	}
}

func TestLoadPrecedence(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	global := writeFile(t, dir, "global.yaml", "log:\n  level: warn\n")
	project := writeFile(t, dir, "project.yaml", "log:\n  level: error\n")
	extra := writeFile(t, dir, "extra.yaml", "log:\n  level: debug\n")
	environ := []string{"RALPH_LOG__LEVEL=info"}

	steps := []struct {
		name  string
		src   Sources
		level string
		want  []string
	}{
		{"global", Sources{GlobalFile: global}, "warn", []string{"defaults", "global"}},
		{"project", Sources{GlobalFile: global, ProjectFile: project}, "error", []string{"defaults", "global", "project"}},
		{"extra", Sources{GlobalFile: global, ProjectFile: project, ExtraFile: extra}, "debug", []string{"defaults", "global", "project", "extra"}},
		{"environment", Sources{GlobalFile: global, ProjectFile: project, ExtraFile: extra, Environ: environ}, "info", []string{"defaults", "global", "project", "extra", "environment"}},
		{"flags", Sources{GlobalFile: global, ProjectFile: project, ExtraFile: extra, Environ: environ, Flags: levelFlags(t, "--log-level=warn")}, "warn", []string{"defaults", "global", "project", "extra", "environment", "flags"}},
	}
	for _, s := range steps {
		l, err := Load(s.src)
		if err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if l.Config.Log.Level != s.level {
			t.Errorf("%s: level = %q, want %q", s.name, l.Config.Log.Level, s.level)
		}
		if got := layerNames(l); strings.Join(got, ",") != strings.Join(s.want, ",") {
			t.Errorf("%s: layers = %v, want %v", s.name, got, s.want)
		}
	}
}

func TestLoadIgnoresLoopSessionMarker(t *testing.T) {
	t.Parallel()
	l, err := Load(Sources{Environ: []string{names.LoopSessionEnv + "=milestone:M-1@/tmp/ralph.db"}})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := Load(Sources{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(l.Config, plain.Config) {
		t.Errorf("config = %+v, want the defaults", l.Config)
	}
	if env := l.Layers[len(l.Layers)-1]; env.Name != "environment" || env.Present {
		t.Errorf("layer = %+v, want an environment layer that contributed nothing", env)
	}
}

func TestLoadMissingOptionalFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	global := filepath.Join(dir, "no-global.yaml")
	project := filepath.Join(dir, "no-project.yaml")
	l, err := Load(Sources{GlobalFile: global, ProjectFile: project})
	if err != nil {
		t.Fatal(err)
	}
	want := []Layer{{"defaults", "", true}, {"global", global, false}, {"project", project, false}}
	if len(l.Layers) != len(want) {
		t.Fatalf("layers = %+v", l.Layers)
	}
	for i, w := range want {
		if l.Layers[i] != w {
			t.Errorf("layer %d = %+v, want %+v", i, l.Layers[i], w)
		}
	}
}

func TestLoadExtraFileMustExist(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "missing.yaml")
	_, err := Load(Sources{ExtraFile: missing})
	if err == nil || !strings.Contains(err.Error(), missing) {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadDirectoryIsError(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name, src := range map[string]Sources{
		"global":  {GlobalFile: dir},
		"project": {ProjectFile: dir},
		"extra":   {ExtraFile: dir},
	} {
		_, err := Load(src)
		if err == nil || !strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), "directory") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestLoadRejectsUnknownSetting(t *testing.T) {
	t.Parallel()
	for body, key := range map[string]string{
		"bogus: 1\n":        "bogus",
		"log: {nope: 1}\n":  "log.nope",
		"log: {level: x}\n": "",
	} {
		path := writeFile(t, t.TempDir(), "config.yaml", body)
		_, err := Load(Sources{ProjectFile: path})
		if err == nil {
			t.Errorf("%q: expected an error", body)
			continue
		}
		if key == "" {
			continue
		}
		want := path + `: unknown setting "` + key + `"`
		if !strings.HasPrefix(err.Error(), "project config: ") || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want %q", body, err, want)
		}
	}
}

func TestLoadInvalidValueIsWrapped(t *testing.T) {
	t.Parallel()
	_, err := Load(Sources{Environ: []string{"RALPH_LOG__LEVEL=loud"}})
	if err == nil || !strings.HasPrefix(err.Error(), "invalid config:\nlog.level") {
		t.Fatalf("err = %v", err)
	}
}

func TestEnvOverridesAndIgnoresUnknownNames(t *testing.T) {
	t.Parallel()
	l, err := Load(Sources{Environ: []string{
		"RALPH_LOG__LEVEL=debug", "RALPH_SOME_TOKEN=x", "RALPH_LOG__NOPE=1", "OTHER=1",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if l.Config.Log.Level != "debug" {
		t.Errorf("level = %q", l.Config.Log.Level)
	}
	out, err := l.YAML()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "nope") || strings.Contains(string(out), "some") {
		t.Errorf("unknown names leaked:\n%s", out)
	}
}

func TestFlagsOnlyWhenChanged(t *testing.T) {
	t.Parallel()
	environ := []string{"RALPH_LOG__LEVEL=error"}
	l, err := Load(Sources{Environ: environ, Flags: levelFlags(t)})
	if err != nil {
		t.Fatal(err)
	}
	if l.Config.Log.Level != "error" {
		t.Errorf("unchanged flag overrode: %q", l.Config.Log.Level)
	}
	if last := l.Layers[len(l.Layers)-1]; last.Name != "flags" || last.Present {
		t.Errorf("flags layer = %+v", last)
	}
	l, err = Load(Sources{Environ: environ, Flags: levelFlags(t, "--log-level", "debug")})
	if err != nil {
		t.Fatal(err)
	}
	if l.Config.Log.Level != "debug" {
		t.Errorf("changed flag lost: %q", l.Config.Log.Level)
	}
}

func TestYAMLRendersEffectiveConfig(t *testing.T) {
	t.Parallel()
	l, err := Load(Sources{Environ: []string{"RALPH_LOG__FORMAT=json"}})
	if err != nil {
		t.Fatal(err)
	}
	out, err := l.YAML()
	if err != nil {
		t.Fatal(err)
	}
	want := "embeddings:\n    chunk:\n        max_chars: 2000\n        overlap_chars: 200\n    ollama:\n        base_url: http://localhost:11434\n        document_prefix: auto\n        model: nomic-embed-text\n        query_prefix: auto\n    provider: ollama\n    timeout: 30s\n    vertex:\n        dimensions: 768\n        location: \"\"\n        model: gemini-embedding-001\n        project: \"\"\ngit:\n    branch_template: ralph/{{.Milestone.Slug}}\n    commit_card_trailer: false\n    commit_template: '{{.Task.ID}}: {{.Task.Title}}'\n    commit_trailer: true\n    initiative_branch_template: ralph/initiative/{{.Initiative.Slug}}\n    remote: origin\n    stale_base: refuse\nharness:\n    claude_code:\n        binary: claude\n        extra_args: []\n        max_budget_usd: 0\n        model: \"\"\n        permission_mode: auto\n    default: claude_code\nimport:\n    max_file_bytes: 1048576\ninit:\n    ignore: []\n    update: auto\nissue_tracker:\n    github:\n        token_env: RALPH_GITHUB_TOKEN\n    provider: none\n    timeout: 30s\n    write_back: true\nlog:\n    format: json\n    level: info\nloop:\n    commit_per_task: true\n    max_iterations: 50\n    prompt_template: \"\"\n    stall_threshold: 3\nplan:\n    dir: .ralph/plan\npr:\n    bitbucket_cloud:\n        auth: basic\n        email_env: RALPH_BITBUCKET_EMAIL\n        repo_slug: \"\"\n        token_env: RALPH_BITBUCKET_TOKEN\n        workspace: \"\"\n    draft: true\n    github:\n        owner: \"\"\n        repo: \"\"\n        token_env: RALPH_GITHUB_TOKEN\n    provider: \"\"\n    timeout: 30s\nprocessor:\n    auto: true\n    auto_timeout: 5s\n    interval: 5s\nproject:\n    name: \"\"\nreceive:\n    confirm_outline: false\nremote:\n    key_env: RALPH_API_KEY\n    project: \"\"\n    push_after_task: true\n    repository: \"\"\n    timeout: 30s\n    url: \"\"\nsearch:\n    limit: 10\nserver:\n    idle_timeout: 120s\n    listen: 127.0.0.1:8080\n    max_body_bytes: 4194304\n    processor: true\n    public_hosts: []\n    read_header_timeout: 10s\n    read_timeout: 30s\n    shutdown_timeout: 15s\n    write_timeout: 60s\nsteps:\n    loop:\n        harness: \"\"\n        model: \"\"\nstorage:\n    allow_unsafe_path: false\n    driver: sqlite\n    path: \"\"\n    postgres:\n        project: \"\"\n        url_env: RALPH_POSTGRES_URL\n        vector_dimensions:\n            - 768\ntask_manager:\n    card_kinds:\n        - initiative\n        - milestone\n    jira:\n        assign_on_start: false\n        base_url: \"\"\n        canceled_status: \"\"\n        email_env: RALPH_JIRA_EMAIL\n        issue_types:\n            initiative: Epic\n            milestone: Task\n            task: Sub-task\n        labels: []\n        original_estimate:\n            initiative: \"\"\n            milestone: \"\"\n            task: \"\"\n        project_key: \"\"\n        sprint:\n            board: 0\n            when: created\n        status_map:\n            DONE:\n                - Done\n            IN_PROGRESS:\n                - In Progress\n            TODO:\n                - To Do\n        token_env: RALPH_JIRA_TOKEN\n    provider: none\n    store_id: \"\"\n    timeout: 30s\nui:\n    progress: auto\n"
	if string(out) != want {
		t.Errorf("got %q, want %q", out, want)
	}
}

func TestEnvVar(t *testing.T) {
	t.Parallel()
	if got := EnvVar("log.level"); got != "RALPH_LOG__LEVEL" {
		t.Errorf("got %q", got)
	}
}

func TestPaths(t *testing.T) {
	t.Parallel()
	if got, want := GlobalPath("/cfg"), filepath.Join("/cfg", "ralph", "config.yaml"); got != want {
		t.Errorf("GlobalPath = %q, want %q", got, want)
	}
	if got, want := ProjectPath("/proj"), filepath.Join("/proj", ".ralph", "config.yaml"); got != want {
		t.Errorf("ProjectPath = %q, want %q", got, want)
	}
}

func TestLoopStallThreshold(t *testing.T) {
	t.Parallel()
	load := func(t *testing.T, file string, environ ...string) (*Loaded, error) {
		t.Helper()
		src := Sources{Environ: environ}
		if file != "" {
			src.ExtraFile = writeFile(t, t.TempDir(), "extra.yaml", file)
		}
		return Load(src)
	}

	l, err := load(t, "")
	if err != nil || l.Config.Loop.StallThreshold != 3 {
		t.Fatalf("default: %+v, %v", l, err)
	}
	l, err = load(t, "loop:\n  stall_threshold: 5\n")
	if err != nil || l.Config.Loop.StallThreshold != 5 {
		t.Fatalf("file: %+v, %v", l, err)
	}
	l, err = load(t, "loop:\n  stall_threshold: 5\n", "RALPH_LOOP__STALL_THRESHOLD=0")
	if err != nil || l.Config.Loop.StallThreshold != 0 {
		t.Fatalf("env: %+v, %v", l, err)
	}
	if _, err = load(t, "loop:\n  stall_threshold: -1\n"); err == nil || !strings.Contains(err.Error(), "loop.stall_threshold") {
		t.Fatalf("negative: err = %v", err)
	}
}

func TestChunkSettings(t *testing.T) {
	t.Parallel()
	load := func(t *testing.T, file string, environ ...string) (*Loaded, error) {
		t.Helper()
		src := Sources{Environ: environ}
		if file != "" {
			src.ExtraFile = writeFile(t, t.TempDir(), "extra.yaml", file)
		}
		return Load(src)
	}

	l, err := load(t, "")
	if err != nil || l.Config.Embeddings.Chunk.MaxChars != 2000 || l.Config.Embeddings.Chunk.OverlapChars != 200 {
		t.Fatalf("default: %+v, %v", l, err)
	}
	l, err = load(t, "embeddings:\n  chunk:\n    max_chars: 500\n    overlap_chars: 20\n")
	if err != nil || l.Config.Embeddings.Chunk.MaxChars != 500 || l.Config.Embeddings.Chunk.OverlapChars != 20 {
		t.Fatalf("file: %+v, %v", l, err)
	}
	l, err = load(t, "embeddings:\n  chunk:\n    max_chars: 500\n", "RALPH_EMBEDDINGS__CHUNK__MAX_CHARS=800")
	if err != nil || l.Config.Embeddings.Chunk.MaxChars != 800 {
		t.Fatalf("env: %+v, %v", l, err)
	}

	for name, tc := range map[string]struct{ file, key string }{
		"small max":        {"embeddings:\n  chunk:\n    max_chars: 50\n    overlap_chars: 10\n", "embeddings.chunk.max_chars"},
		"negative overlap": {"embeddings:\n  chunk:\n    overlap_chars: -1\n", "embeddings.chunk.overlap_chars"},
		"overlap equals":   {"embeddings:\n  chunk:\n    max_chars: 300\n    overlap_chars: 300\n", "embeddings.chunk.overlap_chars"},
	} {
		if _, err := load(t, tc.file); err == nil || !strings.Contains(err.Error(), tc.key) {
			t.Errorf("%s: err = %v, want mention of %s", name, err, tc.key)
		}
	}

	_, err = load(t, "embeddings:\n  chunk:\n    max_chars: 50\n    overlap_chars: -1\n")
	if err == nil || !strings.Contains(err.Error(), "embeddings.chunk.max_chars") || !strings.Contains(err.Error(), "embeddings.chunk.overlap_chars") {
		t.Errorf("both problems: err = %v", err)
	}
}

func TestEmbeddingsSettings(t *testing.T) {
	t.Parallel()
	load := func(t *testing.T, file string, environ ...string) (*Loaded, error) {
		t.Helper()
		src := Sources{Environ: environ}
		if file != "" {
			src.ExtraFile = writeFile(t, t.TempDir(), "extra.yaml", file)
		}
		return Load(src)
	}

	l, err := load(t, "")
	if err != nil || l.Config.Embeddings.Provider != "ollama" || l.Config.Embeddings.Timeout != 30*time.Second || l.Config.Search.Limit != 10 {
		t.Fatalf("default: %+v, %v", l, err)
	}
	l, err = load(t, "embeddings:\n  provider: none\n  timeout: 5s\n")
	if err != nil || l.Config.Embeddings.Provider != "none" || l.Config.Embeddings.Timeout != 5*time.Second {
		t.Fatalf("file: %+v, %v", l, err)
	}
	l, err = load(t, "", "RALPH_EMBEDDINGS__PROVIDER=none", "RALPH_SEARCH__LIMIT=3")
	if err != nil || l.Config.Embeddings.Provider != "none" || l.Config.Search.Limit != 3 {
		t.Fatalf("env: %+v, %v", l, err)
	}

	for name, tc := range map[string]struct{ file, key string }{
		"provider":     {"embeddings:\n  provider: openai\n", "embeddings.provider"},
		"zero timeout": {"embeddings:\n  timeout: 0s\n", "embeddings.timeout"},
		"zero limit":   {"search:\n  limit: 0\n", "search.limit"},
	} {
		if _, err := load(t, tc.file); err == nil || !strings.Contains(err.Error(), tc.key) {
			t.Errorf("%s: err = %v, want mention of %s", name, err, tc.key)
		}
	}

	_, err = load(t, "embeddings:\n  provider: openai\n  timeout: 0s\nsearch:\n  limit: 0\n")
	if err == nil || !strings.Contains(err.Error(), "embeddings.provider") || !strings.Contains(err.Error(), "embeddings.timeout") || !strings.Contains(err.Error(), "search.limit") {
		t.Errorf("all problems: err = %v", err)
	}
}

func TestOllamaSettings(t *testing.T) {
	t.Parallel()
	load := func(t *testing.T, file string, environ ...string) (*Loaded, error) {
		t.Helper()
		src := Sources{Environ: environ}
		if file != "" {
			src.ExtraFile = writeFile(t, t.TempDir(), "extra.yaml", file)
		}
		return Load(src)
	}

	l, err := load(t, "")
	want := OllamaConfig{BaseURL: "http://localhost:11434", Model: "nomic-embed-text", QueryPrefix: "auto", DocumentPrefix: "auto"}
	if err != nil || l.Config.Embeddings.Ollama != want {
		t.Fatalf("default: %+v, %v", l, err)
	}
	l, err = load(t, "", "RALPH_EMBEDDINGS__OLLAMA__MODEL=mxbai-embed-large")
	if err != nil || l.Config.Embeddings.Ollama.Model != "mxbai-embed-large" {
		t.Fatalf("env: %+v, %v", l, err)
	}
	l, err = load(t, "embeddings:\n  ollama:\n    document_prefix: \"\"\n")
	if err != nil || l.Config.Embeddings.Ollama.DocumentPrefix != "" {
		t.Fatalf("empty prefix: %+v, %v", l, err)
	}

	for name, tc := range map[string]struct{ file, key string }{
		"no scheme":   {"embeddings:\n  ollama:\n    base_url: localhost:11434\n", "embeddings.ollama.base_url"},
		"ftp":         {"embeddings:\n  ollama:\n    base_url: ftp://x\n", "embeddings.ollama.base_url"},
		"no host":     {"embeddings:\n  ollama:\n    base_url: http://\n", "embeddings.ollama.base_url"},
		"blank model": {"embeddings:\n  ollama:\n    model: \"  \"\n", "embeddings.ollama.model"},
		"empty model": {"embeddings:\n  ollama:\n    model: \"\"\n", "embeddings.ollama.model"},
	} {
		if _, err := load(t, tc.file); err == nil || !strings.Contains(err.Error(), tc.key) {
			t.Errorf("%s: err = %v, want mention of %s", name, err, tc.key)
		}
	}
	if _, err := load(t, "embeddings:\n  provider: none\n  ollama:\n    model: \"\"\n"); err != nil {
		t.Errorf("blank model with provider none: %v", err)
	}
}

func TestReceiveConfirmOutline(t *testing.T) {
	t.Parallel()
	load := func(t *testing.T, file string, environ ...string) (*Loaded, error) {
		t.Helper()
		src := Sources{Environ: environ}
		if file != "" {
			src.ExtraFile = writeFile(t, t.TempDir(), "extra.yaml", file)
		}
		return Load(src)
	}

	l, err := load(t, "")
	if err != nil || l.Config.Receive.ConfirmOutline {
		t.Fatalf("default: %+v, %v", l, err)
	}
	l, err = load(t, "receive:\n  confirm_outline: true\n")
	if err != nil || !l.Config.Receive.ConfirmOutline {
		t.Fatalf("file: %+v, %v", l, err)
	}
	l, err = load(t, "receive:\n  confirm_outline: false\n", "RALPH_RECEIVE__CONFIRM_OUTLINE=true")
	if err != nil || !l.Config.Receive.ConfirmOutline {
		t.Fatalf("env: %+v, %v", l, err)
	}
	if _, err = load(t, "receive:\n  confirm_outline: maybe\n"); err == nil {
		t.Fatal("non-boolean in file: want an error")
	}
	if _, err = load(t, "", "RALPH_RECEIVE__CONFIRM_OUTLINE=maybe"); err == nil {
		t.Fatal("non-boolean in env: want an error")
	}
}

func TestHarnessDefault(t *testing.T) {
	t.Parallel()
	load := func(t *testing.T, file string, environ ...string) (*Loaded, error) {
		t.Helper()
		src := Sources{Environ: environ}
		if file != "" {
			src.ExtraFile = writeFile(t, t.TempDir(), "extra.yaml", file)
		}
		return Load(src)
	}

	l, err := load(t, "")
	if err != nil || l.Config.Harness.Default != "claude_code" {
		t.Fatalf("default: %+v, %v", l, err)
	}
	if _, err = load(t, "harness:\n  default: other\n"); err == nil || !strings.Contains(err.Error(), `"other"`) {
		t.Fatalf("file: err = %v, want mention of \"other\"", err)
	}
	if _, err = load(t, "harness:\n  default: other\n", "RALPH_HARNESS__DEFAULT=third"); err == nil || !strings.Contains(err.Error(), `"third"`) || strings.Contains(err.Error(), `"other"`) {
		t.Fatalf("env: err = %v, want mention of \"third\" only", err)
	}
	if _, err = load(t, "harness:\n  default: \"  \"\n"); err == nil || !strings.Contains(err.Error(), "harness.default") {
		t.Errorf("blank: err = %v, want mention of harness.default", err)
	}
}

func TestInitIgnoreSetting(t *testing.T) {
	t.Parallel()
	load := func(t *testing.T, file string, environ ...string) *Loaded {
		t.Helper()
		src := Sources{Environ: environ}
		if file != "" {
			src.ExtraFile = writeFile(t, t.TempDir(), "extra.yaml", file)
		}
		l, err := Load(src)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	if got := load(t, "").Config.Init.Ignore; len(got) != 0 {
		t.Errorf("default = %q, want empty", got)
	}
	if got := load(t, "init:\n  ignore: [CLAUDE.md, .claude/x.md]\n").Config.Init.Ignore; !reflect.DeepEqual(got, []string{"CLAUDE.md", ".claude/x.md"}) {
		t.Errorf("file = %q", got)
	}
	if got := load(t, "init:\n  ignore: [other]\n", "RALPH_INIT__IGNORE=a.md,b/c.md").Config.Init.Ignore; !reflect.DeepEqual(got, []string{"a.md", "b/c.md"}) {
		t.Errorf("env = %q", got)
	}
	if _, err := Load(Sources{Environ: []string{"RALPH_INIT__IGNORE=../x"}}); err == nil || !strings.Contains(err.Error(), "init.ignore") {
		t.Errorf("bad path: err = %v", err)
	}
}

func TestInitUpdateSetting(t *testing.T) {
	t.Parallel()
	load := func(environ ...string) (*Loaded, error) { return Load(Sources{Environ: environ}) }
	l, err := load()
	if err != nil || l.Config.Init.Update != "auto" {
		t.Fatalf("default: %+v, %v", l, err)
	}
	l, err = load("RALPH_INIT__UPDATE=manual")
	if err != nil || l.Config.Init.Update != "manual" {
		t.Fatalf("manual: %+v, %v", l, err)
	}
	if _, err = load("RALPH_INIT__UPDATE=sometimes"); err == nil || !strings.Contains(err.Error(), "init.update") {
		t.Errorf("sometimes: err = %v, want mention of init.update", err)
	}
}

func TestUIProgressDefault(t *testing.T) {
	t.Parallel()
	l, err := Load(Sources{})
	if err != nil || l.Config.UI.Progress != UIProgressAuto {
		t.Fatalf("default: %+v, %v", l, err)
	}
}

func TestUIProgressFromEnvironment(t *testing.T) {
	t.Parallel()
	l, err := Load(Sources{Environ: []string{"RALPH_UI__PROGRESS=never"}})
	if err != nil || l.Config.UI.Progress != UIProgressNever {
		t.Fatalf("never: %+v, %v", l, err)
	}
	if _, err = Load(Sources{Environ: []string{"RALPH_UI__PROGRESS=always"}}); err == nil || !strings.Contains(err.Error(), "ui.progress") {
		t.Errorf("always: err = %v, want mention of ui.progress", err)
	}
}

func TestImportSettings(t *testing.T) {
	t.Parallel()
	l, err := Load(Sources{})
	if err != nil || l.Config.Import.MaxFileBytes != 1048576 {
		t.Fatalf("default: %+v, %v", l, err)
	}
	file := writeFile(t, t.TempDir(), "extra.yaml", "import:\n  max_file_bytes: 2048\n")
	l, err = Load(Sources{ExtraFile: file})
	if err != nil || l.Config.Import.MaxFileBytes != 2048 {
		t.Fatalf("file: %+v, %v", l, err)
	}
	l, err = Load(Sources{ExtraFile: file, Environ: []string{"RALPH_IMPORT__MAX_FILE_BYTES=4096"}})
	if err != nil || l.Config.Import.MaxFileBytes != 4096 {
		t.Fatalf("env: %+v, %v", l, err)
	}
	for _, v := range []string{"0", "-1"} {
		if _, err = Load(Sources{Environ: []string{"RALPH_IMPORT__MAX_FILE_BYTES=" + v}}); err == nil || !strings.Contains(err.Error(), "import.max_file_bytes") {
			t.Errorf("%s: err = %v, want mention of import.max_file_bytes", v, err)
		}
	}
}

func TestGitSettings(t *testing.T) {
	t.Parallel()
	load := func(file string, environ ...string) (*Loaded, error) {
		src := Sources{Environ: environ}
		if file != "" {
			src.ExtraFile = writeFile(t, t.TempDir(), "extra.yaml", file)
		}
		return Load(src)
	}

	l, err := load("")
	if err != nil {
		t.Fatal(err)
	}
	want := GitConfig{BranchTemplate: "ralph/{{.Milestone.Slug}}", InitiativeBranchTemplate: "ralph/initiative/{{.Initiative.Slug}}", CommitTemplate: "{{.Task.ID}}: {{.Task.Title}}", CommitTrailer: true, Remote: "origin", StaleBase: StaleBaseRefuse}
	if l.Config.Git != want {
		t.Errorf("defaults = %+v, want %+v", l.Config.Git, want)
	}

	l, err = load("git:\n  branch_template: \"x/{{.Milestone.ID}}\"\n  initiative_branch_template: \"i/{{.Initiative.ID}}\"\n  commit_template: \"{{.Task.Title}}\"\n  commit_trailer: false\n  remote: upstream\n  stale_base: sync\n")
	if err != nil {
		t.Fatal(err)
	}
	want = GitConfig{BranchTemplate: "x/{{.Milestone.ID}}", InitiativeBranchTemplate: "i/{{.Initiative.ID}}", CommitTemplate: "{{.Task.Title}}", Remote: "upstream", StaleBase: StaleBaseSync}
	if l.Config.Git != want {
		t.Errorf("file = %+v, want %+v", l.Config.Git, want)
	}

	l, err = load("git:\n  commit_trailer: true\n", "RALPH_GIT__BRANCH_TEMPLATE=env/{{.Initiative.Slug}}", "RALPH_GIT__COMMIT_TRAILER=false", "RALPH_GIT__REMOTE=fork", "RALPH_GIT__STALE_BASE=sync")
	if err != nil {
		t.Fatal(err)
	}
	want = GitConfig{BranchTemplate: "env/{{.Initiative.Slug}}", InitiativeBranchTemplate: "ralph/initiative/{{.Initiative.Slug}}", CommitTemplate: "{{.Task.ID}}: {{.Task.Title}}", Remote: "fork", StaleBase: StaleBaseSync}
	if l.Config.Git != want {
		t.Errorf("env = %+v, want %+v", l.Config.Git, want)
	}

	if _, err = load("git:\n  branch_template: \"{{.Nope.Slug}}\"\n  commit_template: \"{{.Nope}}\"\n"); err != nil {
		t.Errorf("unknown field at render time: %v", err)
	}

	bad := []struct{ name, file, key string }{
		{"blank branch template", "git:\n  branch_template: \"  \"\n", "git.branch_template"},
		{"unparseable branch template", "git:\n  branch_template: \"{{.Milestone.Slug\"\n", "git.branch_template"},
		{"blank initiative branch template", "git:\n  initiative_branch_template: \"  \"\n", "git.initiative_branch_template"},
		{"unparseable initiative branch template", "git:\n  initiative_branch_template: \"{{.Initiative.Slug\"\n", "git.initiative_branch_template"},
		{"blank commit template", "git:\n  commit_template: \"\"\n", "git.commit_template"},
		{"unparseable commit template", "git:\n  commit_template: \"{{if}}\"\n", "git.commit_template"},
		{"remote with a space", "git:\n  remote: \"my remote\"\n", "git.remote"},
		{"blank remote", "git:\n  remote: \"\"\n", "git.remote"},
		{"unknown stale_base", "git:\n  stale_base: ignore\n", "git.stale_base"},
	}
	for _, tc := range bad {
		_, err := load(tc.file)
		if err == nil || !strings.Contains(err.Error(), tc.key) {
			t.Errorf("%s: err = %v, want one naming %s", tc.name, err, tc.key)
		}
	}

	_, err = load("git:\n  branch_template: \"\"\n  remote: \"a b\"\n  stale_base: nope\n")
	if err == nil {
		t.Fatal("several problems: want an error")
	}
	for _, key := range []string{"git.branch_template", "git.remote", "git.stale_base"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("several problems: %q lacks %s", err, key)
		}
	}
}

func TestLoopAndHarnessSettings(t *testing.T) {
	t.Parallel()
	load := func(t *testing.T, file string, environ ...string) (*Loaded, error) {
		t.Helper()
		src := Sources{Environ: environ}
		if file != "" {
			src.ExtraFile = writeFile(t, t.TempDir(), "extra.yaml", file)
		}
		return Load(src)
	}

	l, err := load(t, "")
	if err != nil {
		t.Fatal(err)
	}
	wantLoop := LoopConfig{MaxIterations: 50, StallThreshold: 3, CommitPerTask: true, PromptTemplate: ""}
	if l.Config.Loop != wantLoop {
		t.Errorf("loop defaults = %+v, want %+v", l.Config.Loop, wantLoop)
	}
	cc := l.Config.Harness.ClaudeCode
	if cc.Binary != "claude" || cc.Model != "" || cc.PermissionMode != "auto" || cc.MaxBudgetUSD != 0 || len(cc.ExtraArgs) != 0 {
		t.Errorf("claude_code defaults = %+v", cc)
	}
	if l.Config.Steps.Loop != (StepConfig{}) {
		t.Errorf("steps.loop defaults = %+v", l.Config.Steps.Loop)
	}

	l, err = load(t, "loop:\n  max_iterations: 7\n  commit_per_task: false\n  prompt_template: p.md\n"+
		"harness:\n  claude_code:\n    binary: cc\n    model: m1\n    permission_mode: plan\n    max_budget_usd: 1.5\n    extra_args: [--a, --b]\n"+
		"steps:\n  loop:\n    model: m2\n")
	if err != nil {
		t.Fatal(err)
	}
	c := l.Config
	if c.Loop.MaxIterations != 7 || c.Loop.CommitPerTask || c.Loop.PromptTemplate != "p.md" {
		t.Errorf("file loop = %+v", c.Loop)
	}
	if want := (ClaudeCodeConfig{Binary: "cc", Model: "m1", PermissionMode: "plan", MaxBudgetUSD: 1.5, ExtraArgs: []string{"--a", "--b"}}); !reflect.DeepEqual(c.Harness.ClaudeCode, want) {
		t.Errorf("file claude_code = %+v", c.Harness.ClaudeCode)
	}
	if c.Steps.Loop.Model != "m2" {
		t.Errorf("file steps.loop = %+v", c.Steps.Loop)
	}

	l, err = load(t, "loop:\n  max_iterations: 7\nharness:\n  claude_code:\n    permission_mode: plan\nsteps:\n  loop:\n    model: m2\n",
		"RALPH_LOOP__MAX_ITERATIONS=9", "RALPH_HARNESS__CLAUDE_CODE__PERMISSION_MODE=auto", "RALPH_STEPS__LOOP__MODEL=m3")
	if err != nil {
		t.Fatal(err)
	}
	if c := l.Config; c.Loop.MaxIterations != 9 || c.Harness.ClaudeCode.PermissionMode != "auto" || c.Steps.Loop.Model != "m3" {
		t.Errorf("env: loop=%+v cc=%+v steps=%+v", c.Loop, c.Harness.ClaudeCode, c.Steps)
	}

	l, err = load(t, "harness:\n  claude_code:\n    model: base\n")
	if err != nil {
		t.Fatal(err)
	}
	res, err := l.Config.ResolveStep(StepLoop)
	if want := (StepResolution{Step: StepLoop, Harness: "claude_code", Model: "base"}); err != nil || res != want {
		t.Errorf("fallback = %+v, %v; want %+v", res, err, want)
	}
	l, err = load(t, "harness:\n  claude_code:\n    model: base\nsteps:\n  loop:\n    harness: claude_code\n    model: own\n")
	if err != nil {
		t.Fatal(err)
	}
	res, err = l.Config.ResolveStep(StepLoop)
	if want := (StepResolution{Step: StepLoop, Harness: "claude_code", Model: "own"}); err != nil || res != want {
		t.Errorf("step values = %+v, %v; want %+v", res, err, want)
	}
	if _, err = l.Config.ResolveStep("nope"); err == nil || !strings.Contains(err.Error(), `unknown step "nope"`) {
		t.Errorf("unknown step: err = %v", err)
	}
	if _, err = load(t, "steps:\n  loop:\n    harness: other\n"); err == nil || !strings.Contains(err.Error(), "steps.loop.harness") {
		t.Errorf("load unknown harness: err = %v", err)
	}
	l.Config.Steps.Loop.Harness = "other"
	l.Config.Steps.Loop.Model = ""
	if _, err = l.Config.ResolveStep(StepLoop); err == nil || !strings.Contains(err.Error(), `unknown harness "other"`) {
		t.Errorf("unknown harness: err = %v", err)
	}

	for file, key := range map[string]string{
		"harness:\n  claude_code:\n    binary: \"  \"\n":     "harness.claude_code.binary",
		"harness:\n  claude_code:\n    max_budget_usd: -1\n": "harness.claude_code.max_budget_usd",
		"loop:\n  max_iterations: 0\n":                       "loop.max_iterations",
	} {
		if _, err := load(t, file); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%q: err = %v, want mention of %s", file, err, key)
		}
	}
	_, err = load(t, "harness:\n  claude_code:\n    binary: \"\"\n    max_budget_usd: -1\nloop:\n  max_iterations: 0\n")
	if err == nil {
		t.Fatal("several problems: expected an error")
	}
	for _, key := range []string{"harness.claude_code.binary", "harness.claude_code.max_budget_usd", "loop.max_iterations"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("several problems: %q lacks %s", err, key)
		}
	}
}

func TestTemplateListsUISection(t *testing.T) {
	t.Parallel()
	got := string(Template())
	for _, want := range []string{"\n# ui:\n", "\n#   progress: auto\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("template lacks %q", want)
		}
	}
}

func TestProcessorSettings(t *testing.T) {
	t.Parallel()
	load := func(t *testing.T, file string, environ ...string) (*Loaded, error) {
		t.Helper()
		src := Sources{Environ: environ}
		if file != "" {
			src.ProjectFile = writeFile(t, t.TempDir(), "project.yaml", file)
		}
		return Load(src)
	}
	l, err := load(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if p := l.Config.Processor; p.Interval != 5*time.Second || !p.Auto || p.AutoTimeout != 5*time.Second {
		t.Errorf("defaults = %+v", p)
	}

	l, err = load(t, "processor:\n  interval: 1m\n  auto: false\n  auto_timeout: 9s\n")
	if p := l.Config.Processor; err != nil || p.Interval != time.Minute || p.Auto || p.AutoTimeout != 9*time.Second {
		t.Errorf("file = %+v, %v", p, err)
	}

	l, err = load(t, "processor:\n  auto_timeout: 9s\n", "RALPH_PROCESSOR__AUTO_TIMEOUT=2s", "RALPH_PROCESSOR__INTERVAL=7s", "RALPH_PROCESSOR__AUTO=false")
	if p := l.Config.Processor; err != nil || p.AutoTimeout != 2*time.Second || p.Interval != 7*time.Second || p.Auto {
		t.Errorf("environment = %+v, %v", p, err)
	}

	for name, tc := range map[string]struct{ file, key string }{
		"zero interval":    {"processor:\n  interval: 0s\n", "processor.interval"},
		"negative timeout": {"processor:\n  auto_timeout: -1s\n", "processor.auto_timeout"},
		"zero timeout":     {"processor:\n  auto_timeout: 0s\n", "processor.auto_timeout"},
		"unknown key":      {"processor:\n  speed: fast\n", "speed"},
	} {
		if _, err := load(t, tc.file); err == nil || !strings.Contains(err.Error(), tc.key) {
			t.Errorf("%s: err = %v, want mention of %s", name, err, tc.key)
		}
	}
}

func TestCommitCardTrailerDefaultsFalse(t *testing.T) {
	t.Parallel()
	l, err := Load(Sources{})
	if err != nil {
		t.Fatal(err)
	}
	if l.Config.Git.CommitCardTrailer {
		t.Error("git.commit_card_trailer defaults to true, want false")
	}
	l, err = Load(Sources{ExtraFile: writeFile(t, t.TempDir(), "extra.yaml", "git:\n  commit_card_trailer: true\n")})
	if err != nil {
		t.Fatal(err)
	}
	if !l.Config.Git.CommitCardTrailer {
		t.Error("git.commit_card_trailer: true in a file was not read")
	}
}

func TestLoadAllowUnsafePath(t *testing.T) {
	t.Parallel()
	load := func(t *testing.T, src Sources) bool {
		t.Helper()
		l, err := Load(src)
		if err != nil {
			t.Fatal(err)
		}
		return l.Config.Storage.AllowUnsafePath
	}
	if load(t, Sources{}) {
		t.Error("default is true")
	}
	file := writeFile(t, t.TempDir(), "extra.yaml", "storage:\n  allow_unsafe_path: true\n")
	if !load(t, Sources{ExtraFile: file}) {
		t.Error("file did not set it")
	}
	if !load(t, Sources{Environ: []string{"RALPH_STORAGE__ALLOW_UNSAFE_PATH=true"}}) {
		t.Error("environment did not set it")
	}
	if !strings.Contains(string(Template()), "#   allow_unsafe_path: false\n") {
		t.Error("the config template does not list the setting")
	}
}

func TestStorageDriverSettings(t *testing.T) {
	t.Parallel()
	load := func(t *testing.T, file string, environ ...string) (*Loaded, error) {
		t.Helper()
		src := Sources{Environ: environ}
		if file != "" {
			src.ExtraFile = writeFile(t, t.TempDir(), "extra.yaml", file)
		}
		return Load(src)
	}
	check := func(t *testing.T, l *Loaded, err error, driver string, want PostgresConfig) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if s := l.Config.Storage; s.Driver != driver || !reflect.DeepEqual(s.Postgres, want) {
			t.Errorf("storage = %+v, want driver %q and %+v", s, driver, want)
		}
	}

	l, err := load(t, "")
	check(t, l, err, StorageDriverSQLite, PostgresConfig{URLEnv: "RALPH_POSTGRES_URL", VectorDimensions: []int{768}})

	file := "storage:\n  driver: postgres\n  postgres:\n    url_env: DB_URL\n    project: my-app-2\n    vector_dimensions: [1, 2000]\n"
	l, err = load(t, file)
	check(t, l, err, StorageDriverPostgres, PostgresConfig{URLEnv: "DB_URL", Project: "my-app-2", VectorDimensions: []int{1, 2000}})

	l, err = load(t, file, "RALPH_STORAGE__DRIVER=sqlite", "RALPH_STORAGE__POSTGRES__URL_ENV=OTHER_URL",
		"RALPH_STORAGE__POSTGRES__PROJECT=other", "RALPH_STORAGE__POSTGRES__VECTOR_DIMENSIONS=384,1536")
	check(t, l, err, StorageDriverSQLite, PostgresConfig{URLEnv: "OTHER_URL", Project: "other", VectorDimensions: []int{384, 1536}})

	l, err = load(t, "", "RALPH_STORAGE__DRIVER=postgres", "RALPH_STORAGE__POSTGRES__VECTOR_DIMENSIONS=")
	check(t, l, err, StorageDriverPostgres, PostgresConfig{URLEnv: "RALPH_POSTGRES_URL", VectorDimensions: []int{}})

	l, err = load(t, "storage:\n  postgres:\n    url_env: \"\"\n")
	check(t, l, err, StorageDriverSQLite, PostgresConfig{VectorDimensions: []int{768}})

	for name, tc := range map[string]struct {
		file string
		want []string
	}{
		"unknown driver":     {"storage:\n  driver: mysql\n", []string{"storage.driver", `"mysql"`, "sqlite, postgres"}},
		"empty driver":       {"storage:\n  driver: \"\"\n", []string{"storage.driver"}},
		"empty url_env":      {"storage:\n  driver: postgres\n  postgres:\n    url_env: \"\"\n", []string{"storage.postgres.url_env"}},
		"blank url_env":      {"storage:\n  driver: postgres\n  postgres:\n    url_env: \"  \"\n", []string{"storage.postgres.url_env"}},
		"project not a slug": {"storage:\n  postgres:\n    project: My App\n", []string{"storage.postgres.project", `"My App"`}},
		"blank project":      {"storage:\n  postgres:\n    project: \" \"\n", []string{"storage.postgres.project"}},
		"long project":       {"storage:\n  postgres:\n    project: " + strings.Repeat("a", 61) + "\n", []string{"storage.postgres.project", "at most 60"}},
		"zero dimension":     {"storage:\n  postgres:\n    vector_dimensions: [0]\n", []string{"storage.postgres.vector_dimensions: 0 ", "from 1 to 2000"}},
		"large dimension":    {"storage:\n  postgres:\n    vector_dimensions: [2001]\n", []string{"storage.postgres.vector_dimensions: 2001 "}},
		"duplicate":          {"storage:\n  postgres:\n    vector_dimensions: [768, 768]\n", []string{"storage.postgres.vector_dimensions: 768 is listed more than once"}},
		"not a number":       {"storage:\n  postgres:\n    vector_dimensions: [many]\n", []string{"storage.postgres.vector_dimensions"}},
		"unknown key":        {"storage:\n  postgres:\n    url: postgres://localhost\n", []string{`unknown setting "storage.postgres.url"`}},
	} {
		_, err := load(t, tc.file)
		if err == nil {
			t.Errorf("%s: no error", name)
			continue
		}
		for _, want := range tc.want {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: err = %v, want mention of %s", name, err, want)
			}
		}
	}
}

func TestServerSettings(t *testing.T) {
	t.Parallel()
	load := func(t *testing.T, file string, environ ...string) (*Loaded, error) {
		t.Helper()
		src := Sources{Environ: environ}
		if file != "" {
			src.ExtraFile = writeFile(t, t.TempDir(), "extra.yaml", file)
		}
		return Load(src)
	}

	l, err := load(t, "")
	if err != nil {
		t.Fatal(err)
	}
	want := ServerConfig{
		Listen:            "127.0.0.1:8080",
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      time.Minute,
		IdleTimeout:       2 * time.Minute,
		ShutdownTimeout:   15 * time.Second,
		MaxBodyBytes:      4194304,
		Processor:         true,
		PublicHosts:       []string{},
	}
	if !reflect.DeepEqual(l.Config.Server, want) {
		t.Errorf("defaults = %+v, want %+v", l.Config.Server, want)
	}

	file := "server:\n  listen: \"[::1]:0\"\n  read_header_timeout: 1s\n  read_timeout: 2s\n  write_timeout: 3s\n  idle_timeout: 4s\n  shutdown_timeout: 5s\n  max_body_bytes: 6\n  processor: false\n  public_hosts: [ralph.example, \"[2001:db8::1]:8443\"]\n"
	l, err = load(t, file)
	want = ServerConfig{Listen: "[::1]:0", ReadHeaderTimeout: time.Second, ReadTimeout: 2 * time.Second, WriteTimeout: 3 * time.Second, IdleTimeout: 4 * time.Second, ShutdownTimeout: 5 * time.Second, MaxBodyBytes: 6, PublicHosts: []string{"ralph.example", "[2001:db8::1]:8443"}}
	if err != nil || !reflect.DeepEqual(l.Config.Server, want) {
		t.Fatalf("file: %+v, %v", l, err)
	}

	l, err = load(t, file, "RALPH_SERVER__LISTEN=localhost:65535", "RALPH_SERVER__MAX_BODY_BYTES=7", "RALPH_SERVER__SHUTDOWN_TIMEOUT=1m", "RALPH_SERVER__PROCESSOR=true", "RALPH_SERVER__PUBLIC_HOSTS=a.example,b.example:443")
	want.Listen, want.MaxBodyBytes, want.ShutdownTimeout, want.Processor = "localhost:65535", 7, time.Minute, true
	want.PublicHosts = []string{"a.example", "b.example:443"}
	if err != nil || !reflect.DeepEqual(l.Config.Server, want) {
		t.Fatalf("environment: %+v, %v", l, err)
	}

	if _, err := load(t, "server:\n  processor: sometimes\n"); err == nil || !strings.Contains(err.Error(), "server.processor") {
		t.Errorf("a processor setting that is no boolean: err = %v", err)
	}

	if _, err := load(t, "server:\n  listen: \":8080\"\n"); err != nil {
		t.Errorf("an empty host is for the address rule to refuse: %v", err)
	}

	for name, tc := range map[string]struct{ key, value string }{
		"empty listen":                 {"listen", `""`},
		"listen without port":          {"listen", "localhost"},
		"listen with empty port":       {"listen", `"localhost:"`},
		"listen with named port":       {"listen", `"localhost:http"`},
		"listen with negative port":    {"listen", `"localhost:-1"`},
		"listen with large port":       {"listen", `"localhost:65536"`},
		"unbracketed IPv6":             {"listen", `"::1:8080"`},
		"listen URL":                   {"listen", `"http://localhost:8080"`},
		"zero read header timeout":     {"read_header_timeout", "0s"},
		"negative read header timeout": {"read_header_timeout", "-1s"},
		"zero read timeout":            {"read_timeout", "0s"},
		"negative read timeout":        {"read_timeout", "-1s"},
		"zero write timeout":           {"write_timeout", "0s"},
		"negative write timeout":       {"write_timeout", "-1s"},
		"zero idle timeout":            {"idle_timeout", "0s"},
		"negative idle timeout":        {"idle_timeout", "-1s"},
		"zero shutdown timeout":        {"shutdown_timeout", "0s"},
		"negative shutdown timeout":    {"shutdown_timeout", "-1s"},
		"zero body limit":              {"max_body_bytes", "0"},
		"negative body limit":          {"max_body_bytes", "-1"},
		"empty public host":            {"public_hosts", `[""]`},
		"public URL":                   {"public_hosts", `["https://ralph.example"]`},
		"public host with a path":      {"public_hosts", `[ralph.example/mcp]`},
		"public host with a slash":     {"public_hosts", `[ralph.example/]`},
		"wildcard public host":         {"public_hosts", `["*"]`},
		"wildcard public subdomain":    {"public_hosts", `["*.example"]`},
		"wildcard public port":         {"public_hosts", `["ralph.example:*"]`},
		"public host with no port":     {"public_hosts", `["ralph.example:"]`},
		"public host with port 0":      {"public_hosts", `["ralph.example:0"]`},
		"public host with large port":  {"public_hosts", `["ralph.example:65536"]`},
		"public host with named port":  {"public_hosts", `["ralph.example:https"]`},
		"public host with two ports":   {"public_hosts", `["ralph.example:1:2"]`},
		"public host with a user":      {"public_hosts", `["me@ralph.example"]`},
		"public host with a space":     {"public_hosts", `["ralph example"]`},
		"public host with empty label": {"public_hosts", `["ralph..example"]`},
		"public host ending in a dot":  {"public_hosts", `["ralph.example."]`},
		"public host not in ASCII":     {"public_hosts", `["\u212Aey.example"]`},
		"unbracketed public IPv6":      {"public_hosts", `["2001:db8::1"]`},
		"unclosed public IPv6":         {"public_hosts", `["[2001:db8::1"]`},
		"public IPv6 with a zone":      {"public_hosts", `["[fe80::1%eth0]"]`},
		"bracketed public name":        {"public_hosts", `["[ralph.example]"]`},
		"bracketed public IPv4":        {"public_hosts", `["[192.0.2.1]"]`},
		"one bad public host":          {"public_hosts", `[ralph.example, "http://b.example"]`},
	} {
		key := "server." + tc.key
		if _, err := load(t, "server:\n  "+tc.key+": "+tc.value+"\n"); err == nil || !strings.Contains(err.Error(), key+": ") {
			t.Errorf("%s: err = %v, want mention of %s", name, err, key)
		}
	}

	_, err = load(t, "server:\n  listen: nowhere\n  idle_timeout: 0s\n  max_body_bytes: 0\nlog:\n  level: loud\n")
	if err == nil {
		t.Fatal("want an error")
	}
	for _, key := range []string{"server.listen", "server.idle_timeout", "server.max_body_bytes", "log.level"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("%q lacks %q", err, key)
		}
	}

	for _, key := range []string{"bogus", "allow_non_loopback"} {
		if _, err := load(t, "server:\n  "+key+": true\n"); err == nil || !strings.Contains(err.Error(), `unknown setting "server.`+key+`"`) {
			t.Errorf("%s: err = %v, want it rejected as unknown", key, err)
		}
	}
}

func TestRemoteSettings(t *testing.T) {
	t.Parallel()
	load := func(t *testing.T, file string, environ ...string) (*Loaded, error) {
		t.Helper()
		src := Sources{Environ: environ}
		if file != "" {
			src.ProjectFile = writeFile(t, t.TempDir(), "config.yaml", file)
		}
		return Load(src)
	}

	l, err := load(t, "")
	want := RemoteConfig{KeyEnv: "RALPH_API_KEY", PushAfterTask: true, Timeout: 30 * time.Second}
	if err != nil || l.Config.Remote != want {
		t.Fatalf("defaults = %+v, %v; want %+v", l, err, want)
	}

	file := "remote:\n  url: https://ralph.example/api\n  project: alpha\n  key_env: MY_KEY\n  repository: web\n  push_after_task: false\n  timeout: 5s\n"
	l, err = load(t, file)
	want = RemoteConfig{URL: "https://ralph.example/api", Project: "alpha", KeyEnv: "MY_KEY", Repository: "web", Timeout: 5 * time.Second}
	if err != nil || l.Config.Remote != want {
		t.Fatalf("file = %+v, %v; want %+v", l, err, want)
	}

	l, err = load(t, file, "RALPH_REMOTE__URL=http://localhost:8080", "RALPH_REMOTE__PROJECT=beta",
		"RALPH_REMOTE__KEY_ENV=OTHER", "RALPH_REMOTE__REPOSITORY=api", "RALPH_REMOTE__PUSH_AFTER_TASK=true",
		"RALPH_REMOTE__TIMEOUT=1m", "RALPH_API_KEY=secret-value")
	want = RemoteConfig{URL: "http://localhost:8080", Project: "beta", KeyEnv: "OTHER", Repository: "api", PushAfterTask: true, Timeout: time.Minute}
	if err != nil || l.Config.Remote != want {
		t.Fatalf("environment = %+v, %v; want %+v", l, err, want)
	}
	shown, err := l.YAML()
	if err != nil || strings.Contains(string(shown), "secret-value") {
		t.Errorf("shown settings = %s, %v", shown, err)
	}
	if !strings.Contains(string(Template()), "\n#   key_env: RALPH_API_KEY\n") {
		t.Error("the config template does not list remote.key_env")
	}
}

func TestRemoteValidation(t *testing.T) {
	t.Parallel()
	const httpsRule, partsRule, absoluteRule = "must use https", "credentials, a query or a fragment", "absolute http or https URL"
	const remote = "remote:\n  project: alpha\n  url: "
	for name, tc := range map[string]struct {
		file string
		want []string
	}{
		"https":                {remote + "https://ralph.example:8443/base/", nil},
		"localhost":            {remote + "http://localhost", nil},
		"IPv4 loopback":        {remote + "http://127.1.2.3:80", nil},
		"IPv6 loopback":        {remote + "http://[::1]:8080", nil},
		"unconnected":          {"remote:\n  key_env: \"\"\n", nil},
		"plain http":           {remote + "http://ralph.example", []string{"remote.url", httpsRule}},
		"private address":      {remote + "http://192.168.1.2", []string{"remote.url", httpsRule}},
		"unspecified address":  {remote + "http://0.0.0.0", []string{"remote.url", httpsRule}},
		"loopback prefix":      {remote + "http://127.0.0.1.example", []string{"remote.url", httpsRule}},
		"localhost suffix":     {remote + "http://localhost.example", []string{"remote.url", httpsRule}},
		"relative":             {remote + "ralph.example/api", []string{"remote.url", absoluteRule}},
		"scheme relative":      {remote + "//ralph.example", []string{"remote.url", absoluteRule}},
		"opaque":               {remote + "\"https:ralph.example\"", []string{"remote.url", absoluteRule}},
		"other scheme":         {remote + "ssh://ralph.example", []string{"remote.url", absoluteRule}},
		"port without host":    {remote + "\"https://:443\"", []string{"remote.url", absoluteRule}},
		"blank":                {remote + "\"  \"", []string{"remote.url", absoluteRule}},
		"unparsable":           {remote + "\"https://user:hunter2@[\"", []string{"remote.url", absoluteRule}},
		"password":             {remote + "https://user:hunter2@ralph.example", []string{"remote.url", partsRule}},
		"user":                 {remote + "https://hunter2@ralph.example", []string{"remote.url", partsRule}},
		"query":                {remote + "https://ralph.example?token=hunter2", []string{"remote.url", partsRule}},
		"empty query":          {remote + "\"https://ralph.example?\"", []string{"remote.url", partsRule}},
		"fragment":             {remote + "\"https://ralph.example#hunter2\"", []string{"remote.url", partsRule}},
		"empty fragment":       {remote + "\"https://ralph.example#\"", []string{"remote.url", partsRule}},
		"no project":           {"remote:\n  url: https://ralph.example\n", []string{"remote.project: must be set"}},
		"project not a slug":   {"remote:\n  project: My App\n", []string{"remote.project", `"My App"`}},
		"no key variable":      {remote + "https://ralph.example\n  key_env: \"\"\n", []string{"remote.key_env"}},
		"blank key variable":   {remote + "https://ralph.example\n  key_env: \" \"\n", []string{"remote.key_env"}},
		"assignment as a name": {remote + "https://ralph.example\n  key_env: KEY=hunter2\n", []string{"remote.key_env"}},
		"zero timeout":         {"remote:\n  timeout: 0s\n", []string{"remote.timeout"}},
		"negative timeout":     {"remote:\n  timeout: -1s\n", []string{"remote.timeout"}},
		"several": {"remote:\n  url: http://ralph.example\n  key_env: \"\"\n  timeout: 0s\n",
			[]string{"remote.url", "remote.project", "remote.key_env", "remote.timeout"}},
		"unknown key": {"remote:\n  key: hunter2\n", []string{`unknown setting "remote.key"`}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := Load(Sources{ProjectFile: writeFile(t, t.TempDir(), "config.yaml", tc.file+"\n")})
			if len(tc.want) == 0 {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil {
				t.Fatal("no error")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("err = %v, want mention of %s", err, want)
				}
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Errorf("err = %v repeats a secret", err)
			}
		})
	}
}

func TestRemoteURLNotInGlobalFile(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"set":    "remote:\n  url: https://ralph.example\n",
		"empty":  "remote:\n  url: \"\"\n",
		"dotted": "remote.url: https://ralph.example\n",
	} {
		global := writeFile(t, t.TempDir(), "config.yaml", body)
		project := writeFile(t, t.TempDir(), "config.yaml", "remote:\n  url: https://ralph.example\n  project: alpha\n")
		_, err := Load(Sources{GlobalFile: global, ProjectFile: project})
		if err == nil || !strings.HasPrefix(err.Error(), "global config: ") || !strings.Contains(err.Error(), global+": remote.url cannot be set") {
			t.Errorf("%s: err = %v", name, err)
		}
	}

	global := writeFile(t, t.TempDir(), "config.yaml", "remote:\n  timeout: 5s\n  key_env: MINE\n")
	l, err := Load(Sources{GlobalFile: global})
	if err != nil || l.Config.Remote.Timeout != 5*time.Second || l.Config.Remote.KeyEnv != "MINE" {
		t.Errorf("other remote keys in the global file: %+v, %v", l, err)
	}

	extra := writeFile(t, t.TempDir(), "extra.yaml", "remote:\n  url: https://ralph.example\n  project: alpha\n")
	if l, err = Load(Sources{ExtraFile: extra}); err != nil || l.Config.Remote.URL == "" {
		t.Errorf("the extra file: %+v, %v", l, err)
	}
}
