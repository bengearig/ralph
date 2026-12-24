package application_test

import (
	"context"
	"errors"
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/application"
)

// scenario is one run of a case against one adapter.
type scenario struct {
	t *testing.T
	w *world
	// a is the adapter of alpha, the project under test.
	a adapter
}

func (s scenario) ctx() context.Context { return s.t.Context() }

func (s scenario) remote() bool { return s.w.name == remoteAdapter }

func (s scenario) ok(err error) {
	s.t.Helper()
	if err != nil {
		s.t.Fatal(err)
	}
}

// is requires an error that matches every one of the sentinels.
func (s scenario) is(err error, want ...error) {
	s.t.Helper()
	if err == nil {
		s.t.Errorf("no error, want %v", want)
	}
	for _, w := range want {
		if err != nil && !errors.Is(err, w) {
			s.t.Errorf("got %v, want it to match %v", err, w)
		}
	}
}

func (s scenario) check(holds bool, format string, args ...any) {
	s.t.Helper()
	if !holds {
		s.t.Errorf(format, args...)
	}
}

// contractCases run against each adapter on a store of its own, and what the
// two answer must be the same.
var contractCases = map[string]func(scenario){
	"initiatives":       testInitiatives,
	"milestones":        testMilestones,
	"tasks":             testTasks,
	"one-off work":      testOneOffs,
	"documents":         testDocuments,
	"search":            testSearch,
	"search by meaning": testVectorSearch,
	"git records":       testGitRecords,
	"drift":             testDrift,
	"sources":           testSources,
	"imports":           testImports,
	"webhooks":          testWebhooks,
	"project":           testProject,
	"cards":             testCards,
	"plan export":       testPlanExport,
	"claims":            testClaims,
	"loop session":      testLoopSession,
	"isolation":         testIsolation,
	"busy database":     testBusy,
}

func TestContract(t *testing.T) {
	t.Parallel()

	adapters := []string{localAdapter, remoteAdapter}
	called := map[string]*recorder{}
	for _, name := range adapters {
		called[name] = &recorder{called: map[string]bool{}}
	}
	// A filtered run leaves methods out by design.
	if !filtered() {
		t.Cleanup(func() {
			if t.Failed() {
				return
			}
			for _, name := range adapters {
				for _, missing := range unexercised(called[name]) {
					t.Errorf("%s: no contract case calls %s; add one, and a recording wrapper for a new method", name, missing)
				}
			}
		})
	}

	for caseName, run := range contractCases {
		t.Run(caseName, func(t *testing.T) {
			t.Parallel()
			transcripts := map[string][]string{}
			for _, name := range adapters {
				t.Run(name, func(t *testing.T) {
					rec := &recorder{}
					w := newWorld(t, name, rec)
					run(scenario{t: t, w: w, a: w.open(w.alpha)})
					transcripts[name] = rec.transcript
					called[name].merge(rec)
				})
			}
			if !t.Failed() && len(transcripts) == len(adapters) {
				compare(t, transcripts[localAdapter], transcripts[remoteAdapter])
			}
		})
	}
}

func filtered() bool {
	run, skip := flag.Lookup("test.run"), flag.Lookup("test.skip")
	return strings.Contains(run.Value.String(), "/") || skip.Value.String() != ""
}

func (r *recorder) merge(from *recorder) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for method := range from.called {
		r.called[method] = true
	}
}

func compare(t *testing.T, local, remote []string) {
	t.Helper()
	for i := range max(len(local), len(remote)) {
		var l, r string
		if i < len(local) {
			l = local[i]
		}
		if i < len(remote) {
			r = remote[i]
		}
		if l != r {
			t.Errorf("call %d differs\nlocal:  %s\nremote: %s", i, l, r)
		}
	}
}

// contracted are the interfaces whose every method a case must call.
var contracted = []reflect.Type{
	reflect.TypeFor[application.Application](),
	reflect.TypeFor[application.CardOperations](),
	reflect.TypeFor[application.PlanExport](),
	reflect.TypeFor[application.Claims](),
}

func unexercised(rec *recorder) []string {
	var missing []string
	for _, iface := range contracted {
		for i := range iface.NumMethod() {
			if name := iface.Method(i).Name; !rec.called[name] {
				missing = append(missing, name)
			}
		}
	}
	return missing
}

func TestContractNoticesAnUncalledMethod(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	rec.add("GetTask", nil)
	missing := unexercised(rec)
	if slices.Contains(missing, "GetTask") || !slices.Contains(missing, "ClaimWork") {
		t.Errorf("unexercised = %v", missing)
	}
}

// Every interface of the package is in contracted, or is part of one that is.
func TestContractCoversEveryInterface(t *testing.T) {
	t.Parallel()

	covered := map[string]bool{}
	for _, iface := range contracted {
		for i := range iface.NumMethod() {
			covered[iface.Method(i).Name] = true
		}
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			iface, ok := n.(*ast.InterfaceType)
			if !ok {
				return true
			}
			for _, m := range iface.Methods.List {
				for _, name := range m.Names {
					if !covered[name.Name] {
						t.Errorf("%s declares %s on an interface the contract does not cover", file, name.Name)
					}
				}
			}
			return true
		})
	}
}
