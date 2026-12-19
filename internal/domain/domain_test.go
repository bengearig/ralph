package domain

import (
	"errors"
	"strings"
	"testing"
)

func TestParseNoteKind(t *testing.T) {
	t.Parallel()
	for _, want := range []NoteKind{NoteGeneral, NoteKickback, NoteIteration} {
		name := string(want)
		for _, in := range []string{name, strings.ToLower(name), "  " + name[:1] + strings.ToLower(name[1:]) + " "} {
			got, err := ParseNoteKind(in)
			if err != nil || got != want {
				t.Errorf("ParseNoteKind(%q) = %q, %v; want %q", in, got, err, want)
			}
		}
	}
	_, err := ParseNoteKind("bogus")
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("error %v does not wrap ErrInvalid", err)
	}
	for _, name := range []NoteKind{NoteGeneral, NoteKickback, NoteIteration} {
		if !strings.Contains(err.Error(), string(name)) {
			t.Errorf("error %q does not list %s", err, name)
		}
	}
}

func TestParseDocKind(t *testing.T) {
	t.Parallel()
	for _, want := range DocKinds() {
		name := string(want)
		for _, in := range []string{name, strings.ToUpper(name), "\t" + strings.ToUpper(name[:1]) + name[1:] + "  "} {
			got, err := ParseDocKind(in)
			if err != nil || got != want {
				t.Errorf("ParseDocKind(%q) = %q, %v; want %q", in, got, err, want)
			}
		}
	}
	_, err := ParseDocKind("bogus")
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("error %v does not wrap ErrInvalid", err)
	}
	for _, name := range DocKinds() {
		if !strings.Contains(err.Error(), string(name)) {
			t.Errorf("error %q does not list %s", err, name)
		}
	}
}

func TestDocKindsOrder(t *testing.T) {
	t.Parallel()
	want := []DocKind{"brief", "architecture", "design", "decision", "reference", "note"}
	got := DocKinds()
	if len(got) != len(want) {
		t.Fatalf("DocKinds() = %v; want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("DocKinds()[%d] = %q; want %q", i, got[i], want[i])
		}
	}
}

func TestStatusValid(t *testing.T) {
	t.Parallel()
	for _, s := range []Status{StatusProposed, StatusTodo, StatusInProgress, StatusBlocked, StatusCancelled, StatusDone} {
		if !s.Valid() {
			t.Errorf("%q should be valid", s)
		}
	}
	for _, s := range []Status{"", "todo", "DONE "} {
		if s.Valid() {
			t.Errorf("%q should not be valid", s)
		}
	}
}

func TestRequireText(t *testing.T) {
	t.Parallel()
	for _, v := range []string{"", "  ", "\t"} {
		err := RequireText("title", v)
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("RequireText(%q) = %v; want ErrInvalid", v, err)
			continue
		}
		if !strings.Contains(err.Error(), "title") {
			t.Errorf("error %q does not name the field", err)
		}
	}
	if err := RequireText("title", "x"); err != nil {
		t.Errorf("RequireText(x) = %v", err)
	}
}

func TestValidCommit(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"", strings.Repeat("a", 40), strings.Repeat("0f", 32)} {
		if err := ValidCommit(s); err != nil {
			t.Errorf("ValidCommit(%q) = %v", s, err)
		}
	}
	for _, s := range []string{
		strings.Repeat("a", 39),
		strings.Repeat("A", 40),
		strings.Repeat("a", 39) + "g",
		strings.Repeat("a", 41),
	} {
		if err := ValidCommit(s); !errors.Is(err, ErrInvalid) {
			t.Errorf("ValidCommit(%q) = %v; want ErrInvalid", s, err)
		}
	}
}

func TestPullRequestRecordIsZero(t *testing.T) {
	t.Parallel()
	if !(PullRequestRecord{}).IsZero() {
		t.Error("zero value should be zero")
	}
	if (PullRequestRecord{Number: 1}).IsZero() {
		t.Error("record with a number should not be zero")
	}
}
