package loop

import (
	"bytes"
	"testing"

	"github.com/bengearig/ralph/internal/harness"
)

func TestFeedEvents(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	f := feed{w: &buf}
	f.event(harness.Event{Kind: harness.EventTool, Text: "Read a.go"})
	f.event(harness.Event{Kind: harness.EventText, Text: "thinking"})
	f.event(harness.Event{Kind: harness.EventInfo, Text: "retrying"})
	want := "    · Read a.go\n    » thinking\n    ! retrying\n"
	if buf.String() != want {
		t.Errorf("feed = %q, want %q", buf.String(), want)
	}
}

func TestFeedWithoutWriterDiscards(t *testing.T) {
	t.Parallel()
	f := feed{}
	f.printf("nothing %d", 1)
	f.event(harness.Event{Kind: harness.EventText, Text: "x"})
}

func TestFormatCost(t *testing.T) {
	t.Parallel()
	for usd, want := range map[float64]string{0: "cost n/a", 0.5: "$0.50", 1.234: "$1.23"} {
		if got := FormatCost(usd); got != want {
			t.Errorf("FormatCost(%v) = %q, want %q", usd, got, want)
		}
	}
}
