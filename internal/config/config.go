// Package config loads and validates ralph's layered configuration.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"time"
	"unicode"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
)

const (
	minChunkChars       = 100
	maxVectorDimensions = 2000 // pgvector's HNSW limit for the vector type

	vertexModel         = "gemini-embedding-001"
	minVertexDimensions = 128
	maxVertexDimensions = 3072
)

// Values of storage.driver.
const (
	StorageDriverSQLite   = "sqlite"
	StorageDriverPostgres = "postgres"
)

// Values of init.update.
const (
	InitUpdateAuto   = "auto"
	InitUpdateManual = "manual"
)

// Values of ui.progress.
const (
	UIProgressAuto  = "auto"
	UIProgressNever = "never"
)

// HarnessClaudeCode names the Claude Code harness.
const HarnessClaudeCode = "claude_code"

// Harnesses returns the registered harness names.
func Harnesses() []string { return slices.Clone(harnessNames) }

// Step is a phase of the workflow that can run on its own harness and model.
type Step string

// Steps that can be configured.
const (
	StepLoop Step = "loop"
)

// Steps returns the configurable steps in order.
func Steps() []Step { return []Step{StepLoop} }

// Values of git.stale_base.
const (
	StaleBaseRefuse = "refuse"
	StaleBaseSync   = "sync"
)

// Values of pr.provider.
const (
	PRGitHub         = "github"
	PRBitbucketCloud = "bitbucket_cloud"
)

// Values of task_manager.provider.
const (
	TaskManagerNone = "none"
	TaskManagerJira = "jira"
)

// Values of issue_tracker.provider.
const (
	IssueTrackerNone   = "none"
	IssueTrackerGitHub = "github"
)

// Values of pr.bitbucket_cloud.auth.
const (
	BitbucketAuthBasic  = "basic"
	BitbucketAuthBearer = "bearer"
)

var (
	harnessNames = []string{HarnessClaudeCode}

	logLevels  = []string{"debug", "info", "warn", "error"}
	logFormats = []string{"text", "json"}

	storageDrivers     = []string{StorageDriverSQLite, StorageDriverPostgres}
	embeddingProviders = []string{"ollama", "vertex", "none"}
	initUpdates        = []string{InitUpdateAuto, InitUpdateManual}
	staleBases         = []string{StaleBaseRefuse, StaleBaseSync}
	prProviders        = []string{PRGitHub, PRBitbucketCloud}
	taskManagers       = []string{TaskManagerNone, TaskManagerJira}
	issueTrackers      = []string{IssueTrackerNone, IssueTrackerGitHub}
	bitbucketAuths     = []string{BitbucketAuthBasic, BitbucketAuthBearer}
	uiProgresses       = []string{UIProgressAuto, UIProgressNever}
)

// Config is the effective configuration.
type Config struct {
	Log     LogConfig     `koanf:"log" json:"log"`
	Project ProjectConfig `koanf:"project" json:"project"`
	Storage StorageConfig `koanf:"storage" json:"storage"`
	Plan    PlanConfig    `koanf:"plan" json:"plan"`
	Loop    LoopConfig    `koanf:"loop" json:"loop"`
	Receive ReceiveConfig `koanf:"receive" json:"receive"`
	Git     GitConfig     `koanf:"git" json:"git"`
	PR      PRConfig      `koanf:"pr" json:"pr"`

	TaskManager TaskManagerConfig `koanf:"task_manager" json:"task_manager"`

	IssueTracker IssueTrackerConfig `koanf:"issue_tracker" json:"issue_tracker"`

	Harness HarnessConfig `koanf:"harness" json:"harness"`
	Steps   StepSettings  `koanf:"steps" json:"steps"`
	Init    InitConfig    `koanf:"init" json:"init"`
	Import  ImportConfig  `koanf:"import" json:"import"`
	UI      UIConfig      `koanf:"ui" json:"ui"`

	Embeddings EmbeddingsConfig `koanf:"embeddings" json:"embeddings"`
	Search     SearchConfig     `koanf:"search" json:"search"`

	Processor ProcessorConfig `koanf:"processor" json:"processor"`

	Server ServerConfig `koanf:"server" json:"server"`

	Remote RemoteConfig `koanf:"remote" json:"remote"`
}

// GitConfig controls how ralph names branches and commits and talks to git.
type GitConfig struct {
	BranchTemplate           string `koanf:"branch_template" json:"branch_template"`
	InitiativeBranchTemplate string `koanf:"initiative_branch_template" json:"initiative_branch_template"`
	CommitTemplate           string `koanf:"commit_template" json:"commit_template"`
	CommitTrailer            bool   `koanf:"commit_trailer" json:"commit_trailer"`
	CommitCardTrailer        bool   `koanf:"commit_card_trailer" json:"commit_card_trailer"`
	Remote                   string `koanf:"remote" json:"remote"`
	StaleBase                string `koanf:"stale_base" json:"stale_base"`
}

// PRConfig controls opening pull requests.
type PRConfig struct {
	Provider       string               `koanf:"provider" json:"provider"`
	Draft          bool                 `koanf:"draft" json:"draft"`
	Timeout        time.Duration        `koanf:"timeout" json:"timeout"`
	GitHub         GitHubConfig         `koanf:"github" json:"github"`
	BitbucketCloud BitbucketCloudConfig `koanf:"bitbucket_cloud" json:"bitbucket_cloud"`
}

// IssueTrackerConfig selects the tracker that issues are read from and
// progress is written back to.
type IssueTrackerConfig struct {
	Provider string        `koanf:"provider" json:"provider"`
	Timeout  time.Duration `koanf:"timeout" json:"timeout"`
	// WriteBack is the one switch for everything ralph writes to an issue.
	WriteBack bool                     `koanf:"write_back" json:"write_back"`
	GitHub    IssueTrackerGitHubConfig `koanf:"github" json:"github"`
}

// WritesBack reports whether ralph may write to source issues.
func (c IssueTrackerConfig) WritesBack() bool {
	return c.Provider != IssueTrackerNone && c.WriteBack
}

// IssueTrackerGitHubConfig names the credential for GitHub Issues.
type IssueTrackerGitHubConfig struct {
	TokenEnv string `koanf:"token_env" json:"token_env"`
}

func (i IssueTrackerConfig) validate() []error {
	var errs []error
	if !slices.Contains(issueTrackers, i.Provider) {
		errs = append(errs, fmt.Errorf("issue_tracker.provider: %q is not valid; allowed values: %s", i.Provider, strings.Join(issueTrackers, ", ")))
	}
	if i.Timeout <= 0 {
		errs = append(errs, fmt.Errorf("issue_tracker.timeout: %s is not valid; it must be positive", i.Timeout))
	}
	if i.Provider == IssueTrackerGitHub && strings.TrimSpace(i.GitHub.TokenEnv) == "" {
		errs = append(errs, errors.New("issue_tracker.github.token_env: must name an environment variable"))
	}
	return errs
}

// TaskManagerConfig selects the task tracker that mirrors ralph's plan.
type TaskManagerConfig struct {
	Provider  string        `koanf:"provider" json:"provider"`
	Timeout   time.Duration `koanf:"timeout" json:"timeout"`
	CardKinds []string      `koanf:"card_kinds" json:"card_kinds"`
	// StoreID stamps this clone's cards; empty uses the identifier kept in
	// the store. Validate normalises it.
	StoreID string     `koanf:"store_id" json:"store_id"`
	Jira    JiraConfig `koanf:"jira" json:"jira"`
}

// JiraConfig locates the Jira Cloud project and names the credential
// variables.
type JiraConfig struct {
	BaseURL    string         `koanf:"base_url" json:"base_url"`
	ProjectKey string         `koanf:"project_key" json:"project_key"`
	EmailEnv   string         `koanf:"email_env" json:"email_env"`
	TokenEnv   string         `koanf:"token_env" json:"token_env"`
	IssueTypes JiraIssueTypes `koanf:"issue_types" json:"issue_types"`
	Labels     []string       `koanf:"labels" json:"labels"`

	// StatusMap maps a ralph status to the Jira status names to move a card
	// through, in order. An empty list leaves cards where they are.
	StatusMap      map[string][]string `koanf:"status_map" json:"status_map"`
	CanceledStatus string              `koanf:"canceled_status" json:"canceled_status"`

	// OriginalEstimate is the placeholder given to a card with no estimate
	// before it moves, per kind. Empty sets nothing.
	OriginalEstimate JiraOriginalEstimate `koanf:"original_estimate" json:"original_estimate"`

	Sprint JiraSprint `koanf:"sprint" json:"sprint"`

	// AssignOnStart assigns a card to the API token's user when its card
	// moves to in progress.
	AssignOnStart bool `koanf:"assign_on_start" json:"assign_on_start"`
}

// Moments a milestone card can be added to a sprint.
const (
	SprintWhenCreated = "created"
	SprintWhenStarted = "started"
)

// JiraSprint turns on adding a milestone's card to a sprint of a Jira Software
// board. Board 0 means off.
type JiraSprint struct {
	Board int    `koanf:"board" json:"board"`
	When  string `koanf:"when" json:"when"`
}

// JiraOriginalEstimate holds a Jira duration for each kind of card.
type JiraOriginalEstimate struct {
	Initiative string `koanf:"initiative" json:"initiative"`
	Milestone  string `koanf:"milestone" json:"milestone"`
	Task       string `koanf:"task" json:"task"`
}

var storeIDRE = regexp.MustCompile(`^[a-z0-9]{2,6}$`)

var jiraDurationRE = regexp.MustCompile(`^[0-9]+[wdhm]( [0-9]+[wdhm])*$`)

// JiraIssueTypes names the Jira issue type used for each kind of card.
type JiraIssueTypes struct {
	Initiative string `koanf:"initiative" json:"initiative"`
	Milestone  string `koanf:"milestone" json:"milestone"`
	Task       string `koanf:"task" json:"task"`
}

func (j JiraConfig) validate() []error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if u, err := url.Parse(j.BaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		bad("task_manager.jira.base_url: %q is not valid; it must be an http or https URL with a host", j.BaseURL)
	}
	if strings.TrimSpace(j.ProjectKey) == "" {
		bad("task_manager.jira.project_key: must not be empty")
	}
	if strings.TrimSpace(j.EmailEnv) == "" {
		bad("task_manager.jira.email_env: must name an environment variable")
	}
	if strings.TrimSpace(j.TokenEnv) == "" {
		bad("task_manager.jira.token_env: must name an environment variable")
	}
	for _, it := range []struct{ kind, name string }{{"initiative", j.IssueTypes.Initiative}, {"milestone", j.IssueTypes.Milestone}, {"task", j.IssueTypes.Task}} {
		if strings.TrimSpace(it.name) == "" {
			bad("task_manager.jira.issue_types.%s: must not be empty", it.kind)
		}
	}
	for _, l := range j.Labels {
		if l == "" || strings.IndexFunc(l, unicode.IsSpace) >= 0 {
			bad("task_manager.jira.labels: %q is not valid; a label must be non-empty and contain no whitespace", l)
		}
	}
	for _, e := range []struct{ kind, value string }{{"initiative", j.OriginalEstimate.Initiative}, {"milestone", j.OriginalEstimate.Milestone}, {"task", j.OriginalEstimate.Task}} {
		if e.value != "" && !jiraDurationRE.MatchString(e.value) {
			bad("task_manager.jira.original_estimate.%s: %q is not a Jira duration such as 5m, 2h, or 1d 4h", e.kind, e.value)
		}
	}
	if j.Sprint.Board < 0 {
		bad("task_manager.jira.sprint.board: %d is not valid; it must be a board ID, or 0 for off", j.Sprint.Board)
	}
	if j.Sprint.When != SprintWhenCreated && j.Sprint.When != SprintWhenStarted {
		bad("task_manager.jira.sprint.when: %q is not valid; it must be %s or %s", j.Sprint.When, SprintWhenCreated, SprintWhenStarted)
	}
	return append(errs, j.validateStatusMap()...)
}

// statusMapKey is the settings key under which status_map entries sit.
const statusMapKey = "task_manager.jira.status_map"

func (j JiraConfig) validateStatusMap() []error {
	var errs []error
	keys := make([]string, 0, len(j.StatusMap))
	for k := range j.StatusMap {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		switch s := domain.Status(k); {
		case s == domain.StatusCancelled:
			errs = append(errs, fmt.Errorf("%s: %s is not a valid key; set task_manager.jira.canceled_status for cancelled work", statusMapKey, k))
			continue
		case !s.Valid():
			errs = append(errs, fmt.Errorf("%s: %q is not a valid key; allowed keys: PROPOSED, TODO, IN_PROGRESS, BLOCKED, DONE", statusMapKey, k))
			continue
		}
		names := j.StatusMap[k]
		blank := 0
		for _, n := range names {
			if strings.TrimSpace(n) == "" {
				blank++
			}
		}
		if blank > 0 && blank < len(names) {
			errs = append(errs, fmt.Errorf("%s.%s: every status name must be non-empty; use an empty value to stop %s from moving cards", statusMapKey, k, k))
		}
	}
	return errs
}

// HasCardKind reports whether resources of the kind get a card.
func (c TaskManagerConfig) HasCardKind(kind string) bool {
	return slices.Contains(c.CardKinds, kind)
}

// cardKindParents maps each kind that may get a card to the kind whose card it
// needs; initiatives have none.
var cardKindParents = map[string]string{"initiative": "", "milestone": "initiative", "task": "milestone"}

func (c TaskManagerConfig) validateCardKinds() []error {
	var errs []error
	seen := map[string]bool{}
	for _, k := range c.CardKinds {
		_, known := cardKindParents[k]
		switch {
		case !known:
			errs = append(errs, fmt.Errorf("task_manager.card_kinds: %q is not valid; allowed values: initiative, milestone, task", k))
		case seen[k]:
			errs = append(errs, fmt.Errorf("task_manager.card_kinds: %s is listed more than once", k))
		}
		seen[k] = true
	}
	for _, k := range []string{"milestone", "task"} {
		if seen[k] && !seen[cardKindParents[k]] {
			errs = append(errs, fmt.Errorf("task_manager.card_kinds: %s needs %s to be listed too", k, cardKindParents[k]))
		}
	}
	return errs
}

// GitHubConfig locates the GitHub repository and names the token variable.
type GitHubConfig struct {
	Owner    string `koanf:"owner" json:"owner"`
	Repo     string `koanf:"repo" json:"repo"`
	TokenEnv string `koanf:"token_env" json:"token_env"`
}

// BitbucketCloudConfig locates the Bitbucket Cloud repository and names the
// credential variables.
type BitbucketCloudConfig struct {
	Workspace string `koanf:"workspace" json:"workspace"`
	RepoSlug  string `koanf:"repo_slug" json:"repo_slug"`
	Auth      string `koanf:"auth" json:"auth"`
	EmailEnv  string `koanf:"email_env" json:"email_env"`
	TokenEnv  string `koanf:"token_env" json:"token_env"`
}

// UIConfig controls what commands show besides their results.
type UIConfig struct {
	Progress string `koanf:"progress" json:"progress"`
}

// ImportConfig controls ralph import.
type ImportConfig struct {
	MaxFileBytes int `koanf:"max_file_bytes" json:"max_file_bytes"`
}

// HarnessConfig selects the agent harness.
type HarnessConfig struct {
	Default    string           `koanf:"default" json:"default"`
	ClaudeCode ClaudeCodeConfig `koanf:"claude_code" json:"claude_code"`
}

// ClaudeCodeConfig controls the Claude Code harness.
type ClaudeCodeConfig struct {
	Binary         string   `koanf:"binary" json:"binary"`
	Model          string   `koanf:"model" json:"model"`
	PermissionMode string   `koanf:"permission_mode" json:"permission_mode"`
	MaxBudgetUSD   float64  `koanf:"max_budget_usd" json:"max_budget_usd"`
	ExtraArgs      []string `koanf:"extra_args" json:"extra_args"`
}

// StepSettings holds the per-step harness and model overrides.
type StepSettings struct {
	Loop StepConfig `koanf:"loop" json:"loop"`
}

// StepConfig overrides the harness and model for one step; empty values
// inherit.
type StepConfig struct {
	Harness string `koanf:"harness" json:"harness"`
	Model   string `koanf:"model" json:"model"`
}

// Step returns the overrides configured for step.
func (s StepSettings) Step(step Step) (StepConfig, error) {
	switch step {
	case StepLoop:
		return s.Loop, nil
	}
	return StepConfig{}, fmt.Errorf("unknown step %q", step)
}

// StepResolution is the effective harness and model for a step.
type StepResolution struct {
	Step    Step   `json:"step"`
	Harness string `json:"harness"`
	Model   string `json:"model,omitempty"`
}

// ResolveStep applies the step's overrides on top of harness.default and the
// resolved harness's own model.
func (c *Config) ResolveStep(step Step) (StepResolution, error) {
	sc, err := c.Steps.Step(step)
	if err != nil {
		return StepResolution{}, err
	}
	r := StepResolution{Step: step, Harness: sc.Harness, Model: sc.Model}
	if r.Harness == "" {
		r.Harness = c.Harness.Default
	}
	if r.Model == "" {
		switch r.Harness {
		case HarnessClaudeCode:
			r.Model = c.Harness.ClaudeCode.Model
		default:
			return StepResolution{}, fmt.Errorf("unknown harness %q", r.Harness)
		}
	}
	return r, nil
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

// ProcessorConfig controls the processor that embeds queued text and delivers events.
type ProcessorConfig struct {
	Interval    time.Duration `koanf:"interval" json:"interval"`
	Auto        bool          `koanf:"auto" json:"auto"`
	AutoTimeout time.Duration `koanf:"auto_timeout" json:"auto_timeout"`
}

// ServerConfig controls ralph serve.
type ServerConfig struct {
	Listen            string        `koanf:"listen" json:"listen"`
	ReadHeaderTimeout time.Duration `koanf:"read_header_timeout" json:"read_header_timeout"`
	ReadTimeout       time.Duration `koanf:"read_timeout" json:"read_timeout"`
	WriteTimeout      time.Duration `koanf:"write_timeout" json:"write_timeout"`
	IdleTimeout       time.Duration `koanf:"idle_timeout" json:"idle_timeout"`
	ShutdownTimeout   time.Duration `koanf:"shutdown_timeout" json:"shutdown_timeout"`
	MaxBodyBytes      int64         `koanf:"max_body_bytes" json:"max_body_bytes"`
	Processor         bool          `koanf:"processor" json:"processor"`
	PublicHosts       []string      `koanf:"public_hosts" json:"public_hosts"`
}

var hostNameRE = regexp.MustCompile(`^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)*$`)

// ParseHost splits a host name or IP address, an IPv6 one in brackets, from the
// port that may follow it. host is in a form that can be compared, and port is 0
// when there is none.
func ParseHost(s string) (host string, port uint16, ok bool) {
	host = s
	// A colon before the closing bracket is part of an IPv6 address.
	if i := strings.LastIndexByte(s, ':'); i > strings.LastIndexByte(s, ']') {
		n, err := strconv.ParseUint(s[i+1:], 10, 16)
		if err != nil || n == 0 {
			return "", 0, false
		}
		host, port = s[:i], uint16(n)
	}
	if inner, bracketed := strings.CutPrefix(host, "["); bracketed {
		inner, closed := strings.CutSuffix(inner, "]")
		addr, err := netip.ParseAddr(inner)
		if !closed || err != nil || !addr.Is6() || addr.Zone() != "" {
			return "", 0, false
		}
		return addr.String(), port, true
	}
	if !hostNameRE.MatchString(host) {
		return "", 0, false
	}
	return strings.ToLower(host), port, true
}

func (s ServerConfig) validate() []error {
	var errs []error
	_, port, err := net.SplitHostPort(s.Listen)
	if err == nil {
		_, err = strconv.ParseUint(port, 10, 16)
	}
	if err != nil {
		errs = append(errs, fmt.Errorf("server.listen: %q is not valid; it must be host:port with a port from 0 to 65535", s.Listen))
	}
	for _, t := range []struct {
		key   string
		value time.Duration
	}{
		{"read_header_timeout", s.ReadHeaderTimeout},
		{"read_timeout", s.ReadTimeout},
		{"write_timeout", s.WriteTimeout},
		{"idle_timeout", s.IdleTimeout},
		{"shutdown_timeout", s.ShutdownTimeout},
	} {
		if t.value <= 0 {
			errs = append(errs, fmt.Errorf("server.%s: %s is not valid; it must be positive", t.key, t.value))
		}
	}
	if s.MaxBodyBytes < 1 {
		errs = append(errs, fmt.Errorf("server.max_body_bytes: %d is not valid; it must be at least 1", s.MaxBodyBytes))
	}
	for _, h := range s.PublicHosts {
		if _, _, ok := ParseHost(h); !ok {
			errs = append(errs, fmt.Errorf("server.public_hosts: %q is not valid; it must be a host name or IP address, an IPv6 one in brackets, optionally with :port, and no scheme, path or wildcard", h))
		}
	}
	return errs
}

// RemoteConfig names the hosted ralph a clone is connected to; it is connected
// when URL is set.
type RemoteConfig struct {
	URL           string        `koanf:"url" json:"url"`
	Project       string        `koanf:"project" json:"project"`
	KeyEnv        string        `koanf:"key_env" json:"key_env"`
	Repository    string        `koanf:"repository" json:"repository"`
	PushAfterTask bool          `koanf:"push_after_task" json:"push_after_task"`
	Timeout       time.Duration `koanf:"timeout" json:"timeout"`
}

// CheckRemoteURL reports why raw cannot be the address of a server. The error
// never repeats raw, which may hold a secret.
func CheckRemoteURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return errors.New("must be an absolute http or https URL with a host")
	}
	// The raw text is searched because the parser drops an empty fragment.
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") {
		return errors.New("must not carry credentials, a query or a fragment")
	}
	if host := u.Hostname(); u.Scheme == "http" && host != "localhost" && !net.ParseIP(host).IsLoopback() {
		return errors.New("must use https; plain http is allowed only to a loopback address")
	}
	return nil
}

// Validate reports every setting of r that cannot be used.
func (r RemoteConfig) Validate() error { return errors.Join(r.validate()...) }

func (r RemoteConfig) validate() []error {
	var errs []error
	if r.Timeout <= 0 {
		errs = append(errs, fmt.Errorf("remote.timeout: %s is not valid; it must be positive", r.Timeout))
	}
	if r.Project != "" && domain.ValidateSlug(r.Project) != nil {
		errs = append(errs, fmt.Errorf("remote.project: %q is not valid; it must be a slug of at most %d characters: lowercase letters and digits separated by single dashes", r.Project, domain.MaxSlugLen))
	}
	if r.URL == "" {
		return errs
	}
	if err := CheckRemoteURL(r.URL); err != nil {
		errs = append(errs, fmt.Errorf("remote.url: %w", err))
	}
	if r.Project == "" {
		errs = append(errs, errors.New("remote.project: must be set when remote.url is"))
	}
	// The value is not repeated: it may be a key put here by mistake.
	if r.KeyEnv == "" || strings.ContainsFunc(r.KeyEnv, func(c rune) bool { return c == '=' || unicode.IsSpace(c) || unicode.IsControl(c) }) {
		errs = append(errs, errors.New("remote.key_env: must name an environment variable"))
	}
	return errs
}

// EmbeddingsConfig controls how entity text is embedded for search.
type EmbeddingsConfig struct {
	Provider string        `koanf:"provider" json:"provider"`
	Timeout  time.Duration `koanf:"timeout" json:"timeout"`
	Chunk    ChunkConfig   `koanf:"chunk" json:"chunk"`
	Ollama   OllamaConfig  `koanf:"ollama" json:"ollama"`
	Vertex   VertexConfig  `koanf:"vertex" json:"vertex"`
}

// OllamaConfig locates the Ollama server and model used when the provider is
// ollama.
type OllamaConfig struct {
	BaseURL        string `koanf:"base_url" json:"base_url"`
	Model          string `koanf:"model" json:"model"`
	QueryPrefix    string `koanf:"query_prefix" json:"query_prefix"`
	DocumentPrefix string `koanf:"document_prefix" json:"document_prefix"`
}

// VertexConfig names the Google Cloud project, region and model used when the
// provider is vertex. It has no endpoint or credential setting, so that a
// config file cannot redirect Google credentials.
type VertexConfig struct {
	Project    string `koanf:"project" json:"project"`
	Location   string `koanf:"location" json:"location"`
	Model      string `koanf:"model" json:"model"`
	Dimensions int    `koanf:"dimensions" json:"dimensions"`
}

var (
	vertexProjectRE = regexp.MustCompile(`^(?:[a-z0-9.-]+:)?[a-z0-9][a-z0-9-]*$`)
	// The SDK builds the hostname from the location, so it must not be able to
	// name another host.
	vertexLocationRE = regexp.MustCompile(`^[a-z]+-[a-z]+[0-9]+$`)
)

func (v VertexConfig) validate(storage StorageConfig) []error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	switch {
	case v.Project == "":
		bad("embeddings.vertex.project: must be set to a Google Cloud project ID")
	case !vertexProjectRE.MatchString(v.Project):
		bad("embeddings.vertex.project: %q is not a valid Google Cloud project ID", v.Project)
	}
	const regions = "the model is served from regions such as us-central1, not global, us or eu"
	switch {
	case v.Location == "":
		bad("embeddings.vertex.location: must be set to a region; %s", regions)
	case !vertexLocationRE.MatchString(v.Location):
		bad("embeddings.vertex.location: %q is not a region; %s", v.Location, regions)
	}
	if v.Model != vertexModel {
		bad("embeddings.vertex.model: %q is not supported; it must be %s, as gemini-embedding-2 and other models are not supported", v.Model, vertexModel)
	}
	switch {
	case v.Dimensions < minVertexDimensions || v.Dimensions > maxVertexDimensions:
		bad("embeddings.vertex.dimensions: %d is not valid; it must be from %d to %d", v.Dimensions, minVertexDimensions, maxVertexDimensions)
	case storage.Driver == StorageDriverPostgres && !slices.Contains(storage.Postgres.VectorDimensions, v.Dimensions):
		bad("embeddings.vertex.dimensions: %d is not listed in storage.postgres.vector_dimensions; add it there and run `%s db migrate` (the Postgres store indexes at most %d)", v.Dimensions, names.Binary, maxVectorDimensions)
	}
	return errs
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
	MaxIterations  int    `koanf:"max_iterations" json:"max_iterations"`
	StallThreshold int    `koanf:"stall_threshold" json:"stall_threshold"`
	CommitPerTask  bool   `koanf:"commit_per_task" json:"commit_per_task"`
	PromptTemplate string `koanf:"prompt_template" json:"prompt_template"`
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

// StorageConfig selects and locates the database.
type StorageConfig struct {
	Driver          string         `koanf:"driver" json:"driver"`
	Path            string         `koanf:"path" json:"path"`
	AllowUnsafePath bool           `koanf:"allow_unsafe_path" json:"allow_unsafe_path"`
	Postgres        PostgresConfig `koanf:"postgres" json:"postgres"`
}

// PostgresConfig names the connection URL variable and the checkout's project.
type PostgresConfig struct {
	URLEnv           string `koanf:"url_env" json:"url_env"`
	Project          string `koanf:"project" json:"project"`
	VectorDimensions []int  `koanf:"vector_dimensions" json:"vector_dimensions"`
}

func (s StorageConfig) validate() []error {
	var errs []error
	if !slices.Contains(storageDrivers, s.Driver) {
		errs = append(errs, fmt.Errorf("storage.driver: %q is not valid; allowed values: %s", s.Driver, strings.Join(storageDrivers, ", ")))
	}
	p := s.Postgres
	if s.Driver == StorageDriverPostgres && strings.TrimSpace(p.URLEnv) == "" {
		errs = append(errs, errors.New("storage.postgres.url_env: must name an environment variable"))
	}
	if p.Project != "" && domain.ValidateSlug(p.Project) != nil {
		errs = append(errs, fmt.Errorf("storage.postgres.project: %q is not valid; it must be a slug of at most %d characters: lowercase letters and digits separated by single dashes", p.Project, domain.MaxSlugLen))
	}
	seen := map[int]bool{}
	for _, d := range p.VectorDimensions {
		switch {
		case d < 1 || d > maxVectorDimensions:
			errs = append(errs, fmt.Errorf("storage.postgres.vector_dimensions: %d is not valid; it must be from 1 to %d", d, maxVectorDimensions))
		case seen[d]:
			errs = append(errs, fmt.Errorf("storage.postgres.vector_dimensions: %d is listed more than once", d))
		}
		seen[d] = true
	}
	return errs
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

// StoreIdentity names the store StoragePath opens, the same however its path is
// spelled.
func StoreIdentity(projectDir string, c *Config) string {
	return resolveFile(StoragePath(projectDir, c))
}

// LoopLockPath returns the loop's lock file. In a connected clone and with the
// postgres driver it is loop.lock in the project's state directory. Otherwise it
// follows the database file with symlinks resolved, not the spelling of
// storage.path, so that the checkouts sharing a database share one loop:
// loop.lock beside a ralph.db in a state directory, else
// <database file>.loop.lock.
func LoopLockPath(projectDir string, c *Config) string {
	if c.Remote.URL != "" || c.Storage.Driver == StorageDriverPostgres {
		return filepath.Join(resolveFile(filepath.Join(projectDir, names.ProjectDir)), "loop.lock")
	}
	db := StoreIdentity(projectDir, c)
	dir := filepath.Dir(db)
	if filepath.Base(db) == "ralph.db" && filepath.Base(dir) == names.ProjectDir {
		return filepath.Join(dir, "loop.lock")
	}
	return db + ".loop.lock"
}

// resolveFile resolves the symlinks in path, which need not exist yet.
func resolveFile(path string) string {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		return p
	}
	if dir, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		return filepath.Join(dir, filepath.Base(path))
	}
	return path
}

// PlanConfig locates the tracked plan files.
type PlanConfig struct {
	Dir string `koanf:"dir" json:"dir"`
}

// PlanDir returns the directory of the tracked plan files: the configured
// directory joined to projectDir when relative, and .ralph/plan when unset.
func PlanDir(projectDir string, c *Config) string {
	switch d := c.Plan.Dir; {
	case d == "":
		return filepath.Join(projectDir, names.ProjectDir, "plan")
	case filepath.IsAbs(d):
		return d
	default:
		return filepath.Join(projectDir, d)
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
	errs = append(errs, c.Storage.validate()...)
	if c.Loop.StallThreshold < 0 {
		errs = append(errs, fmt.Errorf("loop.stall_threshold: %d is not valid; it must not be negative", c.Loop.StallThreshold))
	}
	if c.Loop.MaxIterations < 1 {
		errs = append(errs, fmt.Errorf("loop.max_iterations: %d is not valid; it must be at least 1", c.Loop.MaxIterations))
	}
	checkTemplate := func(key, value string) {
		if strings.TrimSpace(value) == "" {
			errs = append(errs, fmt.Errorf("%s: must not be blank", key))
		} else if _, err := template.New(key).Option("missingkey=error").Parse(value); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", key, err))
		}
	}
	checkTemplate("git.branch_template", c.Git.BranchTemplate)
	checkTemplate("git.initiative_branch_template", c.Git.InitiativeBranchTemplate)
	checkTemplate("git.commit_template", c.Git.CommitTemplate)
	if c.Git.Remote == "" || strings.IndexFunc(c.Git.Remote, unicode.IsSpace) >= 0 {
		errs = append(errs, fmt.Errorf("git.remote: %q is not valid; it must be non-blank and contain no whitespace", c.Git.Remote))
	}
	check("git.stale_base", c.Git.StaleBase, staleBases)
	errs = append(errs, c.PR.validate()...)
	errs = append(errs, c.IssueTracker.validate()...)
	check("task_manager.provider", c.TaskManager.Provider, taskManagers)
	if c.TaskManager.Timeout <= 0 {
		errs = append(errs, fmt.Errorf("task_manager.timeout: %s is not valid; it must be positive", c.TaskManager.Timeout))
	}
	errs = append(errs, c.TaskManager.validateCardKinds()...)
	c.TaskManager.StoreID = strings.ToLower(strings.TrimSpace(c.TaskManager.StoreID))
	if id := c.TaskManager.StoreID; id != "" && !storeIDRE.MatchString(id) {
		errs = append(errs, fmt.Errorf("task_manager.store_id: %q is not valid; it must be 2 to 6 lowercase letters or digits", id))
	}
	if c.TaskManager.Provider == TaskManagerJira {
		errs = append(errs, c.TaskManager.Jira.validate()...)
	}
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
	if c.Embeddings.Provider == "vertex" {
		errs = append(errs, c.Embeddings.Vertex.validate(c.Storage)...)
	}
	check("harness.default", c.Harness.Default, harnessNames)
	if c.Steps.Loop.Harness != "" {
		check("steps.loop.harness", c.Steps.Loop.Harness, harnessNames)
	}
	if strings.TrimSpace(c.Harness.ClaudeCode.Binary) == "" {
		errs = append(errs, errors.New("harness.claude_code.binary: must not be blank"))
	}
	if c.Harness.ClaudeCode.MaxBudgetUSD < 0 {
		errs = append(errs, fmt.Errorf("harness.claude_code.max_budget_usd: %g is not valid; it must not be negative", c.Harness.ClaudeCode.MaxBudgetUSD))
	}
	check("init.update", c.Init.Update, initUpdates)
	check("ui.progress", c.UI.Progress, uiProgresses)
	for _, p := range c.Init.Ignore {
		if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, `\`) || slices.Contains(strings.Split(p, "/"), "..") {
			errs = append(errs, fmt.Errorf("init.ignore: %q must be a non-empty, slash-separated path relative to the project root and must not contain '..'", p))
		}
	}
	if c.Search.Limit < 1 {
		errs = append(errs, fmt.Errorf("search.limit: %d is not valid; it must be at least 1", c.Search.Limit))
	}
	if c.Processor.Interval <= 0 {
		errs = append(errs, fmt.Errorf("processor.interval: %s is not valid; it must be positive", c.Processor.Interval))
	}
	if c.Processor.AutoTimeout <= 0 {
		errs = append(errs, fmt.Errorf("processor.auto_timeout: %s is not valid; it must be positive", c.Processor.AutoTimeout))
	}
	if c.Import.MaxFileBytes < 1 {
		errs = append(errs, fmt.Errorf("import.max_file_bytes: %d is not valid; it must be at least 1", c.Import.MaxFileBytes))
	}
	errs = append(errs, c.Server.validate()...)
	errs = append(errs, c.Remote.validate()...)
	return errors.Join(errs...)
}

func (p PRConfig) validate() []error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if p.Provider != "" && !slices.Contains(prProviders, p.Provider) {
		bad("pr.provider: %q is not valid; allowed values: %s", p.Provider, strings.Join(prProviders, ", "))
	}
	if p.Timeout <= 0 {
		bad("pr.timeout: %s is not valid; it must be positive", p.Timeout)
	}
	b := p.BitbucketCloud
	if !slices.Contains(bitbucketAuths, b.Auth) {
		bad("pr.bitbucket_cloud.auth: %q is not valid; allowed values: %s", b.Auth, strings.Join(bitbucketAuths, ", "))
	}
	if (strings.TrimSpace(p.GitHub.Owner) == "") != (strings.TrimSpace(p.GitHub.Repo) == "") {
		bad("pr.github: set both pr.github.owner and pr.github.repo, or neither")
	}
	if (strings.TrimSpace(b.Workspace) == "") != (strings.TrimSpace(b.RepoSlug) == "") {
		bad("pr.bitbucket_cloud: set both pr.bitbucket_cloud.workspace and pr.bitbucket_cloud.repo_slug, or neither")
	}
	switch p.Provider {
	case PRGitHub:
		if strings.TrimSpace(p.GitHub.TokenEnv) == "" {
			bad("pr.github.token_env: must name an environment variable")
		}
	case PRBitbucketCloud:
		if strings.TrimSpace(b.TokenEnv) == "" {
			bad("pr.bitbucket_cloud.token_env: must name an environment variable")
		}
		if b.Auth == BitbucketAuthBasic && strings.TrimSpace(b.EmailEnv) == "" {
			bad("pr.bitbucket_cloud.email_env: must name an environment variable")
		}
	}
	return errs
}
