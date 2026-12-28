package doctor

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/embed/ollama"
	"github.com/bengearig/ralph/internal/embed/vertex"
	"github.com/bengearig/ralph/internal/store"
)

const (
	checkServicesPR           = "services.pr"
	checkServicesIssueTracker = "services.issue-tracker"
	checkServicesTaskManager  = "services.task-manager"
	checkServicesWebhooks     = "services.webhooks"
	checkServicesEmbeddings   = "services.embeddings"
)

// services is what the checks of external services read. All but pullRequest
// apply to a server host too.
type services struct {
	cfg           *config.Config
	lookupEnv     func(string) (string, bool)
	vertexOptions []vertex.Option
}

// envSetting is a setting and the environment variable it names.
type envSetting struct{ name, variable string }

// variables warns about those of settings whose variable is unset. It never
// reports a value.
func (s *services) variables(settings ...envSetting) Finding {
	var set, unset, missing []string
	for _, e := range settings {
		named := fmt.Sprintf("environment variable %s (%s)", e.variable, e.name)
		if value, _ := s.lookupEnv(e.variable); strings.TrimSpace(value) != "" {
			set = append(set, named+" is set")
			continue
		}
		unset = append(unset, named+" is not set")
		missing = append(missing, e.variable)
	}
	if len(unset) > 0 {
		return warning(strings.Join(unset, "; "), "set "+strings.Join(missing, " and "))
	}
	return ok(strings.Join(set, "; "))
}

func (s *services) pullRequest(context.Context) Finding {
	switch s.cfg.PR.Provider {
	case config.PRGitHub:
		return s.variables(envSetting{"pr.github.token_env", s.cfg.PR.GitHub.TokenEnv})
	case config.PRBitbucketCloud:
		b := s.cfg.PR.BitbucketCloud
		var settings []envSetting
		if b.Auth == config.BitbucketAuthBasic {
			settings = append(settings, envSetting{"pr.bitbucket_cloud.email_env", b.EmailEnv})
		}
		return s.variables(append(settings, envSetting{"pr.bitbucket_cloud.token_env", b.TokenEnv})...)
	}
	return skipped("pr.provider is not set")
}

func (s *services) issueTracker(context.Context) Finding {
	if s.cfg.IssueTracker.Provider == config.IssueTrackerGitHub {
		return s.variables(envSetting{"issue_tracker.github.token_env", s.cfg.IssueTracker.GitHub.TokenEnv})
	}
	return skipped("issue_tracker.provider is none")
}

func (s *services) taskManager(context.Context) Finding {
	if s.cfg.TaskManager.Provider == config.TaskManagerJira {
		j := s.cfg.TaskManager.Jira
		return s.variables(envSetting{"task_manager.jira.email_env", j.EmailEnv},
			envSetting{"task_manager.jira.token_env", j.TokenEnv})
	}
	return skipped("task_manager.provider is none")
}

// webhooks checks the secrets of a project's active webhooks.
func (s *services) webhooks(ctx context.Context, st store.Store, projectID int64) Finding {
	ctx, cancel := context.WithTimeout(ctx, networkTimeout)
	defer cancel()
	subs, err := st.ListWebhooks(ctx, projectID, true)
	if err != nil {
		return failure(err.Error(), "resolve the problem the message names")
	}
	if len(subs) == 0 {
		return ok("no active webhooks")
	}
	var unset, missing []string
	for _, sub := range subs {
		if value, _ := s.lookupEnv(sub.SecretEnv); strings.TrimSpace(value) != "" {
			continue
		}
		unset = append(unset, fmt.Sprintf("environment variable %s (secret of webhook %s) is not set", sub.SecretEnv, sub.Name))
		if !slices.Contains(missing, sub.SecretEnv) {
			missing = append(missing, sub.SecretEnv)
		}
	}
	if len(unset) > 0 {
		return warning(strings.Join(unset, "; "), "set "+strings.Join(missing, " and ")+" where events are delivered")
	}
	return ok("the secret of every active webhook is set")
}

func (s *services) embeddings(ctx context.Context) Finding {
	ctx, cancel := context.WithTimeout(ctx, networkTimeout)
	defer cancel()
	switch s.cfg.Embeddings.Provider {
	case "ollama":
		return s.ollama(ctx)
	case "vertex":
		return s.vertex(ctx)
	}
	return skipped("embeddings.provider is none")
}

func (s *services) ollama(ctx context.Context) Finding {
	client := ollama.FromConfig(s.cfg.Embeddings)
	installed, err := client.HasModel(ctx)
	switch {
	case err != nil:
		return failure(withoutUserinfo(err.Error(), s.cfg.Embeddings.Ollama.BaseURL),
			"start Ollama, or set embeddings.ollama.base_url to a server that answers")
	case !installed:
		return failure(fmt.Sprintf("ollama model %q is not installed", client.ModelName()),
			fmt.Sprintf("run %q", "ollama pull "+client.ModelName()))
	}
	return ok(fmt.Sprintf("ollama has the model %s", client.ModelName()))
}

// withoutUserinfo removes from message the credentials a URL may carry.
func withoutUserinfo(message, rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.User == nil {
		return message
	}
	u.User = nil
	return strings.ReplaceAll(message, strings.TrimRight(rawURL, "/"), strings.TrimRight(u.String(), "/"))
}

func (s *services) vertex(ctx context.Context) Finding {
	if err := vertex.FromConfig(s.cfg.Embeddings, nil, s.vertexOptions...).CheckCredentials(ctx); err != nil {
		return failure(err.Error(), `set up Application Default Credentials, for example with `+
			`"gcloud auth application-default login", or check the network if Google cannot be reached`)
	}
	return ok("Google credentials give a token; no embedding was requested")
}
