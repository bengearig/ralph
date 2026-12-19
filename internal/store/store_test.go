package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"testing"
)

func TestSentinelErrors(t *testing.T) {
	t.Parallel()

	if errors.Is(ErrNotFound, ErrConflict) || errors.Is(ErrConflict, ErrNotFound) {
		t.Fatal("ErrNotFound and ErrConflict must be different")
	}
	if got := ErrNotFound.Error(); got != "not found" {
		t.Errorf("ErrNotFound message = %q", got)
	}
	if got := ErrConflict.Error(); got != "conflict" {
		t.Errorf("ErrConflict message = %q", got)
	}
	for _, sentinel := range []error{ErrNotFound, ErrConflict} {
		wrapped := fmt.Errorf("outer: %w", fmt.Errorf("inner: %w", sentinel))
		if !errors.Is(wrapped, sentinel) {
			t.Errorf("errors.Is lost %v through wrapping", sentinel)
		}
	}
}

func TestStoreMethodSet(t *testing.T) {
	t.Parallel()

	want := []string{
		"AddImportLink", "AddTaskNote", "Close", "CountStaleChunks", "CreateDocument", "CreateImport", "CreateInitiative", "CreateMilestone",
		"CreateProject", "CreateRepository", "CreateTask", "DeleteDocument",
		"DeleteInitiative", "DeleteMilestone", "DeleteRepository", "DeleteTask",
		"DeleteTaskNote", "EmbeddedChunks", "GetDocument", "GetImportByPath", "GetInitiative", "GetMeta", "GetMilestone",
		"GetProject", "GetProjectBySlug", "GetRepository", "GetTask", "GetTaskNote",
		"InTx", "KeywordSearch", "ListDependents", "ListDocuments", "ListImportLinks", "ListImports", "ListInitiatives",
		"ListMilestoneDependencies", "ListMilestones", "ListProjects",
		"ListRepositories", "ListTaskNotes", "ListTasks", "OwnerChunks", "ReplaceChunks",
		"SetDocumentArchived",
		"SetDocumentScope", "SetEmbedding", "SetInitiativeArchived", "SetMetaIfAbsent",
		"SetMilestoneDependencies", "SetMilestoneGit", "SetMilestonePullRequest",
		"SetPrimaryRepository", "SetTaskCommit", "StaleChunks", "UpdateDocument", "UpdateImport", "UpdateInitiative",
		"UpdateMilestone", "UpdateRepository", "UpdateTask",
	}
	sort.Strings(want)

	typ := reflect.TypeOf((*Store)(nil)).Elem()
	got := make([]string, 0, typ.NumMethod())
	ctxType := reflect.TypeOf((*context.Context)(nil)).Elem()
	for i := range typ.NumMethod() {
		m := typ.Method(i)
		got = append(got, m.Name)
		if m.Name == "Close" {
			if m.Type.NumIn() != 0 {
				t.Errorf("Close takes %d parameters, want none", m.Type.NumIn())
			}
			continue
		}
		if m.Type.NumIn() == 0 || m.Type.In(0) != ctxType {
			t.Errorf("%s does not take context.Context first", m.Name)
		}
	}
	sort.Strings(got)

	if !reflect.DeepEqual(got, want) {
		t.Errorf("method set mismatch\n got: %v\nwant: %v", got, want)
	}
}
