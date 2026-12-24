package service

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"
)

var storeWriteNames = []string{
	"SetInitiativeArchived", "SetDocumentArchived", "SetDocumentScope",
	"SetMilestonePullRequest", "SetMilestoneDependencies", "SetMilestoneMerged",
	"SetInitiativeImplicit", "SetMilestoneInitiative", "SetTaskMilestone", "ReplaceMilestoneMerged",
	"SetCreatedAt", "SetInitiativeSourceCreatedAt", "SetInitiativeGit",
	"ClaimMilestone",
}

func isStoreWrite(name string) bool {
	for _, p := range []string{"Create", "Update", "Delete"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return slices.Contains(storeWriteNames, name)
}

// isEventCall reports whether the call name is the event helper or one of the
// small wrappers around it, all named record...
func isEventCall(name string) bool { return strings.HasPrefix(name, "record") }

// writesWithoutEvent returns the "File.Function" of each function in the
// sources that calls a store write and no event helper, unless allowed.
func writesWithoutEvent(t *testing.T, sources map[string]string, allowed map[string]string) []string {
	t.Helper()
	fset := token.NewFileSet()
	var missing []string
	for name, src := range sources {
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			var writes, records bool
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if isEventCall(sel.Sel.Name) {
					records = true
				}
				if isStoreWrite(sel.Sel.Name) && isStoreReceiver(sel.X) {
					writes = true
				}
				return true
			})
			key := name + ":" + fn.Name.Name
			if writes && !records && allowed[key] == "" {
				missing = append(missing, key)
			}
		}
	}
	slices.Sort(missing)
	return missing
}

// isStoreReceiver reports whether x is <something>.store, the service's store.
func isStoreReceiver(x ast.Expr) bool {
	sel, ok := x.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "store"
}

// recordsNothing lists the writes that deliberately record no event.
var recordsNothing = map[string]string{
	"claim.go:ClaimMilestone":          "a claim says what is running; it is no change to the plan",
	"claim.go:releaseClaim":            "a claim says what is running; it is no change to the plan",
	"applyplan_delete.go:deleteCard":   "cards carry no events",
	"cardjob.go:queueCardJob":          "card jobs are requests to the processor, not resources with events",
	"applyplan_slugs.go:writeSlug":     "a placeholder is not a change, and the final write of a slug records it",
	"applyplan_write.go:updateNote":    "notes carry no events",
	"applyplan_write.go:updateSource":  "a new check or creation time alone is not an event; a change of the link goes through saveSource, which records initiative.source_updated",
	"milestone.go:insertMilestone":     "the caller records milestone.created once the dependencies are set",
	"dependencies.go:setDependencies":  "dependencies are written with the milestone and are part of milestone.updated",
	"gitrecord.go:RecordTaskCommit":    "recorded commits are not events",
	"gitrecord.go:RecordInitiativeGit": "an initiative's recorded branch is not an event",
	"imports.go:queueImport":           "the import record is not a resource with events",
	"imports.go:ResolveImport":         "the import record and its links are not resources with events",
	"imports_asnew.go:importAsNew":     "the import record and its link record nothing; the document is created through CreateDocument, which records document.created",
	"source.go:CheckSource":            "a check that changes only the check time is not an event; a flag change goes through saveSource, which records initiative.source_updated",
	"project.go:AddRepository":         "repositories are not resources with events",
	"project.go:UpdateRepository":      "repositories are not resources with events",
	"project.go:RemoveRepository":      "repositories are not resources with events",
	"webhook.go:AddWebhook":            "webhook subscriptions are not resources with events",
	"webhook.go:RemoveWebhook":         "webhook subscriptions are not resources with events",
	"webhook.go:RetryWebhookDelivery":  "delivery schedules are not resources with events",
}

func TestEveryServiceWriteRecordsAnEvent(t *testing.T) {
	t.Parallel()
	sources := readServiceSources(t)
	if len(sources) == 0 {
		t.Fatal("no service sources found")
	}
	if missing := writesWithoutEvent(t, sources, recordsNothing); len(missing) > 0 {
		t.Errorf("functions write to the store without recording an event (call the event helper, or allow them with a reason): %v", missing)
	}
	for key := range recordsNothing {
		if !declares(t, sources, key) {
			t.Errorf("allowlist entry %s names no function", key)
		}
	}
}

func declares(t *testing.T, sources map[string]string, key string) bool {
	t.Helper()
	file, fn, _ := strings.Cut(key, ":")
	src, ok := sources[file]
	if !ok {
		return false
	}
	f, err := parser.ParseFile(token.NewFileSet(), file, src, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", file, err)
	}
	return slices.ContainsFunc(f.Decls, func(d ast.Decl) bool {
		decl, ok := d.(*ast.FuncDecl)
		return ok && decl.Name.Name == fn
	})
}

func readServiceSources(t *testing.T) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		out[name] = string(b)
	}
	return out
}

func TestWriteGuardCatchesMissingEvent(t *testing.T) {
	t.Parallel()
	const src = `package service

func (s *Service) Good() error {
	if err := s.store.CreateTask(nil, nil); err != nil {
		return err
	}
	return s.record(nil, "", "", 0, nil, nil)
}

func (s *Service) Bad() error { return s.store.UpdateDocument(nil, nil) }

func (s *Service) BadScope() error { return s.store.SetDocumentScope(nil, 0, nil, nil, "") }

func (s *Service) Allowed() error { return s.store.DeleteTask(nil, 0) }

func (s *Service) Reads() error {
	_, err := s.store.GetTask(nil, 0)
	return err
}

func (s *Service) Other() error { return s.other.CreateThing() }
`
	sources := map[string]string{"x.go": src}
	got := writesWithoutEvent(t, sources, map[string]string{"x.go:Allowed": "a reason"})
	want := []string{"x.go:Bad", "x.go:BadScope"}
	if !slices.Equal(got, want) {
		t.Errorf("writesWithoutEvent = %v, want %v", got, want)
	}
}
