package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

func testRuntime(t *testing.T) (Runtime, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	var out, errOut bytes.Buffer
	dir := t.TempDir()
	return Runtime{
		In:           strings.NewReader(""),
		Out:          &out,
		Err:          &errOut,
		WorkDir:      dir,
		ConfigDir:    func() (string, error) { return dir, nil },
		StoreOptions: []sqlite.Option{sqlite.WithoutSync()},
	}, &out, &errOut
}

func TestVersionText(t *testing.T) {
	t.Parallel()
	rt, out, errOut := testRuntime(t)
	if err := Execute(context.Background(), rt, []string{"version"}); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.HasPrefix(got, "ralph ") || !strings.HasSuffix(got, "\n") {
		t.Errorf("output = %q", got)
	}
	if errOut.Len() != 0 {
		t.Errorf("stderr = %q, want empty", errOut.String())
	}
}

func TestVersionJSON(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	if err := Execute(context.Background(), rt, []string{"version", "--json"}); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(out.Bytes(), &m); err != nil {
		t.Fatalf("invalid JSON %q: %v", out.String(), err)
	}
	if _, ok := m["version"]; !ok {
		t.Errorf("no version key in %q", out.String())
	}
}

func TestUnknownCommandIsError(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t)
	err := Execute(context.Background(), rt, []string{"bogus"})
	if err == nil || errors.Is(err, errs.ErrInterrupted) {
		t.Errorf("err = %v, want a non-interrupt error", err)
	}
}

func TestContextCanceledBecomesInterrupted(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t)
	a := newBuilder(rt)
	a.root.AddCommand(&cobra.Command{
		Use:  "cancel",
		RunE: func(*cobra.Command, []string) error { return context.Canceled },
	})
	err := a.execute(context.Background(), []string{"cancel"})
	if !errors.Is(err, errs.ErrInterrupted) {
		t.Errorf("err = %v, want ErrInterrupted", err)
	}
}

func TestGlobalFlagsRegistered(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t)
	flags := newBuilder(rt).root.PersistentFlags()
	for _, name := range []string{"project-dir", "config", "log-level", "json"} {
		if flags.Lookup(name) == nil {
			t.Errorf("flag --%s not registered", name)
		}
	}
}

func TestRuntimeTerminalDefaults(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	if rt.ErrIsTerminal || rt.OutIsTerminal || rt.OutSize != nil {
		t.Errorf("zero runtime = %v, %v, size set %v; want no terminal facts", rt.ErrIsTerminal, rt.OutIsTerminal, rt.OutSize != nil)
	}
	if err := Execute(context.Background(), rt, []string{"version"}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "ralph ") {
		t.Errorf("output = %q", out.String())
	}
}
