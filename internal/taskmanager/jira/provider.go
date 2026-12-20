// Package jira is the Jira Cloud task manager provider.
package jira

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/taskmanager/jira/adf"
)

const (
	maxSummaryRunes     = 255
	maxDescriptionRunes = 30000
	truncatedNote       = "\n\n_(truncated, see ralph)_"
	storeLabelPrefix    = "ralph-store-"
)

var (
	_ taskmanager.Provider    = (*Provider)(nil)
	_ taskmanager.SprintAdder = (*Provider)(nil)
	_ taskmanager.Preflighter = (*Provider)(nil)
	_ taskmanager.CardFinder  = (*Provider)(nil)
)

func init() {
	taskmanager.Register(config.TaskManagerJira, func(cfg *config.Config, env func(string) (string, bool)) (taskmanager.Provider, error) {
		return NewProvider(cfg.TaskManager.Jira, cfg.TaskManager.Timeout, env, nil), nil
	})
}

// Provider maps ralph resources onto Jira cards.
type Provider struct {
	cfg        config.JiraConfig
	timeout    time.Duration
	env        func(string) (string, bool)
	httpClient *http.Client

	mu          sync.Mutex
	client      *Client
	currentUser *User
}

// NewProvider never fails and never reads credentials; the client is built on
// first use.
func NewProvider(cfg config.JiraConfig, timeout time.Duration, env func(string) (string, bool), httpClient *http.Client) *Provider {
	return &Provider{cfg: cfg, timeout: timeout, env: env, httpClient: httpClient}
}

func (p *Provider) Name() string { return config.TaskManagerJira }

// Validate reports every problem at once, without network calls.
func (p *Provider) Validate() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	c := p.cfg
	if u, err := url.Parse(c.BaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		bad("task_manager.jira.base_url: %q is not valid; it must be an http or https URL with a host", c.BaseURL)
	}
	if strings.TrimSpace(c.ProjectKey) == "" {
		bad("task_manager.jira.project_key: must not be empty")
	}
	for _, it := range []struct{ kind, name string }{{"initiative", c.IssueTypes.Initiative}, {"milestone", c.IssueTypes.Milestone}, {"task", c.IssueTypes.Task}} {
		if strings.TrimSpace(it.name) == "" {
			bad("task_manager.jira.issue_types.%s: must not be empty", it.kind)
		}
	}
	for _, l := range c.Labels {
		if l == "" || strings.IndexFunc(l, unicode.IsSpace) >= 0 {
			bad("task_manager.jira.labels: %q is not valid; a label must be non-empty and contain no whitespace", l)
		}
	}
	for _, f := range []struct{ setting, name string }{{"email_env", c.EmailEnv}, {"token_env", c.TokenEnv}} {
		if strings.TrimSpace(f.name) == "" {
			bad("task_manager.jira.%s: must name an environment variable", f.setting)
			continue
		}
		if v, ok := p.env(f.name); !ok || strings.TrimSpace(v) == "" {
			bad("environment variable %s (task_manager.jira.%s) is not set", f.name, f.setting)
		}
	}
	return errors.Join(errs...)
}

// Preflight checks that the configured issue types exist in the project and,
// where Jira reports hierarchy levels, that each parent type sits exactly one
// level above its child. It reports every problem at once.
func (p *Provider) Preflight(ctx context.Context) error {
	c, err := p.getClient()
	if err != nil {
		return err
	}
	types, err := c.ProjectIssueTypes(ctx, p.cfg.ProjectKey)
	if err != nil {
		return err
	}
	byName := make(map[string]IssueType, len(types))
	names := make([]string, 0, len(types))
	for _, t := range types {
		byName[t.Name] = t
		names = append(names, t.Name)
	}
	slices.Sort(names)

	configured := []struct{ setting, name string }{
		{"initiative", p.cfg.IssueTypes.Initiative},
		{"milestone", p.cfg.IssueTypes.Milestone},
		{"task", p.cfg.IssueTypes.Task},
	}
	var errs []error
	found := make([]IssueType, len(configured))
	present := make([]bool, len(configured))
	for i, it := range configured {
		t, ok := byName[it.name]
		if !ok {
			errs = append(errs, fmt.Errorf("task_manager.jira.issue_types.%s: %q is not an issue type of project %s; it has: %s",
				it.setting, it.name, p.cfg.ProjectKey, strings.Join(names, ", ")))
			continue
		}
		found[i], present[i] = t, true
	}
	for i := 0; i+1 < len(configured); i++ {
		if !present[i] || !present[i+1] {
			continue
		}
		parent, child := found[i], found[i+1]
		if parent.Level == nil || child.Level == nil || *parent.Level == *child.Level+1 {
			continue
		}
		want := *child.Level + 1
		var fits []string
		for _, t := range types {
			if t.Level != nil && *t.Level == want {
				fits = append(fits, t.Name)
			}
		}
		slices.Sort(fits)
		hint := "the project has no issue type at that level"
		if len(fits) > 0 {
			hint = "the project has: " + strings.Join(fits, ", ")
		}
		errs = append(errs, fmt.Errorf("task_manager.jira.issue_types.%s %q is at hierarchy level %d and issue_types.%s %q is at level %d; a parent must be exactly one level above its child, so set issue_types.%s to a type at level %d (%s) or adjust issue_types.%s",
			configured[i].setting, parent.Name, *parent.Level, configured[i+1].setting, child.Name, *child.Level,
			configured[i].setting, want, hint, configured[i+1].setting))
	}
	return errors.Join(errs...)
}

// Create creates the card for req.
func (p *Provider) Create(ctx context.Context, req taskmanager.CardRequest) (taskmanager.Card, error) {
	fields, err := p.mapRequest(req)
	if err != nil {
		return taskmanager.Card{}, err
	}
	c, err := p.getClient()
	if err != nil {
		return taskmanager.Card{}, err
	}
	key, err := c.CreateIssue(ctx, fields)
	if err != nil {
		return taskmanager.Card{}, err
	}
	return taskmanager.Card{Key: key, URL: strings.TrimRight(p.cfg.BaseURL, "/") + "/browse/" + key}, nil
}

// Update overwrites the summary and description of the card key, adds the
// store label, and moves an
// initiative's card when its parent changed.
func (p *Provider) Update(ctx context.Context, key string, req taskmanager.CardRequest) error {
	fields, err := p.mapRequest(req)
	if err != nil {
		return err
	}
	if req.Kind == domain.KindInitiative && req.ParentKey != req.PreviousParentKey {
		fields.ParentChange = ParentSet
		if req.ParentKey == "" {
			fields.ParentChange = ParentClear
		}
	}
	c, err := p.getClient()
	if err != nil {
		return err
	}
	return c.UpdateIssue(ctx, key, fields)
}

// SetStatus moves the card key along the configured path for status. A status
// with no path leaves the card alone.
func (p *Provider) SetStatus(ctx context.Context, key, status string) error {
	if p.cfg.AssignOnStart && status == string(domain.StatusInProgress) {
		if err := p.assignToTokenUser(ctx, key); err != nil {
			return err
		}
	}
	path := p.statusPath(status)
	if len(path) == 0 {
		return nil
	}
	c, err := p.getClient()
	if err != nil {
		return err
	}
	var prepare func(context.Context) error
	if e := p.cfg.OriginalEstimate; e.Initiative != "" || e.Milestone != "" || e.Task != "" {
		prepare = func(ctx context.Context) error { return c.EnsureOriginalEstimate(ctx, key, p.estimateFor) }
	}
	return c.MoveIssue(ctx, key, path, prepare)
}

// assignToTokenUser assigns an unassigned card to the token's user and never
// overwrites another assignee.
func (p *Provider) assignToTokenUser(ctx context.Context, key string) error {
	c, err := p.getClient()
	if err != nil {
		return err
	}
	me, err := p.tokenUser(ctx, c)
	if err != nil {
		return err
	}
	holder, err := c.Assignee(ctx, key)
	if err != nil {
		return err
	}
	switch {
	case holder == nil:
		return c.AssignIssue(ctx, key, me.AccountID)
	case holder.AccountID == me.AccountID:
		return nil
	}
	name := holder.DisplayName
	if name == "" {
		name = holder.AccountID
	}
	return &taskmanager.AssigneeConflictError{Key: key, Assignee: name}
}

// tokenUser caches only a successful lookup.
func (p *Provider) tokenUser(ctx context.Context, c *Client) (User, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.currentUser != nil {
		return *p.currentUser, nil
	}
	u, err := c.CurrentUser(ctx)
	if err != nil {
		return User{}, err
	}
	p.currentUser = &u
	return u, nil
}

// LinkPullRequest shows the pull request on the card as a remote link.
func (p *Provider) LinkPullRequest(ctx context.Context, key string, l taskmanager.PullRequestLink) error {
	switch {
	case strings.TrimSpace(key) == "":
		return errors.New("jira: link pull request: card key is empty")
	case strings.TrimSpace(l.ID) == "":
		return errors.New("jira: link pull request: link ID is empty")
	case strings.TrimSpace(l.URL) == "":
		return errors.New("jira: link pull request: link URL is empty")
	}
	c, err := p.getClient()
	if err != nil {
		return err
	}
	return c.AddRemoteLink(ctx, key, l)
}

// AddToSprint puts a milestone's card in the sprint named by the request when
// it is exactly one active or future sprint of the board, and otherwise in the
// board's active sprint, with a note saying why the name was not used. It does
// nothing when sprints are off or the kind or moment is not the configured
// one, and leaves a card that is in a sprint that is not closed.
func (p *Provider) AddToSprint(ctx context.Context, key string, r taskmanager.SprintRequest) (string, error) {
	board := p.cfg.Sprint.Board
	if board == 0 || r.Kind != domain.KindMilestone || r.Moment != p.cfg.Sprint.When {
		return "", nil
	}
	c, err := p.getClient()
	if err != nil {
		return "", err
	}
	current, err := c.CardSprint(ctx, key)
	if err != nil {
		return "", err
	}
	if current != nil && !strings.EqualFold(current.State, "closed") {
		return "", nil
	}
	var reason string
	if name := strings.TrimSpace(r.Sprint); name != "" {
		open, err := c.BoardSprints(ctx, board, "active,future")
		if err != nil {
			return "", err
		}
		var matches []Sprint
		for _, s := range open {
			if strings.EqualFold(strings.TrimSpace(s.Name), name) {
				matches = append(matches, s)
			}
		}
		if len(matches) == 1 {
			return "", c.AddToSprint(ctx, matches[0].ID, key)
		}
		if len(matches) == 0 {
			reason = fmt.Sprintf("sprint %q is not an open sprint on board %d", name, board)
		} else {
			reason = fmt.Sprintf("sprint %q matches more than one open sprint on board %d", name, board)
		}
	}
	active, err := c.BoardSprints(ctx, board, "active")
	if err != nil {
		if reason != "" {
			return "", fmt.Errorf("%s; the active sprint could not be used: %w", reason, err)
		}
		return "", err
	}
	if len(active) == 0 {
		if reason != "" {
			return "", fmt.Errorf("%s, and board %d has no active sprint; the card stays in the backlog", reason, board)
		}
		return "", fmt.Errorf("board %d has no active sprint; the card stays in the backlog", board)
	}
	chosen := active[0]
	for _, s := range active[1:] {
		if s.StartDate.After(chosen.StartDate) || (s.StartDate.Equal(chosen.StartDate) && s.ID > chosen.ID) {
			chosen = s
		}
	}
	if err := c.AddToSprint(ctx, chosen.ID, key); err != nil {
		return "", err
	}
	if reason != "" {
		return reason + "; the card was added to the active sprint instead", nil
	}
	return "", nil
}

// estimateFor returns the placeholder estimate for the card kind whose
// configured issue type matches issueType, or "" for none.
// FindOpenCards lists the open cards in the project that carry every
// configured label. It refuses to run without labels, which would match every
// open card in the project.
func (p *Provider) FindOpenCards(ctx context.Context, search taskmanager.CardSearch) ([]taskmanager.CardCandidate, error) {
	labels := p.labels()
	if len(labels) == 0 {
		return nil, errors.New("task_manager.jira.labels must name at least one label: without labels the search would match every open card in the project")
	}
	c, err := p.getClient()
	if err != nil {
		return nil, err
	}
	found, err := c.SearchOpenCards(ctx, p.cfg.ProjectKey, labels, search.CreatedAfter)
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(p.cfg.BaseURL, "/")
	out := make([]taskmanager.CardCandidate, len(found))
	for i, f := range found {
		out[i] = taskmanager.CardCandidate{
			Key:     f.Key,
			URL:     base + "/browse/" + f.Key,
			Summary: f.Summary,
			Status:  f.Status,
			Created: f.Created,
		}
	}
	return out, nil
}

func (p *Provider) estimateFor(issueType string) string {
	it, e := p.cfg.IssueTypes, p.cfg.OriginalEstimate
	for _, k := range []struct{ typ, estimate string }{{it.Initiative, e.Initiative}, {it.Milestone, e.Milestone}, {it.Task, e.Task}} {
		if strings.EqualFold(strings.TrimSpace(k.typ), strings.TrimSpace(issueType)) {
			return k.estimate
		}
	}
	return ""
}

func (p *Provider) statusPath(status string) []string {
	names := p.cfg.StatusMap[status]
	if domain.Status(status) == domain.StatusCancelled {
		names = []string{p.cfg.CanceledStatus}
	}
	var path []string
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" {
			path = append(path, n)
		}
	}
	return path
}

func (p *Provider) getClient() (*Client, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.client != nil {
		return p.client, nil
	}
	c, err := NewClient(p.cfg, p.timeout, p.env, p.httpClient)
	if err != nil {
		return nil, err
	}
	p.client = c
	return c, nil
}

func (p *Provider) mapRequest(req taskmanager.CardRequest) (IssueFields, error) {
	var issueType string
	switch req.Kind {
	case domain.KindInitiative:
		issueType = p.cfg.IssueTypes.Initiative
	case domain.KindMilestone:
		issueType = p.cfg.IssueTypes.Milestone
	case domain.KindTask:
		issueType = p.cfg.IssueTypes.Task
	default:
		return IssueFields{}, fmt.Errorf("jira: %s has unsupported kind %q", req.ID, req.Kind)
	}
	if req.Kind != domain.KindInitiative && req.ParentKey == "" {
		return IssueFields{}, fmt.Errorf("jira: %s needs its parent card; create the parent first", req.ID)
	}
	summary := req.ID + ": " + req.Title
	labels := p.labels()
	var addLabels []string
	if req.StoreID != "" {
		prefix := "[" + req.StoreID + "] "
		summary = prefix + truncateRunes(summary, maxSummaryRunes-utf8.RuneCountInString(prefix), "…")
		label := storeLabelPrefix + req.StoreID
		addLabels = []string{label}
		if !slices.Contains(labels, label) {
			labels = append(labels, label)
		}
	}
	return IssueFields{
		Project:     p.cfg.ProjectKey,
		IssueType:   issueType,
		Summary:     truncateRunes(summary, maxSummaryRunes, "…"),
		Description: adf.FromMarkdown(body(req)).JSON(),
		Labels:      labels,
		AddLabels:   addLabels,
		ParentKey:   req.ParentKey,
	}, nil
}

func (p *Provider) labels() []string {
	var out []string
	for _, l := range p.cfg.Labels {
		if l = strings.TrimSpace(l); l != "" && !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

// truncateRunes cuts s to max runes in total, ending with suffix when cut.
func truncateRunes(s string, max int, suffix string) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max-utf8.RuneCountInString(suffix)]) + suffix
}

func body(req taskmanager.CardRequest) string {
	desc := req.Description
	if utf8.RuneCountInString(desc) > maxDescriptionRunes {
		desc = string([]rune(desc)[:maxDescriptionRunes]) + truncatedNote
	}
	footer := "---\n\nManaged by ralph (" + req.ID + "). The summary and description are overwritten when ralph pushes changes; edit them in ralph."
	if strings.TrimSpace(desc) == "" {
		return footer
	}
	return desc + "\n\n" + footer
}
