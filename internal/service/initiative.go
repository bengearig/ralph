package service

import (
	"context"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

// InitiativeInput is the input of CreateInitiative; an empty Slug is derived
// from the title.
type InitiativeInput struct {
	Title, Slug, Brief string
}

// InitiativePatch changes the fields that are set; the slug never changes.
type InitiativePatch struct {
	Title, Brief *string
}

// CreateInitiative creates an initiative in the service's project. It returns
// an error wrapping domain.ErrInvalid when the title is blank.
func (s *Service) CreateInitiative(ctx context.Context, in InitiativeInput) (InitiativeView, error) {
	if err := domain.RequireText("title", in.Title); err != nil {
		return InitiativeView{}, err
	}
	var view InitiativeView
	err := s.InTx(ctx, func(tx *Service) error {
		i := domain.Initiative{
			ProjectID: tx.projectID,
			Title:     strings.TrimSpace(in.Title),
			Brief:     strings.TrimSpace(in.Brief),
		}
		err := createWithSlug(in.Slug, i.Title, "initiative", func(slug string) error {
			i.Slug = slug
			return tx.store.CreateInitiative(ctx, &i)
		})
		if err != nil {
			return err
		}
		it := initiativeItem(i)
		if err := tx.chunk(ctx, it); err != nil {
			return err
		}
		view = initiativeView(i)
		return tx.record(ctx, event.InitiativeCreated, domain.KindInitiative, i.ID, view, event.Change{})
	})
	return view, err
}

// GetInitiative returns the initiative, or store.ErrNotFound when it is not
// in the service's project.
func (s *Service) GetInitiative(ctx context.Context, id int64) (InitiativeView, error) {
	i, err := s.ownInitiative(ctx, id)
	if err != nil {
		return InitiativeView{}, err
	}
	v := initiativeView(i)
	if v.Card, err = s.newCardReader(false).view(ctx, domain.KindInitiative, id); err != nil {
		return InitiativeView{}, err
	}
	return v, nil
}

// ListInitiatives returns the project's initiatives in ascending ID order;
// archived ones only with opts.IncludeArchived.
func (s *Service) ListInitiatives(ctx context.Context, opts ListOptions) ([]InitiativeView, error) {
	is, err := s.store.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: s.projectID, ExcludeArchived: !opts.IncludeArchived})
	if err != nil {
		return nil, err
	}
	views := make([]InitiativeView, 0, len(is))
	cards := s.newCardReader(true)
	for _, i := range is {
		v := initiativeView(i)
		if v.Card, err = cards.view(ctx, domain.KindInitiative, i.ID); err != nil {
			return nil, err
		}
		views = append(views, v)
	}
	return views, nil
}

// UpdateInitiative applies the patch. It returns ErrArchived when the
// initiative is archived and an error wrapping domain.ErrInvalid when a set
// title is blank.
func (s *Service) UpdateInitiative(ctx context.Context, id int64, p InitiativePatch) (InitiativeView, error) {
	var view InitiativeView
	err := s.InTx(ctx, func(tx *Service) error {
		i, err := tx.ownInitiative(ctx, id)
		if err != nil {
			return err
		}
		if err := tx.requireWritable(ctx, domain.KindInitiative, id); err != nil {
			return err
		}
		previous := i.Title
		if p.Title != nil {
			if err := domain.RequireText("title", *p.Title); err != nil {
				return err
			}
			i.Title = strings.TrimSpace(*p.Title)
		}
		if p.Brief != nil {
			i.Brief = strings.TrimSpace(*p.Brief)
		}
		if err := tx.store.UpdateInitiative(ctx, &i); err != nil {
			return err
		}
		if err := tx.chunk(ctx, initiativeItem(i)); err != nil {
			return err
		}
		view = initiativeView(i)
		return tx.record(ctx, event.InitiativeUpdated, domain.KindInitiative, id, view, renamed(previous, i.Title))
	})
	return view, err
}
