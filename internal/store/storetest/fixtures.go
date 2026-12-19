package storetest

import (
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

var sequence atomic.Int64

// unique returns a valid slug that no other call returns.
func unique(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, sequence.Add(1))
}

func projectValue() domain.Project {
	slug := unique("project")
	return domain.Project{Slug: slug, Name: "Project " + slug}
}

func repositoryValue(projectID int64) domain.Repository {
	name := unique("repo")
	return domain.Repository{
		ProjectID:  projectID,
		Name:       name,
		RemoteURL:  "https://example.com/" + name + ".git",
		BaseBranch: "main",
	}
}

func initiativeValue(projectID int64) domain.Initiative {
	slug := unique("initiative")
	return domain.Initiative{ProjectID: projectID, Slug: slug, Title: "Initiative " + slug, Brief: "Brief of " + slug}
}

func milestoneValue(initiativeID int64, position int) domain.Milestone {
	slug := unique("milestone")
	return domain.Milestone{
		InitiativeID: initiativeID,
		Slug:         slug,
		Title:        "Milestone " + slug,
		Description:  "Description of " + slug,
		Position:     position,
	}
}

func taskValue(milestoneID int64, position int) domain.Task {
	n := unique("task")
	return domain.Task{
		MilestoneID:        milestoneID,
		Title:              "Task " + n,
		Description:        "Description of " + n,
		AcceptanceCriteria: "Criteria of " + n,
		Status:             domain.StatusTodo,
		Position:           position,
	}
}

func noteValue(taskID int64) domain.TaskNote {
	return domain.TaskNote{TaskID: taskID, Kind: domain.NoteGeneral, Body: "Note " + unique("note")}
}

func documentValue(projectID int64, initiativeID *int64) domain.Document {
	slug := unique("document")
	return domain.Document{
		ProjectID:    projectID,
		InitiativeID: initiativeID,
		Kind:         domain.DocDesign,
		Slug:         slug,
		Title:        "Document " + slug,
		Body:         "Body of " + slug,
	}
}

func newProject(t *testing.T, st store.Store) domain.Project {
	t.Helper()
	p := projectValue()
	noErr(t, "CreateProject", st.CreateProject(t.Context(), &p))
	return p
}

func newRepository(t *testing.T, st store.Store, projectID int64) domain.Repository {
	t.Helper()
	r := repositoryValue(projectID)
	noErr(t, "CreateRepository", st.CreateRepository(t.Context(), &r))
	return r
}

func newInitiative(t *testing.T, st store.Store, projectID int64) domain.Initiative {
	t.Helper()
	i := initiativeValue(projectID)
	noErr(t, "CreateInitiative", st.CreateInitiative(t.Context(), &i))
	return i
}

func newMilestone(t *testing.T, st store.Store, initiativeID int64, position int) domain.Milestone {
	t.Helper()
	m := milestoneValue(initiativeID, position)
	noErr(t, "CreateMilestone", st.CreateMilestone(t.Context(), &m))
	return m
}

func newTask(t *testing.T, st store.Store, milestoneID int64, position int) domain.Task {
	t.Helper()
	task := taskValue(milestoneID, position)
	noErr(t, "CreateTask", st.CreateTask(t.Context(), &task))
	return task
}

func newNote(t *testing.T, st store.Store, taskID int64) domain.TaskNote {
	t.Helper()
	n := noteValue(taskID)
	noErr(t, "AddTaskNote", st.AddTaskNote(t.Context(), &n))
	return n
}

func newDocument(t *testing.T, st store.Store, projectID int64, initiativeID *int64) domain.Document {
	t.Helper()
	d := documentValue(projectID, initiativeID)
	noErr(t, "CreateDocument", st.CreateDocument(t.Context(), &d))
	return d
}
