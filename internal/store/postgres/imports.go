package postgres

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bengearig/ralph/internal/domain"
)

const importColumns = `id, project_id, path, status, content, content_hash, size, last_done_hash, note, queued_at, processed_at`

func scanImport(row pgx.Row) (domain.Import, error) {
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
	if im.ProcessedAt, err = parseOptionalTime(processed); err != nil {
		return domain.Import{}, err
	}
	return im, nil
}

// CreateImport stores an import record.
func (s *Store) CreateImport(ctx context.Context, im *domain.Import) error {
	if err := im.Validate(); err != nil {
		return err
	}
	if err := checkText(fmt.Sprintf("creating an import in project %d", im.ProjectID),
		im.Path, im.Content, im.ContentHash, im.LastDoneHash, im.Note); err != nil {
		return err
	}
	what := fmt.Sprintf("creating import %q", im.Path)
	created := *im
	err := s.write(ctx, func(tx *Store) error {
		var exists int64
		if err := tx.q.QueryRow(ctx, `SELECT id FROM projects WHERE id = $1`, im.ProjectID).Scan(&exists); err != nil {
			return mapError(err, what+": project", false)
		}
		created.QueuedAt = createdOr(im.QueuedAt, time.Now())
		return mapError(tx.q.QueryRow(ctx,
			`INSERT INTO imports (project_id, path, status, content, content_hash, size, last_done_hash, note, queued_at, processed_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING id`,
			im.ProjectID, im.Path, string(im.Status), im.Content, im.ContentHash, im.Size, im.LastDoneHash, im.Note,
			formatTime(created.QueuedAt), formatOptionalTime(im.ProcessedAt)).Scan(&created.ID), what, false)
	})
	if err != nil {
		return err
	}
	*im = created
	return nil
}

// GetImportByPath returns the project's import with the path.
func (s *Store) GetImportByPath(ctx context.Context, projectID int64, path string) (domain.Import, error) {
	what := fmt.Sprintf("import %q", path)
	if !holdable(path) {
		return domain.Import{}, mapError(pgx.ErrNoRows, what, false)
	}
	im, err := scanImport(s.q.QueryRow(ctx,
		`SELECT `+importColumns+` FROM imports WHERE project_id = $1 AND path = $2`, projectID, path))
	return im, mapError(err, what, false)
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
	if err := checkText(what, im.Content, im.ContentHash, im.LastDoneHash, im.Note); err != nil {
		return err
	}
	return s.setColumns(ctx, what,
		`UPDATE imports SET status = $1, content = $2, content_hash = $3, size = $4, last_done_hash = $5, note = $6,
			queued_at = $7, processed_at = $8 WHERE id = $9`,
		string(im.Status), im.Content, im.ContentHash, im.Size, im.LastDoneHash, im.Note,
		formatTime(im.QueuedAt), formatOptionalTime(im.ProcessedAt), im.ID)
}

// ListImports returns the project's imports ordered by path.
func (s *Store) ListImports(ctx context.Context, projectID int64, statuses []domain.ImportStatus) ([]domain.Import, error) {
	const what = "listing imports"
	if projectID == 0 {
		return nil, fmt.Errorf("%s: project ID is required: %w", what, domain.ErrInvalid)
	}
	var args queryArgs
	query := `SELECT ` + importColumns + ` FROM imports WHERE project_id = ` + args.add(projectID)
	if len(statuses) > 0 {
		wanted := make([]string, 0, len(statuses))
		for _, st := range statuses {
			if holdable(string(st)) {
				wanted = append(wanted, string(st))
			}
		}
		query += ` AND status = ANY(` + args.add(wanted) + `)`
	}
	return queryAll(ctx, s.q, what, scanImport, query+` ORDER BY path`, args...)
}

// AddImportLink ties the import to a document of its project.
func (s *Store) AddImportLink(ctx context.Context, importID, documentID int64, rel domain.ImportRelation) error {
	what := fmt.Sprintf("linking import %d to document %d", importID, documentID)
	if !slices.Contains(domain.ImportRelations(), rel) {
		return fmt.Errorf("%s: unknown relation %q: %w", what, rel, domain.ErrInvalid)
	}
	return s.write(ctx, func(tx *Store) error {
		var importProject, documentProject int64
		if err := tx.q.QueryRow(ctx, `SELECT project_id FROM imports WHERE id = $1`, importID).Scan(&importProject); err != nil {
			return mapError(err, what+": import", false)
		}
		if err := tx.q.QueryRow(ctx, `SELECT project_id FROM documents WHERE id = $1`, documentID).Scan(&documentProject); err != nil {
			return mapError(err, what+": document", false)
		}
		if importProject != documentProject {
			return fmt.Errorf("%s: document belongs to another project: %w", what, domain.ErrInvalid)
		}
		_, err := tx.q.Exec(ctx,
			`INSERT INTO import_documents (import_id, document_id, relation, created_at) VALUES ($1, $2, $3, $4)
			 ON CONFLICT (import_id, document_id, relation) DO NOTHING`,
			importID, documentID, string(rel), formatTime(time.Now()))
		return mapError(err, what, false)
	})
}

// ListImportLinks returns an import's links in creation order.
func (s *Store) ListImportLinks(ctx context.Context, importID int64) ([]domain.ImportLink, error) {
	return queryAll(ctx, s.q, "listing import links", func(row pgx.Row) (domain.ImportLink, error) {
		var l domain.ImportLink
		var rel, created string
		if err := row.Scan(&l.DocumentID, &rel, &created); err != nil {
			return domain.ImportLink{}, err
		}
		l.Relation = domain.ImportRelation(rel)
		var err error
		l.CreatedAt, err = parseTime(created)
		return l, err
	}, `SELECT document_id, relation, created_at FROM import_documents WHERE import_id = $1
		ORDER BY created_at, document_id, relation`, importID)
}
