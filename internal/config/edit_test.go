package config

import (
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
)

func TestSetRemote(t *testing.T) {
	t.Parallel()

	settings := []Setting{{"url", "https://ralph.example"}, {"project", "true"}}
	for name, c := range map[string]struct{ in, want string }{
		"empty": {"", "remote:\n  url: https://ralph.example\n  project: \"true\"\n"},
		"only comments, no newline at the end": {
			"# a\n# remote:",
			"# a\n# remote:\nremote:\n  url: https://ralph.example\n  project: \"true\"\n",
		},
		"other settings": {
			"log:\n  level: warn # keep\n",
			"log:\n  level: warn # keep\nremote:\n  url: https://ralph.example\n  project: \"true\"\n",
		},
		"indented file": {
			"  log:\n    level: warn\n",
			"  log:\n    level: warn\n  remote:\n    url: https://ralph.example\n    project: \"true\"\n",
		},
		"section with others": {
			"remote:\n    # by hand\n    timeout: 5s # slow\nlog:\n  level: warn\n",
			"remote:\n    # by hand\n    timeout: 5s # slow\n    url: https://ralph.example\n    project: \"true\"\nlog:\n  level: warn\n",
		},
		"empty section": {
			"remote: # server\nlog:\n  level: warn\n",
			"remote: # server\n  url: https://ralph.example\n  project: \"true\"\nlog:\n  level: warn\n",
		},
		"replaced values keep their comments": {
			"remote:\n  url:   \"https://old.example/#\"  # was # here\n  project: 'it''s' # q\n",
			"remote:\n  url:   https://ralph.example  # was # here\n  project: \"true\" # q\n",
		},
		"missing values": {
			"remote:\n  url:\n  project: # none yet\n",
			"remote:\n  url: https://ralph.example\n  project: \"true\" # none yet\n",
		},
		"equal values stay as written": {
			"remote:\n  url: 'https://ralph.example'\n  project: \"true\"\n",
			"remote:\n  url: 'https://ralph.example'\n  project: \"true\"\n",
		},
		"dotted keys": {
			"remote.url: https://old.example\nremote.project: old\n",
			"remote.url: https://ralph.example\nremote.project: \"true\"\n",
		},
		"carriage returns": {
			"remote:\r\n  url: https://old.example\r\n",
			"remote:\r\n  url: https://ralph.example\r\n  project: \"true\"\r\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := SetRemote([]byte(c.in), settings)
			if err != nil || string(got) != c.want {
				t.Errorf("SetRemote(%q) = %q, %v; want %q", c.in, got, err, c.want)
			}
		})
	}
}

func TestSetRemoteRefusesWhatItCannotKeep(t *testing.T) {
	t.Parallel()

	for name, in := range map[string]string{
		"flow section":      "remote: {timeout: 5s}\n",
		"flow document":     "{log: {level: warn}}\n",
		"section not a map": "remote: yes\n",
		"null section":      "remote: null\n",
		"block value":       "remote:\n  url: |\n    https://old.example\n",
		"multi-line value":  "remote:\n  url: https://old.example\n    more\n",
		"several documents": "log:\n  level: warn\n---\nlog:\n  level: info\n",
		"ended document":    "log:\n  level: warn\n...\n",
		"not YAML":          "remote: [\n",
		"a list":            "- a\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := SetRemote([]byte(in), []Setting{{"url", "https://ralph.example"}})
			if !errors.Is(err, domain.ErrInvalid) {
				t.Errorf("SetRemote(%q) = %q, %v; want ErrInvalid", in, got, err)
			}
		})
	}
}

func TestSetRemoteOfTheTemplate(t *testing.T) {
	t.Parallel()

	got, err := SetRemote(Template(), []Setting{{"url", "https://ralph.example"}, {"repository", "a: b #c"}})
	if err != nil || !strings.HasPrefix(string(got), string(Template())) {
		t.Fatalf("SetRemote = %q, %v", got, err)
	}
	read, err := FileRemote(got)
	want := map[string]string{"url": "https://ralph.example", "repository": "a: b #c"}
	if err != nil || !maps.Equal(read, want) {
		t.Errorf("FileRemote = %v, %v; want %v", read, err, want)
	}
}
