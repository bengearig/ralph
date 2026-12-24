package remote

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestAdminDeleteOfAnUnreachableServer(t *testing.T) {
	t.Parallel()
	a, err := NewAdmin(AdminOptions{
		URL: "http://127.0.0.1:1", Key: testKey, Version: testBuild, URLName: "--url", KeyEnv: "RALPH_ADMIN_KEY",
		HTTPClient: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("refused")
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, dryRun := range []bool{true, false} {
		_, err := a.DeleteProject(t.Context(), "alpha", "alpha", dryRun)
		if !errors.Is(err, ErrUnreachable) {
			t.Fatalf("delete = %v", err)
		}
		if said := strings.Contains(err.Error(), "may or may not"); said == dryRun {
			t.Errorf("dry run %v: %v", dryRun, err)
		}
		noKey(t, err)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
