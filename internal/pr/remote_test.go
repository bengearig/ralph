package pr

import (
	"slices"
	"strings"
	"testing"
)

func TestParseRemoteURL(t *testing.T) {
	t.Parallel()
	ok := []struct {
		name, raw, host string
		segments        []string
	}{
		{"https", "https://github.com/o/r", "github.com", []string{"o", "r"}},
		{"https .git", "https://github.com/o/r.git", "github.com", []string{"o", "r"}},
		{"https trailing slash", "https://github.com/o/r/", "github.com", []string{"o", "r"}},
		{"https .git trailing slash", "https://github.com/o/r.git/", "github.com", []string{"o", "r"}},
		{"http", "http://github.com/o/r", "github.com", []string{"o", "r"}},
		{"https credentials", "https://user:s3cr3t-token@github.com/o/r.git", "github.com", []string{"o", "r"}},
		{"ssh", "ssh://git@github.com/o/r.git", "github.com", []string{"o", "r"}},
		{"ssh port", "ssh://git@github.com:22/o/r.git", "github.com", []string{"o", "r"}},
		{"scp-like", "git@github.com:o/r.git", "github.com", []string{"o", "r"}},
		{"scp-like no user", "github.com:o/r", "github.com", []string{"o", "r"}},
		{"upper-case host", "https://GitHub.COM/O/R", "github.com", []string{"O", "R"}},
		{"nested path", "https://gitlab.com/group/sub/repo.git", "gitlab.com", []string{"group", "sub", "repo"}},
	}
	for _, tc := range ok {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			host, segments, err := ParseRemoteURL(tc.raw)
			if err != nil {
				t.Fatal(err)
			}
			if host != tc.host || !slices.Equal(segments, tc.segments) {
				t.Errorf("got %q %q, want %q %q", host, segments, tc.host, tc.segments)
			}
			if strings.Contains(host+strings.Join(segments, "/"), "s3cr3t") {
				t.Error("credentials leaked into the result")
			}
		})
	}

	bad := []struct{ name, raw, want string }{
		{"empty", "", "empty"},
		{"file scheme", "file:///x", "scheme"},
		{"git+ssh scheme", "git+ssh://github.com/o/r", "scheme"},
		{"local path", "/home/x/repo", "local path"},
		{"no path", "https://github.com", "no repository path"},
		{"no path with credentials", "https://user:s3cr3t-token@github.com", "no repository path"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, _, err := ParseRemoteURL(tc.raw)
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "s3cr3t") {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestSplitOwnerRepo(t *testing.T) {
	t.Parallel()
	c, err := SplitOwnerRepo("git@github.com:o/r.git", "github.com")
	if err != nil {
		t.Fatal(err)
	}
	if c != (Coordinates{Namespace: "o", Repository: "r"}) {
		t.Errorf("c = %+v", c)
	}

	for name, raw := range map[string]string{
		"other host":     "https://alice:s3cr3t-token@gitlab.com/o/r.git",
		"single segment": "https://alice:s3cr3t-token@github.com/o",
		"three segments": "https://alice:s3cr3t-token@github.com/o/r/x",
		"no path":        "https://alice:s3cr3t-token@github.com",
		"bad scheme":     "ftp://alice:s3cr3t-token@github.com/o/r",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := SplitOwnerRepo(raw, "github.com")
			if err == nil {
				t.Fatal("expected an error")
			}
			if strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), "alice") {
				t.Errorf("error leaks credentials: %v", err)
			}
		})
	}

	_, err = SplitOwnerRepo("https://gitlab.com/o/r", "github.com")
	want := "remote URL gitlab.com/o/r is not a github.com repository URL (expected github.com/<owner>/<repo>)"
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}
