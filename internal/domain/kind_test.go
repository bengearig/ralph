package domain

import (
	"errors"
	"slices"
	"testing"
)

func TestFormatID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind Kind
		id   int64
		want string
	}{
		{KindTask, 12, "T-12"},
		{KindMilestone, 3, "M-3"},
		{KindInitiative, 1, "I-1"},
		{KindDocument, 4, "D-4"},
		{KindNote, 9, "N-9"},
		{KindProject, 2, "P-2"},
		{KindRepository, 5, "R-5"},
		{Kind("other"), 2, "?-2"},
	} {
		if got := FormatID(tc.kind, tc.id); got != tc.want {
			t.Errorf("FormatID(%q, %d) = %q, want %q", tc.kind, tc.id, got, tc.want)
		}
	}
}

func TestParseID(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]int64{"T-12": 12, "t-12": 12, "12": 12, " T-5 ": 5} {
		got, err := ParseID(KindTask, in)
		if err != nil || got != want {
			t.Errorf("ParseID(task, %q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"M-12", "T-0", "T-", "-3", "T-x", "", "0", "T--1", "T-+1", "T-99999999999999999999"} {
		_, err := ParseID(KindTask, in)
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("ParseID(task, %q) error = %v, want ErrInvalid", in, err)
		}
	}
}

func TestParseIDProjectAndRepository(t *testing.T) {
	t.Parallel()
	if got, err := ParseID(KindProject, "p-7"); err != nil || got != 7 {
		t.Errorf("ParseID(project, p-7) = %d, %v; want 7", got, err)
	}
	if got, err := ParseID(KindRepository, "R-3"); err != nil || got != 3 {
		t.Errorf("ParseID(repository, R-3) = %d, %v; want 3", got, err)
	}
	if _, err := ParseID(KindRepository, "P-3"); !errors.Is(err, ErrInvalid) {
		t.Errorf("ParseID(repository, P-3) error = %v, want ErrInvalid", err)
	}
}

func TestKinds(t *testing.T) {
	t.Parallel()
	want := []Kind{KindInitiative, KindMilestone, KindTask, KindDocument}
	if got := Kinds(); !slices.Equal(got, want) {
		t.Errorf("Kinds() = %v, want %v", got, want)
	}
	for in, want := range map[string]Kind{"Task": KindTask, " NOTE ": KindNote, "document": KindDocument} {
		if got, err := ParseKind(in); err != nil || got != want {
			t.Errorf("ParseKind(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := ParseKind("bogus"); !errors.Is(err, ErrInvalid) {
		t.Errorf("ParseKind(bogus) error = %v, want ErrInvalid", err)
	}
}
