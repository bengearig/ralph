// Package storetest is the conformance suite every store adapter must pass.
//
// An adapter's test calls Run with a Factory that returns a new, empty store
// each time, and RunIdentity too when its store implements store.IdentityStore.
// RunRestore does the same for store.Restorer. The cases follow the store port
// contract.
package storetest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/store"
)

// Factory returns a new, empty, isolated store and registers its own cleanup
// with t.Cleanup.
type Factory func(t *testing.T) store.Store

// Case is one conformance check. Covers lists the names of the store.Store
// methods the case exercises, or in the identity group the store.IdentityStore
// methods.
type Case struct {
	Name   string
	Covers []string
	Run    func(t *testing.T, st store.Store)
}

type group struct {
	name  string
	cases []Case
}

// registry lists the groups in the order Groups reports them. A group only
// uses the operations of the groups before it that its file names.
var registry = []group{
	{"projects", projectCases},
	{"repositories", repositoryCases},
	{"initiatives", initiativeCases},
	{"milestones", milestoneCases},
	{"dependencies", dependencyCases},
	{"milestone claims", milestoneClaimCases},
	{"tasks", taskCases},
	{"notes", noteCases},
	{"documents", documentCases},
	{"events", eventCases},
	{"webhooks", webhookCases},
	{"cards", cardCases},
	{"card jobs", cardJobCases},
	{"initiative sources", sourceCases},
	{"plan sync base", syncBaseCases},
	{"origin ids", originIDCases},
	{"chunks", chunkCases},
	{"similarity", similarityCases},
	{"indexinbox", indexInboxCases},
	{"imports", importCases},
	{"meta", metaCases},
	{"project delete", projectDeleteCases},
	{"transactions", transactionCases},
}

// Groups returns the group names in the order Run uses.
func Groups() []string {
	names := make([]string, len(registry))
	for i, g := range registry {
		names[i] = g.name
	}
	return names
}

// Run runs every group against stores from f.
func Run(t *testing.T, f Factory) {
	t.Helper()
	RunGroups(t, f)
}

// RunGroups runs only the named groups, or every group when none is named, and
// fails the test on an unknown name.
func RunGroups(t *testing.T, f Factory, groups ...string) {
	t.Helper()
	selected, err := selectGroups(groups)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range selected {
		runGroup(t, f, g)
	}
}

func runGroup(t *testing.T, f Factory, g group) {
	t.Helper()
	t.Run(g.name, func(t *testing.T) {
		t.Parallel()
		for _, c := range g.cases {
			t.Run(c.Name, func(t *testing.T) {
				t.Parallel()
				c.Run(t, f(t))
			})
		}
	})
}

func selectGroups(names []string) ([]group, error) {
	if len(names) == 0 {
		return registry, nil
	}
	selected := make([]group, 0, len(names))
	for _, name := range names {
		i := indexOfGroup(name)
		if i < 0 {
			return nil, fmt.Errorf("storetest: unknown group %q (want one of %s)", name, strings.Join(Groups(), ", "))
		}
		selected = append(selected, registry[i])
	}
	return selected, nil
}

func indexOfGroup(name string) int {
	for i, g := range registry {
		if g.name == name {
			return i
		}
	}
	return -1
}
