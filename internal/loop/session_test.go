package loop

import (
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/harness"
)

func TestSessionReason(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		res  harness.Result
		want string
	}{
		{"no result", harness.Result{ExitCode: 137}, "the session ended without a result (exit code 137)"},
		{"exit code", harness.Result{Completed: true, ExitCode: 2, Subtype: "success"}, "the session exited with code 2"},
		{"error result", harness.Result{Completed: true, IsError: true, Subtype: "error_during_execution"}, "the session ended with an error result (error_during_execution)"},
		{"error result without subtype", harness.Result{Completed: true, IsError: true}, "the session ended with an error result"},
		{"max turns", harness.Result{Completed: true, Subtype: "error_max_turns"}, "the session stopped with error_max_turns"},
		{"budget", harness.Result{Completed: true, Subtype: "error_max_budget_usd"}, "the session stopped with error_max_budget_usd"},
		{"normal end", harness.Result{Completed: true, Subtype: "success"}, "the session ended without setting a status"},
		{"summary", harness.Result{Completed: true, Subtype: "success", Summary: "  did\nsome   work "}, "the session ended without setting a status: did some work"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := sessionReason(c.res); got != c.want {
				t.Errorf("sessionReason = %q, want %q", got, c.want)
			}
		})
	}
}

func TestSessionReasonTruncatesSummary(t *testing.T) {
	t.Parallel()
	got := sessionReason(harness.Result{Completed: true, Summary: strings.Repeat("é", 1000)})
	prefix := "the session ended without setting a status: "
	if body := []rune(strings.TrimPrefix(got, prefix)); len(body) != reasonRunes || body[len(body)-1] != '…' {
		t.Errorf("summary has %d runes, ends %q", len(body), string(body[len(body)-1]))
	}
}
