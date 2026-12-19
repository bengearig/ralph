package cli

import (
	"bytes"
	"testing"
)

func TestWriteJSON(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	if err := writeJSON(&b, map[string]int{"a": 1}); err != nil {
		t.Fatal(err)
	}
	if want := "{\n  \"a\": 1\n}\n"; b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}
}

func TestWriteTable(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	err := writeTable(&b, []string{"ID", "TITLE"}, [][]string{{"T-1", "a"}, {"T-100", "b"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "ID     TITLE\nT-1    a\nT-100  b\n"; b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}
}

func TestWriteKeyValues(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	err := writeKeyValues(&b, []keyValue{{"id", "T-1"}, {"status", "TODO"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "id:      T-1\nstatus:  TODO\n"; b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}
}
