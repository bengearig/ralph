package domain

import (
	"reflect"
	"testing"
)

func TestCycles(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		deps map[string][]string
		want [][]string
	}{
		{name: "empty"},
		{name: "none", deps: map[string][]string{"a": {"b", "c"}, "b": {"c"}, "c": nil}},
		{name: "unknown dependency", deps: map[string][]string{"a": {"gone"}}},
		{name: "self", deps: map[string][]string{"a": {"a"}}, want: [][]string{{"a"}}},
		{name: "two", deps: map[string][]string{"b": {"a"}, "a": {"b"}}, want: [][]string{{"a", "b"}}},
		{
			name: "longer, in the direction of the dependencies",
			deps: map[string][]string{"a": {"c"}, "c": {"d"}, "d": {"b"}, "b": {"a"}},
			want: [][]string{{"a", "c", "d", "b"}},
		},
		{
			name: "a tail into a cycle is not a member",
			deps: map[string][]string{"a": {"b"}, "b": {"c"}, "c": {"b"}},
			want: [][]string{{"b", "c"}},
		},
		{
			name: "two separate cycles",
			deps: map[string][]string{"d": {"c"}, "c": {"d"}, "b": {"a"}, "a": {"b"}},
			want: [][]string{{"a", "b"}, {"c", "d"}},
		},
		{
			name: "a shared node",
			deps: map[string][]string{"a": {"c", "b"}, "b": {"a"}, "c": {"a"}},
			want: [][]string{{"a", "b"}, {"a", "c"}},
		},
		{
			name: "a member only of the longer of two cycles",
			deps: map[string][]string{"a": {"b", "c"}, "b": {"c"}, "c": {"a"}},
			want: [][]string{{"a", "b", "c"}, {"a", "c"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Repeated, since map iteration order varies.
			for range 20 {
				if got := Cycles(tc.deps); !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("Cycles(%v) = %v, want %v", tc.deps, got, tc.want)
				}
			}
		})
	}
}
