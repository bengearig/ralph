package cli

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/doctor"
)

// secretValue is what every credential variable of these tests holds.
const secretValue = "s3cret-d0ct0r-value"

// noValues requires that doctor's output, both ways, lacks secretValue.
func noValues(e *planEnv) {
	e.t.Helper()
	for _, args := range [][]string{{"doctor"}, {"doctor", "--json"}} {
		out, _ := e.run(args...)
		if strings.Contains(out+e.errOut.String(), secretValue) {
			e.t.Errorf("%v shows a value:\n%s", args, out)
		}
	}
}

func TestDoctorServiceVariables(t *testing.T) {
	t.Parallel()
	const jira = "task_manager:\n  provider: jira\n  jira:\n    base_url: https://jira.example.test\n" +
		"    project_key: RL\n"
	for name, c := range map[string]struct {
		config string
		check  string
		// settings names the setting of each variable.
		settings map[string]string
	}{
		"github pull requests": {
			config:   "pr:\n  provider: github\n",
			check:    "services.pr",
			settings: map[string]string{"RALPH_GITHUB_TOKEN": "pr.github.token_env"},
		},
		"bitbucket with basic auth": {
			config: "pr:\n  provider: bitbucket_cloud\n",
			check:  "services.pr",
			settings: map[string]string{
				"RALPH_BITBUCKET_EMAIL": "pr.bitbucket_cloud.email_env",
				"RALPH_BITBUCKET_TOKEN": "pr.bitbucket_cloud.token_env",
			},
		},
		"bitbucket with a bearer token": {
			config:   "pr:\n  provider: bitbucket_cloud\n  bitbucket_cloud:\n    auth: bearer\n    token_env: OWN_TOKEN\n",
			check:    "services.pr",
			settings: map[string]string{"OWN_TOKEN": "pr.bitbucket_cloud.token_env"},
		},
		"github issues": {
			config:   "issue_tracker:\n  provider: github\n",
			check:    "services.issue-tracker",
			settings: map[string]string{"RALPH_GITHUB_TOKEN": "issue_tracker.github.token_env"},
		},
		"jira": {
			config: jira,
			check:  "services.task-manager",
			settings: map[string]string{
				"RALPH_JIRA_EMAIL": "task_manager.jira.email_env",
				"RALPH_JIRA_TOKEN": "task_manager.jira.token_env",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _ := doctorProject(t)
			setConfig(t, e, c.config)
			environ := e.rt.Environ
			for _, blank := range []string{"", "  "} {
				e.rt.Environ = environ
				var says []string
				for variable, setting := range c.settings {
					says = append(says, "environment variable "+variable+" ("+setting+") is not set")
					e.rt.Environ = append(e.rt.Environ, variable+"="+blank)
				}
				doctorExpect(e, map[string]expected{c.check: want(doctorWarning, says...)})
			}

			e.rt.Environ = environ
			var says []string
			for variable, setting := range c.settings {
				says = append(says, "environment variable "+variable+" ("+setting+") is set")
				e.rt.Environ = append(e.rt.Environ, variable+"="+secretValue)
			}
			doctorExpect(e, map[string]expected{c.check: want(doctorOK, says...)})
			noValues(e)
		})
	}
}

func TestDoctorWebhookSecrets(t *testing.T) {
	t.Parallel()
	e, _ := doctorProject(t)
	doctorExpect(e, map[string]expected{"services.webhooks": want(doctorOK, "no active webhooks")})

	for name, variable := range map[string]string{"ci": "HOOK_SECRET", "chat": "HOOK_SECRET", "audit": "AUDIT_SECRET"} {
		e.mustRun("webhook", "add", name, "https://hooks.example.test/"+name, "--secret-env", variable)
	}
	environ := e.rt.Environ
	e.rt.Environ = append(environ, "AUDIT_SECRET="+secretValue)
	doctorExpect(e, map[string]expected{"services.webhooks": want(doctorWarning,
		"environment variable HOOK_SECRET (secret of webhook chat) is not set",
		"environment variable HOOK_SECRET (secret of webhook ci) is not set",
		"set HOOK_SECRET where events are delivered")})
	report, _ := doctorRun(e)
	for _, c := range report.Checks {
		if c.ID == "services.webhooks" && strings.Contains(c.Message, "audit") {
			t.Errorf("a webhook with a set secret is reported: %q", c.Message)
		}
	}

	e.rt.Environ = append(environ, "AUDIT_SECRET="+secretValue, "HOOK_SECRET="+secretValue)
	doctorExpect(e, map[string]expected{"services.webhooks": want(doctorOK, "every active webhook")})
	noValues(e)
}

func TestDoctorOllama(t *testing.T) {
	t.Parallel()
	server := func(h http.HandlerFunc) string {
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		return srv.URL
	}
	serving := func(models string) string {
		return server(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/api/tags" {
				t.Errorf("request = %s %s", r.Method, r.URL.Path)
			}
			_, _ = w.Write([]byte(`{"models":[` + models + `]}`))
		})
	}
	dropping := server(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	withUser, err := url.Parse(dropping)
	if err != nil {
		t.Fatal(err)
	}
	withUser.User = url.UserPassword(secretValue, secretValue)

	for name, c := range map[string]struct {
		url  string
		want expected
	}{
		"model installed": {serving(`{"name":"tiny:latest"}`), want(doctorOK, "ollama has the model tiny")},
		"model missing": {serving(`{"name":"other:latest"}`),
			want(doctorFailure, `ollama model "tiny" is not installed`, `run "ollama pull tiny"`)},
		"unreachable": {dropping, want(doctorFailure, "ollama at "+dropping, "embeddings.ollama.base_url")},
		"unreachable with credentials in the URL": {withUser.String(), want(doctorFailure, "ollama at "+dropping)},
		"refusing": {server(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }),
			want(doctorFailure, "ollama returned 500")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _ := doctorProject(t)
			setConfig(t, e, "embeddings:\n  ollama:\n    base_url: "+c.url+"\n    model: tiny\n")
			e.rt.Environ = append(e.rt.Environ, config.EnvVar("embeddings.provider")+"=ollama")
			doctorExpect(e, map[string]expected{"services.embeddings": c.want})
			noValues(e)
		})
	}
}

func TestDoctorVertex(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		tokens tokenProvider
		want   expected
		code   int
	}{
		"working credentials": {want: want(doctorOK, "no embedding was requested")},
		"failing credentials": {
			tokens: tokenProvider{err: errors.New("token refused")},
			want: want(doctorFailure, "could not use Google credentials", "token refused",
				"gcloud auth application-default login"),
			code: exitCheckFailed,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := newVertexServer(t)
			e, _ := doctorProject(t)
			setConfig(t, e, "embeddings:\n  vertex:\n    project: test-project\n    location: test-location1\n")
			e.rt.Environ = append(e.rt.Environ, config.EnvVar("embeddings.provider")+"=vertex")

			out, err := e.runVertex(srv, c.tokens, "doctor", "--json")
			if (err != nil) != (c.code != 0) {
				t.Errorf("err = %v, want exit %d", err, c.code)
			}
			var report doctor.Report
			if err := json.Unmarshal([]byte(out), &report); err != nil {
				t.Fatalf("invalid JSON %q: %v", out, err)
			}
			var found doctor.Check
			for _, check := range report.Checks {
				if check.ID == "services.embeddings" {
					found = check
				}
			}
			if found.Status != c.want.status {
				t.Errorf("check = %+v, want %s", found, c.want.status)
			}
			for _, s := range c.want.says {
				if !strings.Contains(found.Message+"\n"+found.Fix, s) {
					t.Errorf("check = %+v, want %q", found, s)
				}
			}
			if got := srv.requested(); len(got) != 0 {
				t.Errorf("embedding requests = %v, want none", got)
			}
		})
	}
}

func TestDoctorConnectedServices(t *testing.T) {
	t.Parallel()
	e := connectedEnv(t)
	e.rt.Environ = append(e.rt.Environ, config.EnvVar("pr.provider")+"=github", "RALPH_GITHUB_TOKEN="+secretValue,
		config.EnvVar("issue_tracker.provider")+"=github", config.EnvVar("embeddings.provider")+"=ollama")
	// Other checks of this clone fail, so only the services are judged.
	out, _ := e.command("doctor", "--json")
	var report doctor.Report
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("invalid JSON %q: %v", out, err)
	}
	got := map[string]doctor.Check{}
	for _, c := range report.Checks {
		got[c.ID] = c
	}
	if c := got["services.pr"]; c.Status != doctor.OK {
		t.Errorf("services.pr = %+v, want ok", c)
	}
	for _, id := range []string{"services.issue-tracker", "services.task-manager", "services.webhooks",
		"services.embeddings", "delivery.deliveries", "delivery.index", "delivery.events"} {
		if c := got[id]; c.Status != doctor.Skipped || !strings.Contains(c.Message, "server") {
			t.Errorf("%s = %+v, want it left to the server", id, c)
		}
	}
	if strings.Contains(out, secretValue) {
		t.Errorf("output shows a value:\n%s", out)
	}
}
