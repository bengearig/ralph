package remote

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/version"
)

// AdminOptions configures an Admin. The fields it shares with Options mean the
// same.
type AdminOptions struct {
	URL        string
	Key        string
	Version    version.Info
	Timeout    time.Duration
	HTTPClient *http.Client
	// URLName is the setting or flag that gave URL, and KeyEnv the variable that
	// held Key, for errors to name.
	URLName string
	KeyEnv  string
}

// Admin administers a server's projects, principals, keys and grants, which
// needs the key of a server administrator.
type Admin struct{ c *Client }

// NewAdmin returns the administration of a server, failing as New does.
func NewAdmin(o AdminOptions) (*Admin, error) {
	c, err := newTransport(Options{
		URL: o.URL, Key: o.Key, Version: o.Version, Timeout: o.Timeout, HTTPClient: o.HTTPClient,
	})
	if err != nil {
		return nil, err
	}
	c.root = "/v1"
	c.words = wording{
		url:       o.URLName,
		key:       "the environment variable " + o.KeyEnv,
		forbidden: "set " + o.KeyEnv + " to an API key of a server administrator",
	}
	return &Admin{c: c}, nil
}

// pathSegment escapes s as one segment of a path. No name, slug or prefix is a
// dot segment or empty, so those are answered as missing, without a request.
func pathSegment(s, missing string) (string, error) {
	if !isSegment(s) {
		return "", newError(missing+": "+store.ErrNotFound.Error(), store.ErrNotFound)
	}
	return url.PathEscape(s), nil
}

func projectSegment(slug string) (string, error) {
	return pathSegment(slug, "no project has that slug")
}

func principalSegment(name string) (string, error) {
	return pathSegment(name, "no principal has that name")
}

// CreateProject adds a project; an empty slug is derived from the name.
func (a *Admin) CreateProject(ctx context.Context, name, slug string) (service.ProjectView, error) {
	return post[service.ProjectView](ctx, a.c, "/projects", struct {
		Name string `json:"name"`
		Slug string `json:"slug,omitempty"`
	}{name, slug})
}

// ListProjects returns every project.
func (a *Admin) ListProjects(ctx context.Context) ([]service.ProjectView, error) {
	return listAll[service.ProjectView](ctx, a.c, "/projects", nil)
}

// RenameProject changes a project's name.
func (a *Admin) RenameProject(ctx context.Context, slug, name string) (service.ProjectView, error) {
	s, err := projectSegment(slug)
	if err != nil {
		return service.ProjectView{}, err
	}
	return patch[service.ProjectView](ctx, a.c, "/projects/"+s, struct {
		Name string `json:"name"`
	}{name})
}

// ArchiveProject makes a project's plan read-only.
func (a *Admin) ArchiveProject(ctx context.Context, slug string) (service.ProjectView, error) {
	return a.projectAction(ctx, slug, "/archive")
}

// UnarchiveProject makes an archived project writable again.
func (a *Admin) UnarchiveProject(ctx context.Context, slug string) (service.ProjectView, error) {
	return a.projectAction(ctx, slug, "/unarchive")
}

func (a *Admin) projectAction(ctx context.Context, slug, action string) (service.ProjectView, error) {
	s, err := projectSegment(slug)
	if err != nil {
		return service.ProjectView{}, err
	}
	return post[service.ProjectView](ctx, a.c, "/projects/"+s+action, nil)
}

// DeleteProject removes an archived project for good, or with dryRun says what
// that would remove. confirm must repeat the slug.
func (a *Admin) DeleteProject(ctx context.Context, slug, confirm string, dryRun bool) (service.DeleteView, error) {
	s, err := projectSegment(slug)
	if err != nil {
		return service.DeleteView{}, err
	}
	q := url.Values{"confirm": {confirm}}
	if dryRun {
		q.Set("dry_run", "true")
	}
	return fetch[service.DeleteView](ctx, a.c, request{method: http.MethodDelete, path: "/projects/" + s, query: q})
}

// CreatePrincipal adds a principal.
func (a *Admin) CreatePrincipal(ctx context.Context, name string, admin bool) (identity.Principal, error) {
	return post[identity.Principal](ctx, a.c, "/principals", struct {
		Name  string `json:"name"`
		Admin bool   `json:"admin"`
	}{name, admin})
}

// ListPrincipals returns every principal.
func (a *Admin) ListPrincipals(ctx context.Context) ([]identity.Principal, error) {
	return listAll[identity.Principal](ctx, a.c, "/principals", nil)
}

// SetDisabled disables or enables a principal.
func (a *Admin) SetDisabled(ctx context.Context, name string, disabled bool) (identity.Principal, error) {
	s, err := principalSegment(name)
	if err != nil {
		return identity.Principal{}, err
	}
	action := "/enable"
	if disabled {
		action = "/disable"
	}
	return post[identity.Principal](ctx, a.c, "/principals/"+s+action, nil)
}

// SetAdmin gives or takes the server-admin right.
func (a *Admin) SetAdmin(ctx context.Context, name string, admin bool) (identity.Principal, error) {
	s, err := principalSegment(name)
	if err != nil {
		return identity.Principal{}, err
	}
	return patch[identity.Principal](ctx, a.c, "/principals/"+s, struct {
		Admin bool `json:"admin"`
	}{admin})
}

// CreateKey issues a key to a principal. An empty expires means it does not
// expire.
func (a *Admin) CreateKey(ctx context.Context, principal, name, expires string) (identity.NewKey, error) {
	s, err := principalSegment(principal)
	if err != nil {
		return identity.NewKey{}, err
	}
	return post[identity.NewKey](ctx, a.c, "/principals/"+s+"/keys", struct {
		Name    string `json:"name"`
		Expires string `json:"expires,omitempty"`
	}{name, expires})
}

// ListKeys returns the principal's keys, or every key when principal is empty.
func (a *Admin) ListKeys(ctx context.Context, principal string) ([]identity.Key, error) {
	path := "/keys"
	if principal != "" {
		s, err := principalSegment(principal)
		if err != nil {
			return nil, err
		}
		path = "/principals/" + s + "/keys"
	}
	return listAll[identity.Key](ctx, a.c, path, nil)
}

const noKeyWithPrefix = "no key has that prefix"

// GetKey returns the key with the prefix, found in the list of them all.
func (a *Admin) GetKey(ctx context.Context, prefix string) (identity.Key, error) {
	keys, err := a.ListKeys(ctx, "")
	if err != nil {
		return identity.Key{}, err
	}
	i := slices.IndexFunc(keys, func(k identity.Key) bool { return k.Prefix == prefix })
	if i < 0 {
		return identity.Key{}, newError(noKeyWithPrefix+": "+store.ErrNotFound.Error(), store.ErrNotFound)
	}
	return keys[i], nil
}

// RevokeKey revokes the key with the prefix.
func (a *Admin) RevokeKey(ctx context.Context, prefix string) (identity.Key, error) {
	s, err := pathSegment(prefix, noKeyWithPrefix)
	if err != nil {
		return identity.Key{}, err
	}
	return post[identity.Key](ctx, a.c, "/keys/"+s+"/revoke", nil)
}

func grantPath(principal, slug string) (string, error) {
	p, err := principalSegment(principal)
	if err != nil {
		return "", err
	}
	s, err := projectSegment(slug)
	if err != nil {
		return "", err
	}
	return "/grants/" + p + "/" + s, nil
}

// SetGrant gives the principal the role on the project.
func (a *Admin) SetGrant(ctx context.Context, principal, slug string, role domain.Role) (identity.Grant, error) {
	path, err := grantPath(principal, slug)
	if err != nil {
		return identity.Grant{}, err
	}
	return put[identity.Grant](ctx, a.c, path, struct {
		Role domain.Role `json:"role"`
	}{role})
}

// RemoveGrant removes the principal's grant on the project.
func (a *Admin) RemoveGrant(ctx context.Context, principal, slug string) error {
	path, err := grantPath(principal, slug)
	if err != nil {
		return err
	}
	return a.c.send(ctx, http.MethodDelete, path, nil, nil)
}

// GetGrant returns the principal's grant on the project.
func (a *Admin) GetGrant(ctx context.Context, principal, slug string) (identity.Grant, error) {
	// An empty one would not filter the list.
	if _, err := grantPath(principal, slug); err != nil {
		return identity.Grant{}, err
	}
	grants, err := a.ListGrants(ctx, principal, slug)
	if err != nil {
		return identity.Grant{}, err
	}
	if len(grants) == 0 {
		return identity.Grant{}, fmt.Errorf("the principal has no grant on the project: %w", store.ErrNotFound)
	}
	return grants[0], nil
}

// ListGrants returns the grants of the principal and on the project. An empty
// name or slug means any.
func (a *Admin) ListGrants(ctx context.Context, principal, slug string) ([]identity.Grant, error) {
	q := url.Values{}
	if principal != "" {
		q.Set("principal", principal)
	}
	if slug != "" {
		q.Set("project", slug)
	}
	return listAll[identity.Grant](ctx, a.c, "/grants", q)
}
