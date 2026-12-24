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

func TestSameRepository(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		a, b string
		want bool
	}{
		"https and scp-like":  {"https://example.com/o/r.git", "git@example.com:o/r", true},
		"ssh and host case":   {"ssh://git@EXAMPLE.com:22/o/r", "http://example.com/o/r/", true},
		"nested path":         {"https://example.com/g/s/r", "git@example.com:g/s/r.git", true},
		"other host":          {"https://example.com/o/r", "https://example.org/o/r", false},
		"other owner case":    {"https://example.com/o/r", "https://example.com/O/r", false},
		"other name case":     {"https://example.com/o/r", "https://example.com/o/R", false},
		"other depth":         {"https://example.com/o/r", "https://example.com/g/o/r", false},
		"one unparseable":     {"https://example.com/o/r", "/o/r", false},
		"both empty":          {"", "", false},
		"same but unparsable": {"/srv/r", "/srv/r", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := SameRepository(tc.a, tc.b); got != tc.want {
				t.Errorf("SameRepository(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

func TestCarriesCredentials(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		raw  string
		want bool
	}{
		"empty":                              {"", false},
		"https":                              {"https://github.com/o/r.git", false},
		"https port":                         {"https://example.com:8443/o/r", false},
		"http":                               {"http://github.com/o/r", false},
		"at in the path":                     {"https://example.com/o/r@v2", false},
		"encoded query mark":                 {"https://example.com/o/r%3Fx", false},
		"ssh with a user":                    {"ssh://git@github.com/o/r", false},
		"ssh upper-case scheme":              {"SSH://git@github.com/o/r", false},
		"ssh with a user and port":           {"ssh://git@github.com:22/o/r", false},
		"file URL":                           {"file:///home/a@b/repo", false},
		"remote helper":                      {"hg::https://example.com/o/r", false},
		"unparseable without at":             {"https://example.com/%zz", false},
		"scp-like":                           {"git@github.com:o/r.git", false},
		"scp-like no user":                   {"github.com:o/r", false},
		"scp-like no slash":                  {"git@example.com:w.git", false},
		"scp-like IPv6":                      {"git@[::1]:o/r", false},
		"scheme-less host path":              {"github.com/o/r", false},
		"local path":                         {"/home/a@b/repo?#", false},
		"relative path":                      {"../a@b", false},
		"plain word":                         {"u", false},
		"Windows drive":                      {`C:\Users\a@b\repo`, false},
		"Windows drive lower case, slash":    {"c:/Users/a@b/repo", false},
		"user and password":                  {"https://user:s3cr3t@example.com/o/r", true},
		"token only":                         {"https://s3cr3t@example.com/o/r", true},
		"empty user information":             {"https://@example.com/o/r", true},
		"surrounding space":                  {"  https://s3cr3t@example.com/o/r\n", true},
		"ssh with a password":                {"ssh://git:s3cr3t@example.com/o/r", true},
		"ssh with an empty password":         {"ssh://git:@example.com/o/r", true},
		"git+ssh with a user":                {"git+ssh://git@example.com/o/r", true},
		"query":                              {"https://example.com/o/r?token=s3cr3t", true},
		"empty query":                        {"https://example.com/o/r?", true},
		"fragment":                           {"https://example.com/o/r#s3cr3t", true},
		"empty fragment":                     {"https://example.com/o/r#", true},
		"ssh query":                          {"ssh://git@example.com/o/r?x=1", true},
		"unparseable with at":                {"https://user:s3cr3t@exa mple.com/o/r", true},
		"unparseable fragment":               {"https://example.com/o/r#%zz", true},
		"unencoded slash in password":        {"https://user:s3/cr3t@example.com/o/r", true},
		"remote helper with a token":         {"git::https://s3cr3t@example.com/o/r", true},
		"scheme-less user and token":         {"user:s3cr3t@example.com/repo", true},
		"scheme-less token":                  {"s3cr3t@example.com/repo", true},
		"scheme-less token without a path":   {"s3cr3t@example.com", true},
		"scheme-less user and token, scp":    {"user:s3cr3t@example.com:repo", true},
		"scheme-less with a URL in the path": {"user:s3cr3t@example.com/https://x", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := CarriesCredentials(tc.raw); got != tc.want {
				t.Errorf("CarriesCredentials(%q) = %v, want %v", tc.raw, got, tc.want)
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
