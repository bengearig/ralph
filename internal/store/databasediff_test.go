package store

import (
	"reflect"
	"slices"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
)

func TestDiffDatabases(t *testing.T) {
	t.Parallel()
	want := DatabaseSnapshot{
		Tasks:     []domain.Task{{ID: 1, Title: "secret"}, {ID: 2}},
		Meta:      map[string]string{"store_id": "abc"},
		Sequences: map[string]int64{"tasks": 3, "events": 5},
	}
	got := DatabaseSnapshot{
		Tasks:     []domain.Task{{ID: 3}, {ID: 1, Title: "other"}},
		Meta:      map[string]string{"store_id": "xyz"},
		Sequences: map[string]int64{"tasks": 4, "events": 4},
	}
	expected := []DatabaseDifference{
		{"tasks", "1", "Title differs"},
		{"tasks", "2", "missing from the target"},
		{"tasks", "3", "not in the source"},
		{"store_meta", "store_id", "Value differs"},
		{Table: "events", Problem: "the highest issued ID is lower than in the source"},
	}
	if diffs := DiffDatabases(want, got); !slices.Equal(diffs, expected) {
		t.Errorf("differences = %v, want %v", diffs, expected)
	}
	if diffs := DiffDatabases(want, want); len(diffs) != 0 {
		t.Errorf("differences of a snapshot with itself = %v", diffs)
	}
}

// A field of the snapshot the comparison leaves out would not be verified.
func TestDiffDatabasesComparesEveryTable(t *testing.T) {
	t.Parallel()
	var full DatabaseSnapshot
	v := reflect.ValueOf(&full).Elem()
	var fields int
	for i := range v.NumField() {
		switch f := v.Field(i); {
		case f.Kind() == reflect.Slice:
			f.Set(reflect.MakeSlice(f.Type(), 1, 1))
			fields++
		case v.Type().Field(i).Name == "Meta":
			f.Set(reflect.ValueOf(map[string]string{"key": "value"}))
			fields++
		case v.Type().Field(i).Name != "Sequences":
			t.Fatalf("DiffDatabases may not compare the field %s", v.Type().Field(i).Name)
		}
	}
	if got := len(DiffDatabases(full, DatabaseSnapshot{})); got != fields {
		t.Errorf("%d differences, want one for each of %d fields", got, fields)
	}
	var tables []string
	for _, c := range full.Counts() {
		tables = append(tables, c.Table)
		if c.Rows != 1 {
			t.Errorf("%s: %d rows, want 1", c.Table, c.Rows)
		}
	}
	if !slices.Equal(tables, CopiedTables) {
		t.Errorf("counted %v, want %v", tables, CopiedTables)
	}
}
