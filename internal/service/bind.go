package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/pr"
	"github.com/bengearig/ralph/internal/store"
)

// ErrBindingNeedsWrite marks a bind that would change the bindings for a caller
// who may only read them.
var ErrBindingNeedsWrite = errors.New("binding this repository changes the project, which needs write access")

// BindInput is the input of BindRepository. BaseBranch is used only when a
// repository is added, and empty means main.
type BindInput struct {
	Name, RemoteURL, BaseBranch string
	MayChange                   bool
}

// BindChange says what BindRepository changed.
type BindChange int

const (
	BindUnchanged BindChange = iota
	// BindCompleted gave the repository of that name its remote URL.
	BindCompleted
	BindAdded
)

// BindRepository returns the repository of the project that the remote URL
// names, whatever its name. Without one, it gives the URL to the repository of
// that name that has none, or adds a repository. It returns an error wrapping
// domain.ErrInvalid for a blank name or a URL that cannot be bound,
// store.ErrConflict for a name bound to another URL and ErrBindingNeedsWrite
// when it would have to change something and may not. No error repeats the URL.
func (s *Service) BindRepository(ctx context.Context, in BindInput) (RepositoryView, BindChange, error) {
	if err := domain.RequireText("name", in.Name); err != nil {
		return RepositoryView{}, BindUnchanged, err
	}
	name, remote := strings.TrimSpace(in.Name), strings.TrimSpace(in.RemoteURL)
	if err := checkRemoteURL(remote); err != nil {
		return RepositoryView{}, BindUnchanged, err
	}
	// The parser's error is dropped, as it can quote part of the URL.
	if _, _, err := pr.ParseRemoteURL(remote); err != nil {
		return RepositoryView{}, BindUnchanged,
			fmt.Errorf("%w: the remote URL cannot be parsed; use http, https, ssh or user@host:path", domain.ErrInvalid)
	}
	var view RepositoryView
	change := BindUnchanged
	err := s.transaction(ctx, func(tx *Service) error {
		repos, err := tx.store.ListRepositories(ctx, tx.projectID)
		if err != nil {
			return err
		}
		if i := boundRepository(repos, name, remote); i >= 0 {
			view = repositoryView(repos[i])
			return nil
		}
		named := slices.IndexFunc(repos, func(r domain.Repository) bool { return r.Name == name })
		if named >= 0 && repos[named].RemoteURL != "" {
			return fmt.Errorf("%w: repository %q has another remote URL; choose another name", store.ErrConflict, name)
		}
		if !in.MayChange {
			return ErrBindingNeedsWrite
		}
		if named >= 0 {
			change = BindCompleted
			view, err = tx.UpdateRepository(ctx, repos[named].ID, RepositoryPatch{RemoteURL: &remote})
			return err
		}
		change = BindAdded
		view, err = tx.AddRepository(ctx, RepositoryInput{Name: name, RemoteURL: remote, BaseBranch: in.BaseBranch})
		return err
	})
	if err != nil {
		return RepositoryView{}, BindUnchanged, err
	}
	return view, change, nil
}

// boundRepository returns the index of the repository the remote URL names, or
// -1. Of several, the one of that name comes first, then the primary.
func boundRepository(repos []domain.Repository, name, remote string) int {
	found := -1
	for i, r := range repos {
		if !pr.SameRepository(r.RemoteURL, remote) {
			continue
		}
		if r.Name == name {
			return i
		}
		if found < 0 || r.Primary {
			found = i
		}
	}
	return found
}
