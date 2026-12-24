package remote

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

// ClaimMilestone claims a milestone for the holder.
func (c *Client) ClaimMilestone(ctx context.Context, milestoneID int64, in service.ClaimInput) (service.ClaimView, error) {
	return put[service.ClaimView](ctx, c, workMilestone(milestoneID, "/claim"), struct {
		Holder string `json:"holder"`
		Host   string `json:"host"`
	}{in.Holder, in.Host})
}

func (c *Client) releaseClaim(ctx context.Context, milestoneID int64, q url.Values) (*service.ClaimView, error) {
	out, err := fetch[struct {
		Released *service.ClaimView `json:"released"`
	}](ctx, c, request{method: http.MethodDelete, path: workMilestone(milestoneID, "/claim"), query: q})
	return out.Released, err
}

// ReleaseClaim releases the holder's claim and returns it, or nil when the
// milestone has none.
func (c *Client) ReleaseClaim(ctx context.Context, milestoneID int64, holder string) (*service.ClaimView, error) {
	if strings.TrimSpace(holder) == "" {
		return nil, newError("invalid input: a release names its holder", domain.ErrInvalid)
	}
	return c.releaseClaim(ctx, milestoneID, url.Values{"holder": {holder}})
}

// ForceReleaseClaim releases a milestone's claim, whoever holds it.
func (c *Client) ForceReleaseClaim(ctx context.Context, milestoneID int64) (*service.ClaimView, error) {
	return c.releaseClaim(ctx, milestoneID, url.Values{"force": {strconv.FormatBool(true)}})
}

// ListClaims returns the project's claims.
func (c *Client) ListClaims(ctx context.Context) ([]service.ClaimView, error) {
	return listAll[service.ClaimView](ctx, c, "/claims", nil)
}

// Claims is the claims of one holder, which keep a second run off the work.
type Claims struct {
	client *Client
	holder service.ClaimInput
}

// Claims returns the claims of the holder on its host.
func (c *Client) Claims(holder, host string) *Claims {
	return &Claims{client: c, holder: service.ClaimInput{Holder: holder, Host: host}}
}

// ClaimWork claims the work's milestone. The release ends the claim even when
// its context was cancelled, bounded by the client's timeout.
func (cl *Claims) ClaimWork(ctx context.Context, work service.Work) (func(context.Context) error, error) {
	if _, err := cl.client.ClaimMilestone(ctx, work.MilestoneID, cl.holder); err != nil {
		return nil, err
	}
	return func(ctx context.Context) error {
		_, err := cl.client.ReleaseClaim(context.WithoutCancel(ctx), work.MilestoneID, cl.holder.Holder)
		return err
	}, nil
}
