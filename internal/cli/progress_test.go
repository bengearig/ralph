package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/config"
)

func TestReporterMode(t *testing.T) {
	t.Parallel()
	const (
		off   = ""
		plain = "x: 1 item\n[1/1] " + longItem + "\n"
		live  = "live"
	)
	tests := []struct {
		name       string
		json       bool
		noProgress bool
		setting    string
		terminal   bool
		environ    []string
		want       string
		width      int
	}{
		{name: "json", json: true, terminal: true, want: off},
		{name: "no-progress", noProgress: true, terminal: true, want: off},
		{name: "never", setting: config.UIProgressNever, terminal: true, want: off},
		{name: "xterm", terminal: true, environ: []string{"TERM=xterm"}, want: live},
		{name: "dumb", terminal: true, environ: []string{"TERM=dumb"}, want: plain},
		{name: "unset TERM", terminal: true, want: live},
		{name: "not a terminal", environ: []string{"TERM=xterm"}, want: plain},
		{name: "columns", terminal: true, environ: []string{"TERM=xterm", "COLUMNS=50"}, want: live, width: 50},
		{name: "default width", terminal: true, want: live, width: 80},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var errOut bytes.Buffer
			setting := tt.setting
			if setting == "" {
				setting = config.UIProgressAuto
			}
			a := &app{
				json: tt.json,
				cfg:  &config.Config{UI: config.UIConfig{Progress: setting}},
				rt:   Runtime{Err: &errOut, ErrIsTerminal: tt.terminal, Environ: tt.environ},
			}
			r := a.newReporter(tt.noProgress)
			r.Start("x", 1)
			r.Step(longItem)
			r.Finish()
			got := errOut.String()
			if tt.want != live {
				if got != tt.want {
					t.Errorf("got %q, want %q", got, tt.want)
				}
				return
			}
			if !strings.HasPrefix(got, "\r\x1b[2K[") || strings.Contains(got, "\n") {
				t.Fatalf("not a live line: %q", got)
			}
			if tt.width == 0 {
				return
			}
			frames := strings.Split(strings.TrimSuffix(got, "\r\x1b[2K"), "\r\x1b[2K")
			last := frames[len(frames)-1]
			if n := utf8.RuneCountInString(last); n != tt.width {
				t.Errorf("last frame is %d runes, want %d: %q", n, tt.width, last)
			}
		})
	}
}

const longItem = "an item name that is much longer than any width the cases use, repeated: " +
	"an item name that is much longer than any width the cases use"

func TestNoProgressFlagRegistration(t *testing.T) {
	t.Parallel()
	var got *bool
	cmd := &cobra.Command{Use: "x", RunE: func(*cobra.Command, []string) error { return nil }}
	got = addNoProgressFlag(cmd)
	f := cmd.Flags().Lookup("no-progress")
	if f == nil {
		t.Fatal("no-progress is not registered")
	}
	if f.Usage != "do not show progress on standard error" || f.DefValue != "false" {
		t.Errorf("usage = %q, default = %q", f.Usage, f.DefValue)
	}
	if *got {
		t.Error("flag set before parsing")
	}
	cmd.SetArgs([]string{"--no-progress"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !*got {
		t.Error("--no-progress was not stored")
	}
}
