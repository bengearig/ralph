package remote

import (
	"context"
	"net/http"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

func repositoryPath(id int64) string {
	return "/repositories/" + domain.FormatID(domain.KindRepository, id)
}

// GetProject returns the project with its repositories.
func (c *Client) GetProject(ctx context.Context) (service.ProjectView, error) {
	return getOne[service.ProjectView](ctx, c, "")
}

// AddRepository binds a repository; the key's principal must be an
// administrator.
func (c *Client) AddRepository(ctx context.Context, in service.RepositoryInput) (service.RepositoryView, error) {
	return post[service.RepositoryView](ctx, c, "/repositories", struct {
		Name       string `json:"name"`
		RemoteURL  string `json:"remote_url,omitempty"`
		BaseBranch string `json:"base_branch,omitempty"`
		Primary    bool   `json:"primary,omitempty"`
	}{in.Name, in.RemoteURL, in.BaseBranch, in.Primary})
}

// BindRepository finds or adds the repository of this clone, which needs write
// access only when it changes something. added says a repository was added. The
// server judges the access, so in.MayChange is not used.
func (c *Client) BindRepository(ctx context.Context, in service.BindInput) (view service.RepositoryView, added bool, err error) {
	status, err := c.do(ctx, request{method: http.MethodPost, path: "/repositories/bind", kind: bindRoute, body: struct {
		Name       string `json:"name"`
		RemoteURL  string `json:"remote_url"`
		BaseBranch string `json:"base_branch,omitempty"`
	}{in.Name, in.RemoteURL, in.BaseBranch}}, &view)
	if err != nil {
		return service.RepositoryView{}, false, err
	}
	return view, status == http.StatusCreated, nil
}

// UpdateRepository changes a repository.
func (c *Client) UpdateRepository(ctx context.Context, id int64, p service.RepositoryPatch) (service.RepositoryView, error) {
	return patch[service.RepositoryView](ctx, c, repositoryPath(id), struct {
		Name       *string `json:"name,omitempty"`
		RemoteURL  *string `json:"remote_url,omitempty"`
		BaseBranch *string `json:"base_branch,omitempty"`
	}{p.Name, p.RemoteURL, p.BaseBranch})
}

// SetPrimaryRepository makes a repository the primary.
func (c *Client) SetPrimaryRepository(ctx context.Context, id int64) (service.RepositoryView, error) {
	return post[service.RepositoryView](ctx, c, repositoryPath(id)+"/primary", nil)
}

// RemoveRepository removes a repository.
func (c *Client) RemoveRepository(ctx context.Context, id int64) error {
	return c.send(ctx, http.MethodDelete, repositoryPath(id), nil, nil)
}

// CheckProjectWritable refuses an archived project.
func (c *Client) CheckProjectWritable(ctx context.Context) error {
	return c.get(ctx, "/writable", nil, nil)
}
