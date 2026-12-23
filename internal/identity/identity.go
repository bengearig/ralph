// Package identity administers a server's principals, API keys, grants and
// projects, for the server's CLI and its API alike.
package identity

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/apikey"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// ErrLastAdmin refuses a change that would leave no usable admin: an enabled
// admin principal with a key that is neither revoked nor expired.
var ErrLastAdmin = errors.New("the change would leave no usable admin")

// The errors of this package quote no name, prefix or slug that was looked up:
// what was passed could be a key.

// Store is a store that also holds identities.
type Store interface {
	store.Store
	store.IdentityStore
}

// Options configures an Admin.
type Options struct {
	Store Store
	// Log receives a line for each change. Nil discards them.
	Log *slog.Logger
	// Now is the clock that expiry is judged by. Nil means time.Now.
	Now func() time.Time
	// Random is what keys are read from. Nil means crypto/rand.
	Random io.Reader
	// Caller is who makes the changes, nil for the server CLI.
	Caller *domain.Principal
	// KeepAdmin applies the last-admin rule: a change that would leave no
	// usable admin fails with ErrLastAdmin.
	KeepAdmin bool
}

// Admin carries out administration on behalf of one caller. It does not check
// that the caller may.
type Admin struct {
	store     Store
	log       *slog.Logger
	now       func() time.Time
	random    io.Reader
	caller    *domain.Principal
	keepAdmin bool
}

// New returns an Admin over opts.Store.
func New(opts Options) *Admin {
	a := &Admin{
		store: opts.Store, log: opts.Log, now: opts.Now, random: opts.Random,
		caller: opts.Caller, keepAdmin: opts.KeepAdmin,
	}
	if a.log == nil {
		a.log = slog.New(slog.DiscardHandler)
	}
	if a.now == nil {
		a.now = time.Now
	}
	if a.random == nil {
		a.random = rand.Reader
	}
	return a
}

// The states of a key.
const (
	KeyActive  = "active"
	KeyRevoked = "revoked"
	KeyExpired = "expired"
	// KeyDisabled is a key that would be usable if its principal were enabled.
	KeyDisabled = "disabled"
)

// Principal is a principal as callers see it.
type Principal struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Admin      bool   `json:"admin"`
	CreatedAt  string `json:"created_at"`
	DisabledAt string `json:"disabled_at,omitempty"`
}

// Key is an API key as callers see it. It holds neither the key nor its hash.
type Key struct {
	Prefix     string `json:"prefix"`
	Name       string `json:"name"`
	Principal  string `json:"principal"`
	State      string `json:"state"`
	CreatedAt  string `json:"created_at"`
	CreatedBy  string `json:"created_by,omitempty"`
	ExpiresAt  string `json:"expires_at,omitempty"`
	LastUsedAt string `json:"last_used_at,omitempty"`
	RevokedAt  string `json:"revoked_at,omitempty"`
	RevokedBy  string `json:"revoked_by,omitempty"`
}

// NewKey is a key at its creation, the only time the key itself is known.
type NewKey struct {
	Key
	Secret string `json:"key"`
}

// Grant is a grant as callers see it.
type Grant struct {
	Principal string `json:"principal"`
	Project   string `json:"project"`
	Role      string `json:"role"`
	CreatedAt string `json:"created_at"`
	CreatedBy string `json:"created_by,omitempty"`
}

// CreatePrincipal adds an enabled principal.
func (a *Admin) CreatePrincipal(ctx context.Context, name string, admin bool) (Principal, error) {
	p := domain.Principal{Name: name, Kind: domain.PrincipalAPIKey, Admin: admin}
	if err := a.store.CreatePrincipal(ctx, &p); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return Principal{}, fmt.Errorf("a principal with that name already exists: %w", store.ErrConflict)
		}
		return Principal{}, err
	}
	a.logChange(ctx, "principal created", "principal", p.Name, "admin", p.Admin)
	return principalView(p), nil
}

// ListPrincipals returns every principal in creation order.
func (a *Admin) ListPrincipals(ctx context.Context) ([]Principal, error) {
	ps, err := a.store.ListPrincipals(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Principal, len(ps))
	for i, p := range ps {
		out[i] = principalView(p)
	}
	return out, nil
}

// GetPrincipal returns the principal with the name.
func (a *Admin) GetPrincipal(ctx context.Context, name string) (Principal, error) {
	p, err := findPrincipal(ctx, a.store, name)
	if err != nil {
		return Principal{}, err
	}
	return principalView(p), nil
}

// SetAdmin gives or takes the server-admin right.
func (a *Admin) SetAdmin(ctx context.Context, name string, admin bool) (Principal, error) {
	return a.UpdatePrincipal(ctx, name, &admin, nil)
}

// UpdatePrincipal gives or takes the server-admin right, or with a nil admin
// changes nothing. A non-nil check sees the principal as it is, in the
// transaction that changes it, and its error stops the change.
func (a *Admin) UpdatePrincipal(ctx context.Context, name string, admin *bool,
	check func(Principal) error,
) (Principal, error) {
	p, changed, err := a.changePrincipal(ctx, name, func(tx Store, p domain.Principal) (bool, error) {
		if check != nil {
			if err := check(principalView(p)); err != nil {
				return false, err
			}
		}
		if admin == nil || p.Admin == *admin {
			return false, nil
		}
		return true, tx.SetPrincipalAdmin(ctx, p.ID, *admin)
	})
	if err != nil {
		return Principal{}, err
	}
	if changed {
		a.logChange(ctx, "principal admin right changed", "principal", p.Name, "admin", p.Admin)
	}
	return principalView(p), nil
}

// SetDisabled disables or enables a principal. Disabling a disabled principal
// keeps the time it was first disabled.
func (a *Admin) SetDisabled(ctx context.Context, name string, disabled bool) (Principal, error) {
	p, changed, err := a.changePrincipal(ctx, name, func(tx Store, p domain.Principal) (bool, error) {
		if (p.DisabledAt != nil) == disabled {
			return false, nil
		}
		var at *time.Time
		if disabled {
			now := a.now().UTC()
			at = &now
		}
		return true, tx.SetPrincipalDisabled(ctx, p.ID, at)
	})
	if err != nil {
		return Principal{}, err
	}
	if changed {
		msg := "principal enabled"
		if disabled {
			msg = "principal disabled"
		}
		a.logChange(ctx, msg, "principal", p.Name)
	}
	return principalView(p), nil
}

// changePrincipal runs change on the named principal in one transaction and
// returns the principal as it then is.
func (a *Admin) changePrincipal(ctx context.Context, name string,
	change func(Store, domain.Principal) (bool, error),
) (p domain.Principal, changed bool, err error) {
	err = a.inTx(ctx, func(tx Store) error {
		found, err := findPrincipal(ctx, tx, name)
		if err != nil {
			return err
		}
		if err := a.keepingAdmin(ctx, tx, a.now(), func() (err error) {
			changed, err = change(tx, found)
			return err
		}); err != nil {
			return err
		}
		p, err = tx.GetPrincipal(ctx, found.ID)
		return err
	})
	return p, changed, err
}

// keepingAdmin runs change in the transaction tx. Under the last-admin rule it
// fails when the change takes away the last usable admin, so that tx is rolled
// back.
func (a *Admin) keepingAdmin(ctx context.Context, tx Store, now time.Time, change func() error) error {
	if !a.keepAdmin {
		return change()
	}
	before, err := tx.CountUsableAdmins(ctx, now)
	if err != nil {
		return err
	}
	if err := change(); err != nil {
		return err
	}
	after, err := tx.CountUsableAdmins(ctx, now)
	if err != nil {
		return err
	}
	if before > 0 && after == 0 {
		return ErrLastAdmin
	}
	return nil
}

// CreateKey issues a key to the principal. expires is as apikey.ParseExpiry
// takes it, or empty for a key that does not expire.
func (a *Admin) CreateKey(ctx context.Context, principal, name, expires string) (NewKey, error) {
	var lasts time.Duration
	if expires != "" {
		var err error
		if lasts, err = apikey.ParseExpiry(expires); err != nil {
			return NewKey{}, err
		}
	}
	secret, prefix, hash, err := apikey.Generate(a.random)
	if err != nil {
		return NewKey{}, err
	}
	now := a.now().UTC()
	k := domain.APIKey{Name: name, Prefix: prefix, Hash: hash, CreatedBy: a.callerID()}
	if lasts > 0 {
		at := now.Add(lasts)
		k.ExpiresAt = &at
	}
	var view Key
	err = a.inTx(ctx, func(tx Store) error {
		p, err := findPrincipal(ctx, tx, principal)
		if err != nil {
			return err
		}
		k.PrincipalID = p.ID
		if err := tx.CreateAPIKey(ctx, &k); err != nil {
			return err
		}
		view, err = oneKeyView(ctx, tx, k, now)
		return err
	})
	if err != nil {
		return NewKey{}, err
	}
	a.logChange(ctx, "API key created", "principal", view.Principal, "key_prefix", view.Prefix, "expires", view.ExpiresAt)
	return NewKey{Key: view, Secret: secret}, nil
}

// ListKeys returns the principal's keys, or every key when principal is empty,
// in creation order.
func (a *Admin) ListKeys(ctx context.Context, principal string) ([]Key, error) {
	var id int64
	if principal != "" {
		p, err := findPrincipal(ctx, a.store, principal)
		if err != nil {
			return nil, err
		}
		id = p.ID
	}
	// Keys first: the principals they belong to are then all there to be read.
	keys, err := a.store.ListAPIKeys(ctx, id)
	if err != nil {
		return nil, err
	}
	ps, err := principalsByID(ctx, a.store)
	if err != nil {
		return nil, err
	}
	now := a.now()
	out := make([]Key, len(keys))
	for i, k := range keys {
		out[i] = keyView(k, ps, now)
	}
	return out, nil
}

// GetKey returns the key with the prefix.
func (a *Admin) GetKey(ctx context.Context, prefix string) (Key, error) {
	k, err := findKey(ctx, a.store, prefix)
	if err != nil {
		return Key{}, err
	}
	return oneKeyView(ctx, a.store, k, a.now())
}

// RevokeKey revokes the key with the prefix. A revoked key stays as it is.
func (a *Admin) RevokeKey(ctx context.Context, prefix string) (Key, error) {
	now := a.now().UTC()
	var view Key
	var changed bool
	err := a.inTx(ctx, func(tx Store) error {
		k, err := findKey(ctx, tx, prefix)
		if err != nil {
			return err
		}
		if changed = k.RevokedAt == nil; changed {
			if err := a.keepingAdmin(ctx, tx, now, func() error {
				return tx.RevokeAPIKey(ctx, k.ID, now, a.callerID())
			}); err != nil {
				return err
			}
			if k, err = findKey(ctx, tx, prefix); err != nil {
				return err
			}
		}
		view, err = oneKeyView(ctx, tx, k, now)
		return err
	})
	if err != nil {
		return Key{}, err
	}
	if changed {
		a.logChange(ctx, "API key revoked", "principal", view.Principal, "key_prefix", view.Prefix)
	}
	return view, nil
}

// SetGrant gives the principal the role on the project, replacing any it has.
func (a *Admin) SetGrant(ctx context.Context, principal, slug string, role domain.Role) (Grant, error) {
	if err := (domain.Grant{Role: role}).Validate(); err != nil {
		return Grant{}, err
	}
	var view Grant
	var changed bool
	err := a.inTx(ctx, func(tx Store) error {
		p, project, err := findGrantParties(ctx, tx, principal, slug)
		if err != nil {
			return err
		}
		old, err := tx.GetGrant(ctx, p.ID, project.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		changed = errors.Is(err, store.ErrNotFound) || old.Role != role
		g := domain.Grant{PrincipalID: p.ID, ProjectID: project.ID, Role: role, CreatedBy: a.callerID()}
		if err := tx.SetGrant(ctx, &g); err != nil {
			return err
		}
		ps, err := principalsByID(ctx, tx)
		if err != nil {
			return err
		}
		view = grantView(g, ps, project.Slug)
		return nil
	})
	if err != nil {
		return Grant{}, err
	}
	if changed {
		a.logChange(ctx, "grant set", "principal", view.Principal, "project", view.Project, "role", view.Role)
	}
	return view, nil
}

// GetGrant returns the principal's grant on the project.
func (a *Admin) GetGrant(ctx context.Context, principal, slug string) (Grant, error) {
	p, project, err := findGrantParties(ctx, a.store, principal, slug)
	if err != nil {
		return Grant{}, err
	}
	g, err := a.store.GetGrant(ctx, p.ID, project.ID)
	if err != nil {
		return Grant{}, noGrant(err)
	}
	ps, err := principalsByID(ctx, a.store)
	if err != nil {
		return Grant{}, err
	}
	return grantView(g, ps, project.Slug), nil
}

// RemoveGrant removes the principal's grant on the project.
func (a *Admin) RemoveGrant(ctx context.Context, principal, slug string) error {
	var name, project string
	err := a.inTx(ctx, func(tx Store) error {
		p, pr, err := findGrantParties(ctx, tx, principal, slug)
		if err != nil {
			return err
		}
		name, project = p.Name, pr.Slug
		return noGrant(tx.DeleteGrant(ctx, p.ID, pr.ID))
	})
	if err != nil {
		return err
	}
	a.logChange(ctx, "grant removed", "principal", name, "project", project)
	return nil
}

// ListGrants returns the grants of the principal and on the project, ordered by
// principal, then project. An empty name or slug means any.
func (a *Admin) ListGrants(ctx context.Context, principal, slug string) ([]Grant, error) {
	var f store.GrantFilter
	if principal != "" {
		p, err := findPrincipal(ctx, a.store, principal)
		if err != nil {
			return nil, err
		}
		f.PrincipalID = p.ID
	}
	if slug != "" {
		p, err := findProject(ctx, a.store, slug)
		if err != nil {
			return nil, err
		}
		f.ProjectID = p.ID
	}
	grants, err := a.store.ListGrants(ctx, f)
	if err != nil {
		return nil, err
	}
	ps, err := principalsByID(ctx, a.store)
	if err != nil {
		return nil, err
	}
	projects, err := a.store.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	slugs := make(map[int64]string, len(projects))
	for _, p := range projects {
		slugs[p.ID] = p.Slug
	}
	out := make([]Grant, 0, len(grants))
	for _, g := range grants {
		// A project deleted since the grants were read has no slug.
		if slug, ok := slugs[g.ProjectID]; ok {
			out = append(out, grantView(g, ps, slug))
		}
	}
	return out, nil
}

// CreateProject adds a project with no repository. An empty slug is derived from
// the name. A slug in use is a conflict.
func (a *Admin) CreateProject(ctx context.Context, name, slug string) (service.ProjectView, error) {
	name = strings.TrimSpace(name)
	if err := domain.RequireText("Name", name); err != nil {
		return service.ProjectView{}, err
	}
	if slug == "" {
		if slug = domain.Slugify(name); slug == "" {
			return service.ProjectView{}, fmt.Errorf("%w: no slug can be derived from the name; give one", domain.ErrInvalid)
		}
	}
	p := domain.Project{Slug: slug, Name: name}
	if err := a.store.CreateProject(ctx, &p); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return service.ProjectView{}, fmt.Errorf("the slug %q is taken: %w", slug, store.ErrConflict)
		}
		return service.ProjectView{}, err
	}
	a.logChange(ctx, "project created", "project", p.Slug)
	return service.NewProjectView(p, nil), nil
}

// FindProject returns the project with the slug.
func (a *Admin) FindProject(ctx context.Context, slug string) (domain.Project, error) {
	return findProject(ctx, a.store, slug)
}

// GetProject returns the view of the project with the slug.
func (a *Admin) GetProject(ctx context.Context, slug string) (service.ProjectView, error) {
	_, view, err := readProject(ctx, a.store, slug)
	return view, err
}

// RenameProject changes the project's name, or with a nil name changes nothing.
// The slug stays. A non-nil check sees the project as it is, in the transaction
// that changes it, and its error stops the change.
func (a *Admin) RenameProject(ctx context.Context, slug string, name *string,
	check func(service.ProjectView) error,
) (service.ProjectView, error) {
	var renamed string
	if name != nil {
		renamed = strings.TrimSpace(*name)
		if err := domain.RequireText("Name", renamed); err != nil {
			return service.ProjectView{}, err
		}
	}
	var view service.ProjectView
	var changed bool
	err := a.inTx(ctx, func(tx Store) error {
		p, current, err := readProject(ctx, tx, slug)
		if err != nil {
			return err
		}
		if err := service.ProjectWritable(p); err != nil {
			return err
		}
		if check != nil {
			if err := check(current); err != nil {
				return err
			}
		}
		view = current
		if name == nil || p.Name == renamed {
			return nil
		}
		p.Name = renamed
		if err := tx.UpdateProject(ctx, &p); err != nil {
			return err
		}
		view.Name, changed = p.Name, true
		return nil
	})
	if err != nil {
		return service.ProjectView{}, err
	}
	if changed {
		a.logChange(ctx, "project renamed", "project", view.Slug)
	}
	return view, nil
}

// ArchiveProject makes the project's plan read-only. An archived project keeps
// the time it was first archived.
func (a *Admin) ArchiveProject(ctx context.Context, slug string) (service.ProjectView, error) {
	return a.setArchived(ctx, slug, true)
}

// UnarchiveProject makes an archived project writable again. An active project
// stays as it is.
func (a *Admin) UnarchiveProject(ctx context.Context, slug string) (service.ProjectView, error) {
	return a.setArchived(ctx, slug, false)
}

func (a *Admin) setArchived(ctx context.Context, slug string, archived bool) (service.ProjectView, error) {
	var view service.ProjectView
	var changed bool
	err := a.inTx(ctx, func(tx Store) error {
		p, err := findProject(ctx, tx, slug)
		if err != nil {
			return err
		}
		if changed = p.ArchivedAt.IsZero() == archived; changed {
			var at time.Time
			if archived {
				at = a.now().UTC()
			}
			if err := tx.SetProjectArchived(ctx, p.ID, at); err != nil {
				return err
			}
		}
		_, view, err = readProject(ctx, tx, slug)
		return err
	})
	if err != nil {
		return service.ProjectView{}, err
	}
	if changed {
		msg := "project unarchived"
		if archived {
			msg = "project archived"
		}
		a.logChange(ctx, msg, "project", view.Slug)
	}
	return view, nil
}

// errDryRun rolls back the transaction of a dry run.
var errDryRun = errors.New("dry run")

// DeleteProject removes an archived project and everything in it, for good.
// confirm must repeat the slug. With dryRun it applies the same checks and
// returns the same view, and removes nothing. A non-nil check sees the project
// as it is, in the transaction that deletes it, and its error stops the delete.
// It returns an error wrapping domain.ErrInvalid for a wrong confirm and
// store.ErrConflict for an active project.
func (a *Admin) DeleteProject(ctx context.Context, slug, confirm string, dryRun bool,
	check func(service.ProjectView) error,
) (service.DeleteView, error) {
	if confirm != slug {
		return service.DeleteView{}, fmt.Errorf("%w: confirm the delete by repeating the project's slug", domain.ErrInvalid)
	}
	var view service.DeleteView
	err := a.inTx(ctx, func(tx Store) error {
		p, current, err := readProject(ctx, tx, slug)
		if err != nil {
			return err
		}
		if p.ArchivedAt.IsZero() {
			return fmt.Errorf("only an archived project can be deleted; archive it first: %w", store.ErrConflict)
		}
		if check != nil {
			if err := check(current); err != nil {
				return err
			}
		}
		c, err := tx.DeleteProject(ctx, p.ID)
		if err != nil {
			return err
		}
		view = projectDeleteView(p.ID, c)
		if dryRun {
			return errDryRun
		}
		return nil
	})
	if err != nil && !errors.Is(err, errDryRun) {
		return service.DeleteView{}, err
	}
	if !dryRun {
		a.logChange(ctx, "project deleted", "project", slug)
	}
	return view, nil
}

func projectDeleteView(id int64, c store.ProjectContents) service.DeleteView {
	deleted := map[string]int{
		"repositories": c.Repositories, "initiatives": c.Initiatives, "milestones": c.Milestones, "tasks": c.Tasks,
		"notes": c.Notes, "documents": c.Documents, "imports": c.Imports, "sources": c.Sources, "cards": c.Cards,
		"card_jobs": c.CardJobs,
		"events":    c.Events, "webhooks": c.Webhooks, "grants": c.Grants,
	}
	maps.DeleteFunc(deleted, func(_ string, n int) bool { return n == 0 })
	return service.DeleteView{
		ID: domain.FormatID(domain.KindProject, id), Kind: string(domain.KindProject), Deleted: deleted,
	}
}

// ListProjects returns every project in creation order.
func (a *Admin) ListProjects(ctx context.Context) ([]service.ProjectView, error) {
	projects, err := a.store.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]service.ProjectView, len(projects))
	for i, p := range projects {
		if out[i], err = projectView(ctx, a.store, p); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (a *Admin) inTx(ctx context.Context, fn func(Store) error) error {
	return a.store.InTx(ctx, func(tx store.Store) error {
		s, ok := tx.(Store)
		if !ok {
			return errors.New("the store's transaction holds no identities")
		}
		return fn(s)
	})
}

func (a *Admin) callerID() *int64 {
	if a.caller == nil {
		return nil
	}
	id := a.caller.ID
	return &id
}

func (a *Admin) logChange(ctx context.Context, msg string, args ...any) {
	by := "server CLI"
	if a.caller != nil {
		by = a.caller.Name
	}
	a.log.InfoContext(ctx, msg, append(args, "by", by)...)
}

func findPrincipal(ctx context.Context, st Store, name string) (domain.Principal, error) {
	p, err := st.GetPrincipalByName(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return domain.Principal{}, fmt.Errorf("no principal has that name: %w", store.ErrNotFound)
	}
	return p, err
}

func findProject(ctx context.Context, st Store, slug string) (domain.Project, error) {
	p, err := st.GetProjectBySlug(ctx, slug)
	if errors.Is(err, store.ErrNotFound) {
		return domain.Project{}, fmt.Errorf("no project has that slug: %w", store.ErrNotFound)
	}
	return p, err
}

func readProject(ctx context.Context, st Store, slug string) (domain.Project, service.ProjectView, error) {
	p, err := findProject(ctx, st, slug)
	if err != nil {
		return domain.Project{}, service.ProjectView{}, err
	}
	view, err := projectView(ctx, st, p)
	return p, view, err
}

func projectView(ctx context.Context, st Store, p domain.Project) (service.ProjectView, error) {
	repos, err := st.ListRepositories(ctx, p.ID)
	if err != nil {
		return service.ProjectView{}, err
	}
	return service.NewProjectView(p, repos), nil
}

func findKey(ctx context.Context, st Store, prefix string) (domain.APIKey, error) {
	k, err := st.GetAPIKeyByPrefix(ctx, prefix)
	if errors.Is(err, store.ErrNotFound) {
		return domain.APIKey{}, fmt.Errorf("no key has that prefix: %w", store.ErrNotFound)
	}
	return k, err
}

func findGrantParties(ctx context.Context, st Store, principal, slug string) (domain.Principal, domain.Project, error) {
	p, err := findPrincipal(ctx, st, principal)
	if err != nil {
		return domain.Principal{}, domain.Project{}, err
	}
	project, err := findProject(ctx, st, slug)
	return p, project, err
}

// noGrant words a missing grant and returns any other error as it is.
func noGrant(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("the principal has no grant on the project: %w", store.ErrNotFound)
	}
	return err
}

func principalsByID(ctx context.Context, st Store) (map[int64]domain.Principal, error) {
	ps, err := st.ListPrincipals(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]domain.Principal, len(ps))
	for _, p := range ps {
		out[p.ID] = p
	}
	return out, nil
}

func oneKeyView(ctx context.Context, st Store, k domain.APIKey, now time.Time) (Key, error) {
	ps, err := principalsByID(ctx, st)
	if err != nil {
		return Key{}, err
	}
	return keyView(k, ps, now), nil
}

func principalView(p domain.Principal) Principal {
	return Principal{
		Name: p.Name, Kind: string(p.Kind), Admin: p.Admin,
		CreatedAt: timestamp(&p.CreatedAt), DisabledAt: timestamp(p.DisabledAt),
	}
}

func keyView(k domain.APIKey, ps map[int64]domain.Principal, now time.Time) Key {
	owner := ps[k.PrincipalID]
	state := KeyActive
	switch {
	case k.RevokedAt != nil:
		state = KeyRevoked
	case !k.Usable(now):
		state = KeyExpired
	case owner.DisabledAt != nil:
		state = KeyDisabled
	}
	return Key{
		Prefix: k.Prefix, Name: k.Name, Principal: owner.Name, State: state,
		CreatedAt: timestamp(&k.CreatedAt), CreatedBy: nameOf(ps, k.CreatedBy),
		ExpiresAt: timestamp(k.ExpiresAt), LastUsedAt: timestamp(k.LastUsedAt),
		RevokedAt: timestamp(k.RevokedAt), RevokedBy: nameOf(ps, k.RevokedBy),
	}
}

func grantView(g domain.Grant, ps map[int64]domain.Principal, slug string) Grant {
	return Grant{
		Principal: ps[g.PrincipalID].Name, Project: slug, Role: string(g.Role),
		CreatedAt: timestamp(&g.CreatedAt), CreatedBy: nameOf(ps, g.CreatedBy),
	}
}

// nameOf is empty for nil, which stands for the server CLI.
func nameOf(ps map[int64]domain.Principal, id *int64) string {
	if id == nil {
		return ""
	}
	return ps[*id].Name
}

func timestamp(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
