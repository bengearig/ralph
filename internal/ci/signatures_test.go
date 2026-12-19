package ci

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type fakeCommit struct {
	Sha    string     `json:"sha"`
	Commit commitBody `json:"commit"`
}

type commitBody struct {
	Message      string       `json:"message"`
	Verification verification `json:"verification"`
}

type verification struct {
	Verified bool   `json:"verified"`
	Reason   string `json:"reason"`
}

func fakeCommits(n int) []fakeCommit {
	commits := make([]fakeCommit, n)
	for i := range commits {
		commits[i] = fakeCommit{
			Sha: fmt.Sprintf("%040x", i+1),
			Commit: commitBody{
				Message:      fmt.Sprintf("commit %d\n\nbody text", i+1),
				Verification: verification{Verified: true, Reason: "valid"},
			},
		}
	}
	return commits
}

func TestSignaturesScript(t *testing.T) {
	t.Parallel()

	for _, tool := range []string{"bash", "curl", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("%s is required to run the signatures script tests but was not found: %v", tool, err)
		}
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "check-signatures.sh"))
	if err != nil {
		t.Fatal(err)
	}

	unsigned := fakeCommits(3)
	unsigned[1].Commit.Verification = verification{Reason: "unsigned"}
	unknownKey := fakeCommits(2)
	unknownKey[0].Commit.Verification = verification{Reason: "unknown_key"}

	tests := []struct {
		name       string
		commits    []fakeCommit
		status     int
		token      string
		wantCode   int
		wantOut    []string
		wantNotOut []string
		wantErr    string
	}{
		{name: "all verified", commits: fakeCommits(3), token: "tok", wantOut: []string{"all 3 commits are verified\n"}},
		{name: "empty", commits: nil, token: "tok", wantOut: []string{"all 0 commits are verified\n"}},
		{
			name: "unsigned", commits: unsigned, token: "tok", wantCode: 1,
			wantOut:    []string{fmt.Sprintf("%.12s commit 2 (unsigned)\n", fmt.Sprintf("%040x", 2))},
			wantNotOut: []string{"Signing key", "all "},
		},
		{
			name: "unknown key", commits: unknownKey, token: "tok", wantCode: 1,
			wantOut: []string{
				fmt.Sprintf("%.12s commit 1 (unknown_key)\n", fmt.Sprintf("%040x", 1)),
				"the public key must be registered on the author's GitHub account as a Signing key, not only as an Authentication key\n",
			},
		},
		{name: "two pages", commits: fakeCommits(150), token: "tok", wantOut: []string{"all 150 commits are verified\n"}},
		{name: "exact page", commits: fakeCommits(100), token: "tok", wantOut: []string{"all 100 commits are verified\n"}},
		{name: "unauthorized", status: http.StatusUnauthorized, token: "tok", wantCode: 1, wantErr: "Bad credentials"},
		{name: "missing token", commits: fakeCommits(1), token: "", wantCode: 2, wantErr: "GITHUB_TOKEN"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var gotAuth, gotVersion, gotAccept string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotAuth = r.Header.Get("Authorization")
				gotVersion = r.Header.Get("X-GitHub-Api-Version")
				gotAccept = r.Header.Get("Accept")
				if tc.status != 0 {
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
					return
				}
				if r.URL.Path != "/repos/o/r/pulls/7/commits" || r.URL.Query().Get("per_page") != "100" {
					http.NotFound(w, r)
					return
				}
				page, err := strconv.Atoi(r.URL.Query().Get("page"))
				if err != nil || page < 1 {
					http.Error(w, "bad page", http.StatusBadRequest)
					return
				}
				start := min((page-1)*100, len(tc.commits))
				end := min(start+100, len(tc.commits))
				out := tc.commits[start:end]
				if out == nil {
					out = []fakeCommit{}
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(out)
			}))
			defer srv.Close()

			cmd := exec.CommandContext(t.Context(), "bash", script, "o/r", "7")
			cmd.Env = append(os.Environ(), "GITHUB_TOKEN="+tc.token, "GITHUB_API_URL="+srv.URL)
			var stdout, stderr strings.Builder
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			code := 0
			if err := cmd.Run(); err != nil {
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) {
					t.Fatal(err)
				}
				code = exitErr.ExitCode()
			}
			if code != tc.wantCode {
				t.Fatalf("exit code = %d, want %d; stdout:\n%s\nstderr:\n%s", code, tc.wantCode, stdout.String(), stderr.String())
			}
			for _, want := range tc.wantOut {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("stdout = %q, want it to contain %q", stdout.String(), want)
				}
			}
			for _, bad := range tc.wantNotOut {
				if strings.Contains(stdout.String(), bad) {
					t.Errorf("stdout = %q, want it not to contain %q", stdout.String(), bad)
				}
			}
			if !strings.Contains(stderr.String(), tc.wantErr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tc.wantErr)
			}
			if tc.token != "" && tc.status == 0 && code != 2 {
				if gotAuth != "Bearer tok" || gotVersion != "2022-11-28" || gotAccept != "application/vnd.github+json" {
					t.Errorf("headers = %q, %q, %q", gotAuth, gotVersion, gotAccept)
				}
			}
		})
	}
}
