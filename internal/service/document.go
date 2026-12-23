package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

// DocumentInput is the input of CreateDocument. A zero InitiativeID makes the
// document project-wide; an empty Slug is derived from the title.
type DocumentInput struct {
	InitiativeID int64
	Kind         domain.DocKind
	Title, Slug  string
	Body         string
}

// DocumentPatch changes the fields that are set; the slug never changes.
type DocumentPatch struct {
	Kind        *domain.DocKind
	Title, Body *string
}

// DocumentFilter selects documents. With neither InitiativeID nor ProjectOnly
// both scopes are listed; combining them is invalid. Archived documents and
// those of archived initiatives are listed only with IncludeArchived.
type DocumentFilter struct {
	InitiativeID    int64
	ProjectOnly     bool
	Kind            domain.DocKind
	IncludeArchived bool
}

// CreateDocument creates a document. It returns an error wrapping
// domain.ErrInvalid for a blank title or an unknown kind, store.ErrNotFound
// for an initiative of another project and ErrArchived for an archived
// initiative.
func (s *Service) CreateDocument(ctx context.Context, in DocumentInput) (DocumentView, error) {
	if err := domain.RequireText("title", in.Title); err != nil {
		return DocumentView{}, err
	}
	kind, err := domain.ParseDocKind(string(in.Kind))
	if err != nil {
		return DocumentView{}, err
	}
	var view DocumentView
	err = s.InTx(ctx, func(tx *Service) error {
		d := domain.Document{
			ProjectID: tx.projectID,
			Kind:      kind,
			Title:     strings.TrimSpace(in.Title),
			Body:      strings.TrimSpace(in.Body),
		}
		if in.InitiativeID != 0 {
			if _, err := tx.ownInitiative(ctx, in.InitiativeID); err != nil {
				return err
			}
			if err := tx.requireWritable(ctx, domain.KindInitiative, in.InitiativeID); err != nil {
				return err
			}
			id := in.InitiativeID
			d.InitiativeID = &id
		}
		view, err = tx.insertDocument(ctx, &d, in.Slug)
		return err
	})
	return view, err
}

// insertDocument stores d under slug, or one derived from its title when empty,
// then indexes and records it. It must run in a transaction.
func (s *Service) insertDocument(ctx context.Context, d *domain.Document, slug string) (DocumentView, error) {
	err := createWithSlug(slug, d.Title, string(d.Kind), func(slug string) error {
		d.Slug = slug
		return s.store.CreateDocument(ctx, d)
	})
	if err != nil {
		return DocumentView{}, err
	}
	if err := s.chunk(ctx, documentItem(*d)); err != nil {
		return DocumentView{}, err
	}
	view, err := s.documentViewOf(ctx, *d)
	if err != nil {
		return DocumentView{}, err
	}
	return view, s.record(ctx, event.DocumentCreated, domain.KindDocument, d.ID, view, event.Change{})
}

// GetDocument returns the document with its body, or store.ErrNotFound when it
// is not in the service's project.
func (s *Service) GetDocument(ctx context.Context, id int64) (DocumentView, error) {
	d, err := s.ownDocument(ctx, id)
	if err != nil {
		return DocumentView{}, err
	}
	v, err := s.documentViewOf(ctx, d)
	if err != nil {
		return DocumentView{}, err
	}
	if v.OriginIDs, err = s.originIDs(ctx, domain.KindDocument, id); err != nil {
		return DocumentView{}, err
	}
	return v, nil
}

// documentViewOf returns the view of d with its body.
func (s *Service) documentViewOf(ctx context.Context, d domain.Document) (DocumentView, error) {
	archived := false
	if d.InitiativeID != nil {
		i, err := s.store.GetInitiative(ctx, *d.InitiativeID)
		if err != nil {
			return DocumentView{}, err
		}
		archived = !i.ArchivedAt.IsZero()
	}
	return documentView(d, true, archived), nil
}

// ListDocuments returns the project's documents without bodies in ascending ID
// order.
func (s *Service) ListDocuments(ctx context.Context, f DocumentFilter) ([]DocumentView, error) {
	if f.InitiativeID != 0 && f.ProjectOnly {
		return nil, fmt.Errorf("%w: an initiative and project-wide documents only cannot be combined", domain.ErrInvalid)
	}
	if f.Kind != "" {
		if _, err := domain.ParseDocKind(string(f.Kind)); err != nil {
			return nil, err
		}
	}
	if f.InitiativeID != 0 {
		if _, err := s.ownInitiative(ctx, f.InitiativeID); err != nil {
			return nil, err
		}
	}
	docs, err := s.store.ListDocuments(ctx, store.DocumentFilter{
		ProjectID:       s.projectID,
		InitiativeID:    f.InitiativeID,
		ProjectOnly:     f.ProjectOnly,
		Kind:            f.Kind,
		ExcludeArchived: !f.IncludeArchived,
	})
	if err != nil {
		return nil, err
	}
	is, err := s.store.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: s.projectID})
	if err != nil {
		return nil, err
	}
	archived := make(map[int64]bool, len(is))
	for _, i := range is {
		archived[i.ID] = !i.ArchivedAt.IsZero()
	}
	views := make([]DocumentView, 0, len(docs))
	for _, d := range docs {
		views = append(views, documentView(d, false, d.InitiativeID != nil && archived[*d.InitiativeID]))
	}
	return views, nil
}

// UpdateDocument applies the patch. It returns ErrArchived when the document
// or its initiative is archived and an error wrapping domain.ErrInvalid for a
// blank title or an unknown kind. A patch that changes nothing records no
// event.
func (s *Service) UpdateDocument(ctx context.Context, id int64, p DocumentPatch) (DocumentView, error) {
	var view DocumentView
	err := s.InTx(ctx, func(tx *Service) error {
		d, err := tx.ownDocument(ctx, id)
		if err != nil {
			return err
		}
		if err := tx.requireWritable(ctx, domain.KindDocument, id); err != nil {
			return err
		}
		before := d
		if p.Kind != nil {
			k, err := domain.ParseDocKind(string(*p.Kind))
			if err != nil {
				return err
			}
			d.Kind = k
		}
		if p.Title != nil {
			if err := domain.RequireText("title", *p.Title); err != nil {
				return err
			}
			d.Title = strings.TrimSpace(*p.Title)
		}
		if p.Body != nil {
			d.Body = strings.TrimSpace(*p.Body)
		}
		if d == before {
			view, err = tx.documentViewOf(ctx, d)
			return err
		}
		if err := tx.store.UpdateDocument(ctx, &d); err != nil {
			return err
		}
		if err := tx.chunk(ctx, documentItem(d)); err != nil {
			return err
		}
		if view, err = tx.documentViewOf(ctx, d); err != nil {
			return err
		}
		return tx.record(ctx, event.DocumentUpdated, domain.KindDocument, id, view, renamed(before.Title, d.Title))
	})
	return view, err
}

// requireFreeDocumentSlug returns an error wrapping store.ErrConflict when a
// document other than d in the destination scope (the initiative, or the
// project when nil) already has the slug.
func (s *Service) requireFreeDocumentSlug(ctx context.Context, d domain.Document, initiativeID *int64, slug string) error {
	f := store.DocumentFilter{ProjectID: s.projectID, ProjectOnly: initiativeID == nil}
	if initiativeID != nil {
		f.InitiativeID = *initiativeID
	}
	docs, err := s.store.ListDocuments(ctx, f)
	if err != nil {
		return err
	}
	for _, other := range docs {
		if other.Slug == slug && other.ID != d.ID {
			return fmt.Errorf("%w: %s already uses the slug %q there; retry with a new slug",
				store.ErrConflict, domain.FormatID(domain.KindDocument, other.ID), slug)
		}
	}
	return nil
}

// PromoteDocument makes an initiative's document project-wide and records the
// initiative as its origin. A non-empty slug replaces the document's slug.
func (s *Service) PromoteDocument(ctx context.Context, id int64, slug string) (DocumentView, error) {
	return s.moveDocument(ctx, id, slug, true)
}

// ReturnDocument moves a promoted document back to its origin initiative. A
// non-empty slug replaces the document's slug.
func (s *Service) ReturnDocument(ctx context.Context, id int64, slug string) (DocumentView, error) {
	return s.moveDocument(ctx, id, slug, false)
}

func (s *Service) moveDocument(ctx context.Context, id int64, slug string, promote bool) (DocumentView, error) {
	what := domain.FormatID(domain.KindDocument, id)
	var view DocumentView
	err := s.InTx(ctx, func(tx *Service) error {
		d, err := tx.ownDocument(ctx, id)
		if err != nil {
			return err
		}
		if slug != "" {
			if err := domain.ValidateSlug(slug); err != nil {
				return err
			}
		}
		if err := tx.requireWritable(ctx, domain.KindDocument, id); err != nil {
			return err
		}
		var dest, origin *int64
		if promote {
			if d.InitiativeID == nil {
				return fmt.Errorf("%w: %s is already project-wide", domain.ErrInvalid, what)
			}
			origin = d.InitiativeID
		} else {
			if d.OriginInitiativeID == nil {
				return fmt.Errorf("%w: %s has no origin initiative to return to", domain.ErrInvalid, what)
			}
			if err := tx.requireWritable(ctx, domain.KindInitiative, *d.OriginInitiativeID); err != nil {
				return err
			}
			dest = d.OriginInitiativeID
		}
		use := slug
		if use == "" {
			use = d.Slug
		}
		if err := tx.requireFreeDocumentSlug(ctx, d, dest, use); err != nil {
			return err
		}
		if err := tx.store.SetDocumentScope(ctx, id, dest, origin, slug); err != nil {
			return err
		}
		moved, err := tx.store.GetDocument(ctx, id)
		if err != nil {
			return err
		}
		if err := tx.chunk(ctx, documentItem(moved)); err != nil {
			return err
		}
		if view, err = tx.documentViewOf(ctx, moved); err != nil {
			return err
		}
		return tx.record(ctx, event.DocumentUpdated, domain.KindDocument, id, view, event.Change{})
	})
	return view, err
}
