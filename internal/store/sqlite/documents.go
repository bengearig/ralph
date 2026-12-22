package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

const documentColumns = `id, stable_id, project_id, initiative_id, origin_initiative_id, kind, slug, title, body,
	archived_at, created_at, updated_at`

func scanDocument(row scanner) (domain.Document, error) {
	var d domain.Document
	var initiative, origin sql.NullInt64
	var kind string
	var archived sql.NullString
	var created, updated string
	if err := row.Scan(&d.ID, &d.StableID, &d.ProjectID, &initiative, &origin, &kind, &d.Slug, &d.Title, &d.Body,
		&archived, &created, &updated); err != nil {
		return domain.Document{}, err
	}
	d.Kind = domain.DocKind(kind)
	if initiative.Valid {
		d.InitiativeID = &initiative.Int64
	}
	if origin.Valid {
		d.OriginInitiativeID = &origin.Int64
	}
	var err error
	if archived.Valid {
		if d.ArchivedAt, err = parseTime(archived.String); err != nil {
			return domain.Document{}, err
		}
	}
	if d.CreatedAt, err = parseTime(created); err != nil {
		return domain.Document{}, err
	}
	if d.UpdatedAt, err = parseTime(updated); err != nil {
		return domain.Document{}, err
	}
	return d, nil
}

// checkInitiativeInProject verifies that the initiative exists and belongs to the project.
func (s *Store) checkInitiativeInProject(ctx context.Context, initiativeID, projectID int64, what string) error {
	var owner int64
	if err := s.q.QueryRowContext(ctx, `SELECT project_id FROM initiatives WHERE id = ?`, initiativeID).Scan(&owner); err != nil {
		return mapError(err, what+": initiative", false)
	}
	if owner != projectID {
		return fmt.Errorf("%s: initiative %d belongs to another project: %w", what, initiativeID, domain.ErrInvalid)
	}
	return nil
}

// CreateDocument stores a document.
func (s *Store) CreateDocument(ctx context.Context, d *domain.Document) error {
	if err := d.Validate(); err != nil {
		return err
	}
	sid, err := stableID(d.StableID)
	if err != nil {
		return err
	}
	what := fmt.Sprintf("creating document %q", d.Slug)
	created := *d
	err = s.inTx(ctx, func(tx *Store) error {
		var exists int64
		if err := tx.q.QueryRowContext(ctx, `SELECT id FROM projects WHERE id = ?`, d.ProjectID).Scan(&exists); err != nil {
			return mapError(err, what+": project", false)
		}
		for _, id := range []*int64{d.InitiativeID, d.OriginInitiativeID} {
			if id == nil {
				continue
			}
			if err := tx.checkInitiativeInProject(ctx, *id, d.ProjectID, what); err != nil {
				return err
			}
		}
		now := tx.now().UTC()
		at := createdOr(d.CreatedAt, now)
		res, err := tx.q.ExecContext(ctx,
			`INSERT INTO documents (stable_id, project_id, initiative_id, origin_initiative_id, kind, slug, title, body,
				archived_at, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			sid, d.ProjectID, nullableID(d.InitiativeID), nullableID(d.OriginInitiativeID), string(d.Kind), d.Slug,
			d.Title, d.Body, nullableTime(d.ArchivedAt), formatTime(at), formatTime(now))
		if err != nil {
			return mapError(err, what, false)
		}
		created.ID, err = res.LastInsertId()
		if err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		created.StableID, created.CreatedAt, created.UpdatedAt = sid, at, now
		return nil
	})
	if err != nil {
		return err
	}
	*d = created
	return nil
}

// GetDocument returns the document with the ID.
func (s *Store) GetDocument(ctx context.Context, id int64) (domain.Document, error) {
	d, err := scanDocument(s.q.QueryRowContext(ctx, `SELECT `+documentColumns+` FROM documents WHERE id = ?`, id))
	return d, mapError(err, fmt.Sprintf("document %d", id), false)
}

// ListDocuments returns the filtered documents in ascending ID order.
func (s *Store) ListDocuments(ctx context.Context, f store.DocumentFilter) ([]domain.Document, error) {
	if f.ProjectID == 0 {
		return nil, fmt.Errorf("listing documents: project ID is required: %w", domain.ErrInvalid)
	}
	var b strings.Builder
	b.WriteString(`SELECT ` + documentColumns + ` FROM documents d WHERE d.project_id = ?`)
	args := []any{f.ProjectID}
	switch {
	case f.ProjectOnly:
		b.WriteString(` AND d.initiative_id IS NULL`)
	case f.InitiativeID != 0:
		b.WriteString(` AND d.initiative_id = ?`)
		args = append(args, f.InitiativeID)
	}
	if f.Kind != "" {
		b.WriteString(` AND d.kind = ?`)
		args = append(args, string(f.Kind))
	}
	if f.ExcludeArchived {
		b.WriteString(` AND d.archived_at IS NULL AND (d.initiative_id IS NULL OR
			NOT EXISTS (SELECT 1 FROM initiatives i WHERE i.id = d.initiative_id AND i.archived_at IS NOT NULL))`)
	}
	b.WriteString(` ORDER BY d.id`)
	rows, err := s.q.QueryContext(ctx, b.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("listing documents: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.Document
	for rows.Next() {
		d, err := scanDocument(rows)
		if err != nil {
			return nil, fmt.Errorf("listing documents: %w", err)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing documents: %w", err)
	}
	return out, nil
}

// UpdateDocument writes the kind, slug, title and body and sets UpdatedAt.
func (s *Store) UpdateDocument(ctx context.Context, d *domain.Document) error {
	if err := d.Validate(); err != nil {
		return err
	}
	what := fmt.Sprintf("updating document %d", d.ID)
	now := s.now().UTC()
	res, err := s.q.ExecContext(ctx,
		`UPDATE documents SET kind = ?, slug = ?, title = ?, body = ?, updated_at = ? WHERE id = ?`,
		string(d.Kind), d.Slug, d.Title, d.Body, formatTime(now), d.ID)
	if err != nil {
		return mapError(err, what, false)
	}
	if err := affectedOne(res, what); err != nil {
		return err
	}
	d.UpdatedAt = now
	return nil
}

// SetDocumentArchived sets the archive time; a zero time clears it.
func (s *Store) SetDocumentArchived(ctx context.Context, id int64, at time.Time) error {
	what := fmt.Sprintf("archiving document %d", id)
	res, err := s.q.ExecContext(ctx, `UPDATE documents SET archived_at = ? WHERE id = ?`, nullableTime(at), id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

// SetDocumentScope moves the document to the initiative, or project-wide when
// initiativeID is nil, and sets the origin, the slug when not empty, and UpdatedAt.
func (s *Store) SetDocumentScope(ctx context.Context, id int64, initiativeID, originInitiativeID *int64, slug string) error {
	what := fmt.Sprintf("setting scope of document %d", id)
	if slug != "" {
		if err := domain.ValidateSlug(slug); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
	}
	if initiativeID != nil && originInitiativeID != nil {
		return fmt.Errorf("%s: origin initiative must be unset in an initiative scope: %w", what, domain.ErrInvalid)
	}
	return s.inTx(ctx, func(tx *Store) error {
		var projectID int64
		if err := tx.q.QueryRowContext(ctx, `SELECT project_id FROM documents WHERE id = ?`, id).Scan(&projectID); err != nil {
			return mapError(err, what, false)
		}
		for _, ref := range []*int64{initiativeID, originInitiativeID} {
			if ref == nil {
				continue
			}
			if err := tx.checkInitiativeInProject(ctx, *ref, projectID, what); err != nil {
				return err
			}
		}
		res, err := tx.q.ExecContext(ctx,
			`UPDATE documents SET initiative_id = ?, origin_initiative_id = ?, slug = IIF(? = '', slug, ?), updated_at = ? WHERE id = ?`,
			nullableID(initiativeID), nullableID(originInitiativeID), slug, slug, formatTime(tx.now().UTC()), id)
		if err != nil {
			return mapError(err, what, false)
		}
		return affectedOne(res, what)
	})
}

// DeleteDocument deletes the document.
func (s *Store) DeleteDocument(ctx context.Context, id int64) error {
	what := fmt.Sprintf("deleting document %d", id)
	res, err := s.q.ExecContext(ctx, `DELETE FROM documents WHERE id = ?`, id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}
