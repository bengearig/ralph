package sqlite

import (
	"context"
	"fmt"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/store"
)

func notImplemented(method string) error {
	return fmt.Errorf("sqlite store %s: %w", method, errs.ErrNotImplemented)
}

func (s *Store) CreateTask(context.Context, *domain.Task) error {
	return notImplemented("CreateTask")
}

func (s *Store) GetTask(context.Context, int64) (domain.Task, error) {
	return domain.Task{}, notImplemented("GetTask")
}

func (s *Store) ListTasks(context.Context, store.TaskFilter) ([]domain.Task, error) {
	return nil, notImplemented("ListTasks")
}

func (s *Store) UpdateTask(context.Context, *domain.Task) error {
	return notImplemented("UpdateTask")
}

func (s *Store) SetTaskCommit(context.Context, int64, string) error {
	return notImplemented("SetTaskCommit")
}

func (s *Store) DeleteTask(context.Context, int64) error {
	return notImplemented("DeleteTask")
}

func (s *Store) AddTaskNote(context.Context, *domain.TaskNote) error {
	return notImplemented("AddTaskNote")
}

func (s *Store) GetTaskNote(context.Context, int64) (domain.TaskNote, error) {
	return domain.TaskNote{}, notImplemented("GetTaskNote")
}

func (s *Store) ListTaskNotes(context.Context, int64) ([]domain.TaskNote, error) {
	return nil, notImplemented("ListTaskNotes")
}

func (s *Store) DeleteTaskNote(context.Context, int64) error {
	return notImplemented("DeleteTaskNote")
}

func (s *Store) CreateDocument(context.Context, *domain.Document) error {
	return notImplemented("CreateDocument")
}

func (s *Store) GetDocument(context.Context, int64) (domain.Document, error) {
	return domain.Document{}, notImplemented("GetDocument")
}

func (s *Store) ListDocuments(context.Context, store.DocumentFilter) ([]domain.Document, error) {
	return nil, notImplemented("ListDocuments")
}

func (s *Store) UpdateDocument(context.Context, *domain.Document) error {
	return notImplemented("UpdateDocument")
}

func (s *Store) SetDocumentArchived(context.Context, int64, time.Time) error {
	return notImplemented("SetDocumentArchived")
}

func (s *Store) SetDocumentScope(context.Context, int64, *int64, *int64, string) error {
	return notImplemented("SetDocumentScope")
}

func (s *Store) DeleteDocument(context.Context, int64) error {
	return notImplemented("DeleteDocument")
}
