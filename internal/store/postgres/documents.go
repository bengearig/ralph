package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

const documentColumns = `id, stable_id, project_id, initiative_id, origin_initiative_id, kind, slug, title, body,
	archived_at, created_at, updated_at`

func scanDocument(row pgx.Row) (domain.Document, error) {
	var d domain.Document
	var kind string
	var archived *string
	var created, updated string
	if err := row.Scan(&d.ID, &d.StableID, &d.ProjectID, &d.InitiativeID, &d.OriginInitiativeID, &kind, &d.Slug,
		&d.Title, &d.Body, &archived, &created, &updated); err != nil {
		return domain.Document{}, err
	}
	d.Kind = domain.DocKind(kind)
	var err error
	if archived != nil {
		if d.ArchivedAt, err = parseTime(*archived); err != nil {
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
	if err := s.q.QueryRow(ctx, `SELECT project_id FROM initiatives WHERE id = $1`, initiativeID).Scan(&owner); err != nil {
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
	if err := checkText(what, d.Title, d.Body); err != nil {
		return err
	}
	created := *d
	err = s.write(ctx, func(tx *Store) error {
		var exists int64
		if err := tx.q.QueryRow(ctx, `SELECT id FROM projects WHERE id = $1`, d.ProjectID).Scan(&exists); err != nil {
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
		now := time.Now().UTC()
		at := createdOr(d.CreatedAt, now)
		created.StableID, created.CreatedAt, created.UpdatedAt = sid, at, now
		return mapError(tx.q.QueryRow(ctx,
			`INSERT INTO documents (stable_id, project_id, initiative_id, origin_initiative_id, kind, slug, title, body,
				archived_at, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING id`,
			sid, d.ProjectID, d.InitiativeID, d.OriginInitiativeID, string(d.Kind), d.Slug,
			d.Title, d.Body, nullableTime(d.ArchivedAt), formatTime(at), formatTime(now)).Scan(&created.ID), what, false)
	})
	if err != nil {
		return err
	}
	*d = created
	return nil
}

// GetDocument returns the document with the ID.
func (s *Store) GetDocument(ctx context.Context, id int64) (domain.Document, error) {
	d, err := scanDocument(s.q.QueryRow(ctx, `SELECT `+documentColumns+` FROM documents WHERE id = $1`, id))
	return d, mapError(err, fmt.Sprintf("document %d", id), false)
}

// ListDocuments returns the filtered documents in ascending ID order.
func (s *Store) ListDocuments(ctx context.Context, f store.DocumentFilter) ([]domain.Document, error) {
	if f.ProjectID == 0 {
		return nil, fmt.Errorf("listing documents: project ID is required: %w", domain.ErrInvalid)
	}
	if !holdable(string(f.Kind)) {
		return nil, nil
	}
	var args queryArgs
	query := `SELECT ` + documentColumns + ` FROM documents d WHERE d.project_id = ` + args.add(f.ProjectID)
	switch {
	case f.ProjectOnly:
		query += ` AND d.initiative_id IS NULL`
	case f.InitiativeID != 0:
		query += ` AND d.initiative_id = ` + args.add(f.InitiativeID)
	}
	if f.Kind != "" {
		query += ` AND d.kind = ` + args.add(string(f.Kind))
	}
	if f.ExcludeArchived {
		query += ` AND d.archived_at IS NULL AND (d.initiative_id IS NULL OR
			NOT EXISTS (SELECT 1 FROM initiatives i WHERE i.id = d.initiative_id AND i.archived_at IS NOT NULL))`
	}
	rows, err := s.q.Query(ctx, query+` ORDER BY d.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("listing documents: %w", err)
	}
	defer rows.Close()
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
	if err := checkText(what, d.Title, d.Body); err != nil {
		return err
	}
	var now time.Time
	err := s.write(ctx, func(tx *Store) error {
		now = time.Now().UTC()
		tag, err := tx.q.Exec(ctx,
			`UPDATE documents SET kind = $1, slug = $2, title = $3, body = $4, updated_at = $5 WHERE id = $6`,
			string(d.Kind), d.Slug, d.Title, d.Body, formatTime(now), d.ID)
		if err != nil {
			return mapError(err, what, false)
		}
		return affectedOne(tag, what)
	})
	if err != nil {
		return err
	}
	d.UpdatedAt = now
	return nil
}

// SetDocumentArchived sets the archive time; a zero time clears it.
func (s *Store) SetDocumentArchived(ctx context.Context, id int64, at time.Time) error {
	what := fmt.Sprintf("archiving document %d", id)
	return s.write(ctx, func(tx *Store) error {
		tag, err := tx.q.Exec(ctx, `UPDATE documents SET archived_at = $1 WHERE id = $2`, nullableTime(at), id)
		if err != nil {
			return mapError(err, what, false)
		}
		return affectedOne(tag, what)
	})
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
	return s.write(ctx, func(tx *Store) error {
		var projectID int64
		if err := tx.q.QueryRow(ctx, `SELECT project_id FROM documents WHERE id = $1`, id).Scan(&projectID); err != nil {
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
		tag, err := tx.q.Exec(ctx,
			`UPDATE documents SET initiative_id = $1, origin_initiative_id = $2,
				slug = CASE WHEN $3 = '' THEN slug ELSE $3 END, updated_at = $4 WHERE id = $5`,
			initiativeID, originInitiativeID, slug, formatTime(time.Now()), id)
		if err != nil {
			return mapError(err, what, false)
		}
		return affectedOne(tag, what)
	})
}

// DeleteDocument deletes the document.
func (s *Store) DeleteDocument(ctx context.Context, id int64) error {
	return s.deleteResource(ctx, domain.KindDocument, id, fmt.Sprintf("deleting document %d", id))
}
