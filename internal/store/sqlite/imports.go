package sqlite

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
)

const importColumns = `id, project_id, path, status, content, content_hash, size, last_done_hash, note, queued_at, processed_at`

// formatOptionalTime stores an unset time as empty text.
func formatOptionalTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return formatTime(t)
}

func scanImport(row scanner) (domain.Import, error) {
	var im domain.Import
	var status, queued, processed string
	if err := row.Scan(&im.ID, &im.ProjectID, &im.Path, &status, &im.Content, &im.ContentHash, &im.Size,
		&im.LastDoneHash, &im.Note, &queued, &processed); err != nil {
		return domain.Import{}, err
	}
	im.Status = domain.ImportStatus(status)
	var err error
	if im.QueuedAt, err = parseTime(queued); err != nil {
		return domain.Import{}, err
	}
	if processed != "" {
		if im.ProcessedAt, err = parseTime(processed); err != nil {
			return domain.Import{}, err
		}
	}
	return im, nil
}

// CreateImport stores an import record.
func (s *Store) CreateImport(ctx context.Context, im *domain.Import) error {
	if err := im.Validate(); err != nil {
		return err
	}
	what := fmt.Sprintf("creating import %q", im.Path)
	created := *im
	err := s.inTx(ctx, func(tx *Store) error {
		var exists int64
		if err := tx.q.QueryRowContext(ctx, `SELECT id FROM projects WHERE id = ?`, im.ProjectID).Scan(&exists); err != nil {
			return mapError(err, what+": project", false)
		}
		if created.QueuedAt.IsZero() {
			created.QueuedAt = tx.now().UTC()
		}
		res, err := tx.q.ExecContext(ctx,
			`INSERT INTO imports (project_id, path, status, content, content_hash, size, last_done_hash, note, queued_at, processed_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			im.ProjectID, im.Path, string(im.Status), im.Content, im.ContentHash, im.Size, im.LastDoneHash, im.Note,
			formatTime(created.QueuedAt), formatOptionalTime(im.ProcessedAt))
		if err != nil {
			return mapError(err, what, false)
		}
		if created.ID, err = res.LastInsertId(); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		created.QueuedAt = created.QueuedAt.UTC()
		return nil
	})
	if err != nil {
		return err
	}
	*im = created
	return nil
}

// GetImportByPath returns the project's import with the path.
func (s *Store) GetImportByPath(ctx context.Context, projectID int64, path string) (domain.Import, error) {
	im, err := scanImport(s.q.QueryRowContext(ctx,
		`SELECT `+importColumns+` FROM imports WHERE project_id = ? AND path = ?`, projectID, path))
	return im, mapError(err, fmt.Sprintf("import %q", path), false)
}

// UpdateImport writes every column except ID, ProjectID and Path.
func (s *Store) UpdateImport(ctx context.Context, im *domain.Import) error {
	what := fmt.Sprintf("updating import %d", im.ID)
	if !slices.Contains(domain.ImportStatuses(), im.Status) {
		return fmt.Errorf("%s: Status %q is not a known import status: %w", what, im.Status, domain.ErrInvalid)
	}
	if im.Size < 0 {
		return fmt.Errorf("%s: Size must not be negative, got %d: %w", what, im.Size, domain.ErrInvalid)
	}
	res, err := s.q.ExecContext(ctx,
		`UPDATE imports SET status = ?, content = ?, content_hash = ?, size = ?, last_done_hash = ?, note = ?,
			queued_at = ?, processed_at = ? WHERE id = ?`,
		string(im.Status), im.Content, im.ContentHash, im.Size, im.LastDoneHash, im.Note,
		formatTime(im.QueuedAt), formatOptionalTime(im.ProcessedAt), im.ID)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

// ListImports returns the project's imports ordered by path.
func (s *Store) ListImports(ctx context.Context, projectID int64, statuses []domain.ImportStatus) ([]domain.Import, error) {
	const what = "listing imports"
	if projectID == 0 {
		return nil, fmt.Errorf("%s: project ID is required: %w", what, domain.ErrInvalid)
	}
	query := `SELECT ` + importColumns + ` FROM imports WHERE project_id = ?`
	args := []any{projectID}
	if len(statuses) > 0 {
		query += ` AND status IN (?` + strings.Repeat(`, ?`, len(statuses)-1) + `)`
		for _, st := range statuses {
			args = append(args, string(st))
		}
	}
	rows, err := s.q.QueryContext(ctx, query+` ORDER BY path`, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	out, err := collectRows(rows, what, scanImport)
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []domain.Import{}
	}
	return out, nil
}

// AddImportLink ties the import to a document of its project.
func (s *Store) AddImportLink(ctx context.Context, importID, documentID int64, rel domain.ImportRelation) error {
	what := fmt.Sprintf("linking import %d to document %d", importID, documentID)
	if !slices.Contains(domain.ImportRelations(), rel) {
		return fmt.Errorf("%s: unknown relation %q: %w", what, rel, domain.ErrInvalid)
	}
	return s.inTx(ctx, func(tx *Store) error {
		var importProject, documentProject int64
		if err := tx.q.QueryRowContext(ctx, `SELECT project_id FROM imports WHERE id = ?`, importID).Scan(&importProject); err != nil {
			return mapError(err, what+": import", false)
		}
		if err := tx.q.QueryRowContext(ctx, `SELECT project_id FROM documents WHERE id = ?`, documentID).Scan(&documentProject); err != nil {
			return mapError(err, what+": document", false)
		}
		if importProject != documentProject {
			return fmt.Errorf("%s: document belongs to another project: %w", what, domain.ErrInvalid)
		}
		_, err := tx.q.ExecContext(ctx,
			`INSERT INTO import_documents (import_id, document_id, relation, created_at) VALUES (?, ?, ?, ?)
			 ON CONFLICT (import_id, document_id, relation) DO NOTHING`,
			importID, documentID, string(rel), formatTime(tx.now()))
		return mapError(err, what, false)
	})
}

// ListImportLinks returns an import's links in creation order.
func (s *Store) ListImportLinks(ctx context.Context, importID int64) ([]domain.ImportLink, error) {
	const what = "listing import links"
	rows, err := s.q.QueryContext(ctx,
		`SELECT document_id, relation, created_at FROM import_documents WHERE import_id = ?
		 ORDER BY created_at, document_id, relation`, importID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	out, err := collectRows(rows, what, func(row scanner) (domain.ImportLink, error) {
		var l domain.ImportLink
		var rel, created string
		if err := row.Scan(&l.DocumentID, &rel, &created); err != nil {
			return domain.ImportLink{}, err
		}
		l.Relation = domain.ImportRelation(rel)
		var err error
		l.CreatedAt, err = parseTime(created)
		return l, err
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []domain.ImportLink{}
	}
	return out, nil
}
