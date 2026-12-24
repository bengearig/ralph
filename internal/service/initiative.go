package service

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

// InitiativeInput is the input of CreateInitiative; an empty Slug is derived
// from the title.
type InitiativeInput struct {
	Title, Slug, Brief string
	ParentCard, Sprint string
}

// InitiativePatch changes the fields that are set; the slug never changes.
type InitiativePatch struct {
	Title, Brief       *string
	ParentCard, Sprint *string
}

var parentCardPattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]*-[0-9]+$`)

const maxSprintLength = 255

// cleanParentCard trims the key and checks its shape only.
func cleanParentCard(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v != "" && !parentCardPattern.MatchString(v) {
		return "", fmt.Errorf("%w: parent card %q is not a card key such as PROJ-123", domain.ErrInvalid, v)
	}
	return v, nil
}

// cleanSprint trims the name and rejects line breaks and long names.
func cleanSprint(v string) (string, error) {
	v = strings.TrimSpace(v)
	if strings.ContainsAny(v, "\r\n") {
		return "", fmt.Errorf("%w: sprint must not contain line breaks", domain.ErrInvalid)
	}
	if utf8.RuneCountInString(v) > maxSprintLength {
		return "", fmt.Errorf("%w: sprint must be at most %d characters", domain.ErrInvalid, maxSprintLength)
	}
	return v, nil
}

// CreateInitiative creates an initiative in the service's project. It returns
// an error wrapping domain.ErrInvalid when the title is blank.
func (s *Service) CreateInitiative(ctx context.Context, in InitiativeInput) (InitiativeView, error) {
	if err := s.loopScope.Refuse("an initiative"); err != nil {
		return InitiativeView{}, err
	}
	if err := domain.RequireText("title", in.Title); err != nil {
		return InitiativeView{}, err
	}
	var view InitiativeView
	err := s.InTx(ctx, func(tx *Service) error {
		var err error
		view, err = tx.createInitiative(ctx, in)
		return err
	})
	return view, err
}

// createInitiative creates and records the initiative. It must run in a
// transaction.
func (s *Service) createInitiative(ctx context.Context, in InitiativeInput) (InitiativeView, error) {
	if err := domain.RequireText("title", in.Title); err != nil {
		return InitiativeView{}, err
	}
	parentCard, err := cleanParentCard(in.ParentCard)
	if err != nil {
		return InitiativeView{}, err
	}
	sprint, err := cleanSprint(in.Sprint)
	if err != nil {
		return InitiativeView{}, err
	}
	i := domain.Initiative{
		ProjectID:  s.projectID,
		Title:      strings.TrimSpace(in.Title),
		Brief:      strings.TrimSpace(in.Brief),
		ParentCard: parentCard,
		Sprint:     sprint,
	}
	if err := s.insertInitiative(ctx, &i, in.Slug); err != nil {
		return InitiativeView{}, err
	}
	return initiativeView(i), nil
}

// insertInitiative stores i under slug, or one derived from its title when
// empty, then indexes and records it. An implicit one is neither indexed nor
// recorded. It must run in a transaction.
func (s *Service) insertInitiative(ctx context.Context, i *domain.Initiative, slug string) error {
	err := createWithSlug(slug, i.Title, "initiative", func(slug string) error {
		i.Slug = slug
		return s.store.CreateInitiative(ctx, i)
	})
	if err != nil {
		return err
	}
	if !i.Implicit {
		if err := s.chunk(ctx, initiativeItem(*i)); err != nil {
			return err
		}
	}
	return s.record(ctx, event.InitiativeCreated, domain.KindInitiative, i.ID, initiativeView(*i), event.Change{})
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
	src, ok, err := s.GetSource(ctx, id)
	if err != nil {
		return InitiativeView{}, err
	}
	if ok {
		v.Source = &src
	}
	if !i.Implicit {
		if v.OriginIDs, err = s.originIDs(ctx, domain.KindInitiative, id); err != nil {
			return InitiativeView{}, err
		}
	}
	return v, nil
}

// ListInitiatives returns the project's initiatives in ascending ID order;
// archived ones only with opts.IncludeArchived.
func (s *Service) ListInitiatives(ctx context.Context, opts ListOptions) ([]InitiativeView, error) {
	is, err := s.store.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: s.projectID, ExcludeArchived: !opts.IncludeArchived, Implicit: s.implicitMode()})
	if err != nil {
		return nil, err
	}
	sources, err := s.sourceViews(ctx)
	if err != nil {
		return nil, err
	}
	views := make([]InitiativeView, 0, len(is))
	cards := s.newCardReader(true)
	for _, i := range is {
		v := initiativeView(i)
		if src, ok := sources[i.ID]; ok {
			v.Source = &src
		}
		if v.Card, err = cards.view(ctx, domain.KindInitiative, i.ID); err != nil {
			return nil, err
		}
		views = append(views, v)
	}
	return views, nil
}

// UpdateInitiative applies the patch; a set empty parent card or sprint clears
// it. It returns ErrArchived when the initiative is archived and an error
// wrapping domain.ErrInvalid when a set title is blank or a parent card or
// sprint is malformed. A patch that changes nothing records no event.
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
		before := i
		if p.Title != nil {
			if err := domain.RequireText("title", *p.Title); err != nil {
				return err
			}
			i.Title = strings.TrimSpace(*p.Title)
		}
		if p.Brief != nil {
			i.Brief = strings.TrimSpace(*p.Brief)
		}
		if p.ParentCard != nil {
			if i.ParentCard, err = cleanParentCard(*p.ParentCard); err != nil {
				return err
			}
		}
		if p.Sprint != nil {
			if i.Sprint, err = cleanSprint(*p.Sprint); err != nil {
				return err
			}
		}
		if i == before {
			view = initiativeView(i)
			return nil
		}
		if err := tx.store.UpdateInitiative(ctx, &i); err != nil {
			return err
		}
		if !i.Implicit {
			if err := tx.chunk(ctx, initiativeItem(i)); err != nil {
				return err
			}
		}
		view = initiativeView(i)
		return tx.record(ctx, event.InitiativeUpdated, domain.KindInitiative, id, view, renamed(before.Title, i.Title))
	})
	return view, err
}
