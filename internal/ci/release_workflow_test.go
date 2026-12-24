package ci

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type workflowFile struct {
	On          map[string]yaml.Node `yaml:"on"`
	Permissions map[string]string    `yaml:"permissions"`
	Concurrency struct {
		Group            string `yaml:"group"`
		CancelInProgress bool   `yaml:"cancel-in-progress"`
	} `yaml:"concurrency"`
	Jobs map[string]workflowJob `yaml:"jobs"`
}

type workflowJob struct {
	Needs       yaml.Node         `yaml:"needs"`
	Permissions map[string]string `yaml:"permissions"`
	Strategy    struct {
		Matrix map[string]any `yaml:"matrix"`
	} `yaml:"strategy"`
	Services map[string]workflowService `yaml:"services"`
	Env      map[string]string          `yaml:"env"`
	Steps    []workflowStep             `yaml:"steps"`
}

type workflowService struct {
	Image   string            `yaml:"image"`
	Env     map[string]string `yaml:"env"`
	Ports   []string          `yaml:"ports"`
	Options string            `yaml:"options"`
}

type workflowStep struct {
	ID    string            `yaml:"id"`
	Name  string            `yaml:"name"`
	If    string            `yaml:"if"`
	Uses  string            `yaml:"uses"`
	With  map[string]string `yaml:"with"`
	Shell string            `yaml:"shell"`
	Run   string            `yaml:"run"`
	Env   map[string]string `yaml:"env"`
}

type dispatchInput struct {
	Type     string `yaml:"type"`
	Required bool   `yaml:"required"`
	Default  any    `yaml:"default"`
}

func TestReleaseWorkflow(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf workflowFile
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}

	t.Run("tag trigger", func(t *testing.T) {
		t.Parallel()
		push, ok := wf.On["push"]
		if !ok {
			t.Fatal("no push trigger")
		}
		var p struct {
			Tags     []string `yaml:"tags"`
			Branches []string `yaml:"branches"`
		}
		if err := push.Decode(&p); err != nil {
			t.Fatal(err)
		}
		if len(p.Tags) != 1 || p.Tags[0] != "v[0-9]+.[0-9]+.[0-9]+*" || len(p.Branches) != 0 {
			t.Errorf("push = %+v, want only the tag pattern", p)
		}
	})

	t.Run("manual trigger", func(t *testing.T) {
		t.Parallel()
		node, ok := wf.On["workflow_dispatch"]
		if !ok {
			t.Fatal("no workflow_dispatch trigger")
		}
		var d struct {
			Inputs map[string]dispatchInput `yaml:"inputs"`
		}
		if err := node.Decode(&d); err != nil {
			t.Fatal(err)
		}
		if v := d.Inputs["version"]; v.Type != "string" || !v.Required {
			t.Errorf("version input = %+v, want a required string", v)
		}
		if dr := d.Inputs["dry_run"]; dr.Type != "boolean" || dr.Default != true {
			t.Errorf("dry_run input = %+v, want a boolean defaulting to true", dr)
		}
		if len(d.Inputs) != 2 {
			t.Errorf("inputs = %v, want version and dry_run only", d.Inputs)
		}
	})

	t.Run("permissions and concurrency", func(t *testing.T) {
		t.Parallel()
		if len(wf.Permissions) != 1 || wf.Permissions["contents"] != "read" {
			t.Errorf("top-level permissions = %v, want contents: read only", wf.Permissions)
		}
		if wf.Concurrency.Group != "release-${{ github.ref }}" || wf.Concurrency.CancelInProgress {
			t.Errorf("concurrency = %+v, want group release-<ref> without cancelling", wf.Concurrency)
		}
		check := wf.Jobs["check"]
		if len(check.Permissions) != 0 {
			t.Errorf("check permissions = %v, want none beyond the top level", check.Permissions)
		}
		rel := wf.Jobs["release"]
		if len(rel.Permissions) != 1 || rel.Permissions["contents"] != "write" {
			t.Errorf("release permissions = %v, want contents: write only", rel.Permissions)
		}
	})

	t.Run("release needs check", func(t *testing.T) {
		t.Parallel()
		var needs string
		node := wf.Jobs["release"].Needs
		if err := node.Decode(&needs); err != nil || needs != "check" {
			t.Errorf("release needs = %q (%v), want check", needs, err)
		}
	})

	t.Run("check job", func(t *testing.T) {
		t.Parallel()
		runs := jobRuns(wf.Jobs["check"])
		want := []string{"go build ./...", "go vet ./...", "scripts/check-test-conventions.sh", "go test -race " + sqliteNoRace + " -count=1 ./..."}
		if !slices.Equal(runs, want) {
			t.Errorf("check runs = %q, want %q", runs, want)
		}
	})

	t.Run("publishing is skipped on a dry run", func(t *testing.T) {
		t.Parallel()
		var publish, upload *workflowStep
		for _, s := range wf.Jobs["release"].Steps {
			switch {
			case strings.Contains(s.Run, "gh release create"):
				publish = &s
			case strings.HasPrefix(s.Uses, "actions/upload-artifact@"):
				upload = &s
			}
		}
		if publish == nil || upload == nil {
			t.Fatalf("publish = %v, upload = %v, want both steps", publish, upload)
		}
		if publish.If != "steps.resolve.outputs.publish == 'true'" {
			t.Errorf("publish if = %q, want it to require publish == 'true'", publish.If)
		}
		if upload.If != "steps.resolve.outputs.publish != 'true'" {
			t.Errorf("upload if = %q, want it to run when not publishing", upload.If)
		}
		for _, flag := range []string{"--verify-tag", "--generate-notes", "--prerelease"} {
			if !strings.Contains(publish.Run, flag) {
				t.Errorf("publish run lacks %s", flag)
			}
		}
	})

	t.Run("no expression in a run script", func(t *testing.T) {
		t.Parallel()
		for name, job := range wf.Jobs {
			for _, s := range job.Steps {
				for _, bad := range []string{"${{", "github.ref_name", "inputs.version"} {
					if strings.Contains(s.Run, bad) {
						t.Errorf("job %s step %q interpolates %s into a run script", name, s.Name, bad)
					}
				}
			}
		}
	})

	t.Run("only the repository token", func(t *testing.T) {
		t.Parallel()
		for _, ref := range strings.Split(string(data), "secrets.")[1:] {
			if !strings.HasPrefix(ref, "GITHUB_TOKEN") {
				t.Errorf("workflow references secrets.%.20s", ref)
			}
		}
	})
}
