package domain

import (
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func mustStableID(t *testing.T) string {
	t.Helper()
	id, err := NewStableID()
	if err != nil {
		t.Fatalf("NewStableID: %v", err)
	}
	return id
}

func TestNewStableIDIsValid(t *testing.T) {
	t.Parallel()
	id := mustStableID(t)
	if err := ValidStableID(id); err != nil {
		t.Fatalf("ValidStableID(%q): %v", id, err)
	}
	if len(id) != 36 {
		t.Fatalf("len(%q) = %d, want 36", id, len(id))
	}
}

func TestNewStableIDIsUnique(t *testing.T) {
	t.Parallel()
	seen := make(map[string]bool, 1000)
	for range 1000 {
		id := mustStableID(t)
		if seen[id] {
			t.Fatalf("duplicate stable id %q", id)
		}
		seen[id] = true
	}
}

func TestNewStableIDIsOrdered(t *testing.T) {
	t.Parallel()
	ids := make([]string, 100)
	for i := range ids {
		ids[i] = mustStableID(t)
	}
	if !sort.StringsAreSorted(ids) {
		t.Fatalf("stable ids are not in non-decreasing order: %v", ids)
	}
}

func TestValidStableID(t *testing.T) {
	t.Parallel()
	valid := mustStableID(t)
	cases := map[string]string{
		"empty":         "",
		"uppercase":     strings.ToUpper(valid),
		"no hyphens":    strings.ReplaceAll(valid, "-", ""),
		"short":         valid[:35],
		"version 4":     "3f0b1c2e-5d4a-4b6c-8e7f-0a1b2c3d4e5f",
		"not a uuid":    "not-a-uuid",
		"wrong variant": valid[:19] + "c" + valid[20:],
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := ValidStableID(in)
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("ValidStableID(%q) = %v, want ErrInvalid", in, err)
			}
		})
	}
}

func TestEveryResourceHasStableID(t *testing.T) {
	t.Parallel()
	for _, v := range []any{Project{}, Repository{}, Initiative{}, Milestone{}, Task{}, TaskNote{}, Document{}} {
		typ := reflect.TypeOf(v)
		t.Run(typ.Name(), func(t *testing.T) {
			t.Parallel()
			if typ.NumField() < 2 || typ.Field(0).Name != "ID" {
				t.Fatalf("%s: first field is not ID", typ.Name())
			}
			f := typ.Field(1)
			if f.Name != "StableID" || f.Type.Kind() != reflect.String {
				t.Fatalf("%s: second field is %s %s, want StableID string", typ.Name(), f.Name, f.Type)
			}
		})
	}
}
