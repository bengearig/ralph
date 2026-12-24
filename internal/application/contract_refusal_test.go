package application_test

import (
	"errors"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/version"
)

// The refusals of a server have no local counterpart, but for the binding of a
// repository.
func TestContractRefusalsOfAServer(t *testing.T) {
	t.Parallel()

	w := newWorld(t, remoteAdapter, &recorder{})
	s := scenario{t: t, w: w}
	client := func(change func(*remote.Options)) *remote.Client {
		t.Helper()
		o := remote.Options{URL: w.server.URL, Project: w.alpha.Slug, Key: w.key, Version: build}
		change(&o)
		c, err := remote.New(o)
		s.ok(err)
		return c
	}
	get := func(c *remote.Client) error {
		_, err := c.GetProject(t.Context())
		return err
	}

	s.is(get(client(func(o *remote.Options) { o.Key = "ralph_wrong" })), remote.ErrUnauthenticated)
	s.is(get(client(func(o *remote.Options) { o.Version = version.Info{Version: "v9.9.9"} })), remote.ErrVersionMismatch)

	principal, err := w.st.GetPrincipalByName(t.Context(), "contract")
	s.ok(err)
	s.ok(w.st.SetGrant(t.Context(), &domain.Grant{PrincipalID: principal.ID, ProjectID: w.alpha.ID, Role: domain.RoleRead}))
	reader := client(func(*remote.Options) {})
	s.ok(get(reader))
	_, err = reader.CreateInitiative(t.Context(), service.InitiativeInput{Title: "x"})
	s.is(err, remote.ErrForbidden)
	s.check(!errors.Is(err, service.ErrBindingNeedsWrite), "a refused write is no binding: %v", err)

	bind := service.BindInput{Name: "web", RemoteURL: "https://git.example.test/a/web.git"}
	_, _, err = reader.BindRepository(t.Context(), bind)
	s.is(err, remote.ErrForbidden, service.ErrBindingNeedsWrite)
	_, _, err = w.service(w.alpha).BindRepository(t.Context(), bind)
	s.is(err, service.ErrBindingNeedsWrite)

	w.server.Close()
	s.is(get(reader), remote.ErrUnreachable)
}
