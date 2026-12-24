package postgrestest

import (
	"fmt"
	"testing"
)

type recorder struct {
	testing.TB
	skipped, failed string
}

func (r *recorder) Helper() {}

func (r *recorder) Skipf(format string, args ...any) { r.skipped = fmt.Sprintf(format, args...) }

func (r *recorder) Fatalf(format string, args ...any) { r.failed = fmt.Sprintf(format, args...) }

func TestServerURLSkipsOrFailsWhenUnset(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name                    string
		settings                settings
		wantSkipped, wantFailed string
	}{
		{"set", settings{url: "postgres://db"}, "", ""},
		{"set and required", settings{url: "postgres://db", require: "1"}, "", ""},
		{"unset", settings{}, "RALPH_TEST_POSTGRES_URL is not set; run scripts/test-postgres.sh for a server", ""},
		{"not required", settings{require: "0"}, "RALPH_TEST_POSTGRES_URL is not set; run scripts/test-postgres.sh for a server", ""},
		{"required", settings{require: "1"}, "", "RALPH_TEST_REQUIRE_POSTGRES is 1 but RALPH_TEST_POSTGRES_URL is not set"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := &recorder{}
			if got := tc.settings.serverURL(r); got != tc.settings.url {
				t.Errorf("URL = %q, want %q", got, tc.settings.url)
			}
			if r.skipped != tc.wantSkipped || r.failed != tc.wantFailed {
				t.Errorf("skipped %q, failed %q, want %q, %q", r.skipped, r.failed, tc.wantSkipped, tc.wantFailed)
			}
		})
	}
}
