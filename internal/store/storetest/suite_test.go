package storetest

import (
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/store"
)

func TestEveryPortMethodIsCovered(t *testing.T) {
	t.Parallel()

	typ := reflect.TypeOf((*store.Store)(nil)).Elem()
	methods := make(map[string]bool, typ.NumMethod())
	for i := range typ.NumMethod() {
		methods[typ.Method(i).Name] = true
	}

	covered := make(map[string]bool)
	inTransactions := false
	for _, g := range registry {
		for _, c := range g.cases {
			for _, name := range c.Covers {
				if !methods[name] {
					t.Errorf("%s/%s covers %q, which is not a method of store.Store", g.name, c.Name, name)
				}
				covered[name] = true
				if name == "InTx" && g.name == "transactions" {
					inTransactions = true
				}
			}
		}
	}

	for name := range methods {
		if name == "Close" || name == "InTx" {
			continue
		}
		if !covered[name] {
			t.Errorf("no case covers %s", name)
		}
	}
	if !inTransactions {
		t.Error("no case in the transactions group covers InTx")
	}
}

func TestEveryIdentityMethodIsCovered(t *testing.T) {
	t.Parallel()

	typ := reflect.TypeOf((*store.IdentityStore)(nil)).Elem()
	methods := make(map[string]bool, typ.NumMethod())
	for i := range typ.NumMethod() {
		methods[typ.Method(i).Name] = true
	}

	covered := make(map[string]bool)
	for _, c := range identityGroup.cases {
		for _, name := range c.Covers {
			if !methods[name] {
				t.Errorf("%s/%s covers %q, which is not a method of store.IdentityStore", identityGroup.name, c.Name, name)
			}
			covered[name] = true
		}
	}

	for name := range methods {
		if !covered[name] {
			t.Errorf("no case covers %s", name)
		}
	}
}

func TestIdentityGroupIsOutsideTheRegistry(t *testing.T) {
	t.Parallel()

	if identityGroup.name != "identity" {
		t.Errorf("identity group is named %q", identityGroup.name)
	}
	if slices.Contains(Groups(), identityGroup.name) {
		t.Error("Run must not run the identity group: store.IdentityStore is optional")
	}
}

func TestGroupsRegistry(t *testing.T) {
	t.Parallel()

	want := []string{
		"projects", "repositories", "initiatives", "milestones", "dependencies", "milestone claims",
		"tasks", "notes", "documents", "events", "webhooks", "cards", "card jobs", "initiative sources", "plan sync base", "origin ids", "chunks", "similarity", "indexinbox", "imports", "meta", "project delete", "transactions",
	}
	if got := Groups(); !slices.Equal(got, want) {
		t.Fatalf("Groups() = %v, want %v", got, want)
	}

	if _, err := selectGroups([]string{"projects", "nonexistent"}); err == nil {
		t.Error("selectGroups accepted an unknown group")
	} else if !strings.Contains(err.Error(), "nonexistent") {
		t.Errorf("error %q does not name the unknown group", err)
	}
	for _, name := range want {
		selected, err := selectGroups([]string{name})
		if err != nil || len(selected) != 1 || selected[0].name != name {
			t.Errorf("selectGroups(%q) = %v, %v", name, selected, err)
		}
	}
	all, err := selectGroups(nil)
	if err != nil || len(all) != len(want) {
		t.Errorf("selectGroups() = %d groups, %v; want every group", len(all), err)
	}
}

func TestCasesAreWellFormed(t *testing.T) {
	t.Parallel()

	namePattern := regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	for _, g := range append(slices.Clone(registry), identityGroup) {
		if len(g.cases) == 0 {
			t.Errorf("group %s has no cases", g.name)
		}
		seen := make(map[string]bool, len(g.cases))
		for _, c := range g.cases {
			if seen[c.Name] {
				t.Errorf("group %s has two cases named %q", g.name, c.Name)
			}
			seen[c.Name] = true
			if !namePattern.MatchString(c.Name) {
				t.Errorf("%s/%s: name must be lowercase words joined by dashes", g.name, c.Name)
			}
			if len(c.Covers) == 0 || c.Run == nil {
				t.Errorf("%s/%s needs Covers and Run", g.name, c.Name)
			}
		}
	}
}
