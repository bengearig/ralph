package remote

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"

	"github.com/bengearig/ralph/internal/planfile"
)

// PlanFiles returns the files of the plan, as PlanExport. A path that is not one
// of a plan file is refused, as the files are written under the plan directory.
func (c *Client) PlanFiles(ctx context.Context, taken map[string]bool) (planfile.Plan, error) {
	q := url.Values{}
	for _, id := range slices.Sorted(maps.Keys(taken)) {
		if taken[id] {
			q.Add("taken", id)
		}
	}
	out, err := fetch[struct {
		Files []struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		} `json:"files"`
	}](ctx, c, request{method: http.MethodGet, path: "/plan/files", query: q})
	if err != nil {
		return planfile.Plan{}, err
	}
	plan := planfile.Plan{Files: make([]planfile.File, 0, len(out.Files))}
	for _, f := range out.Files {
		kind, key, err := planfile.ParsePath(f.Path)
		if err != nil {
			return planfile.Plan{}, errors.New(c.redact(fmt.Sprintf("the server sent a file that is not of a plan: %v", err)))
		}
		plan.Files = append(plan.Files, planfile.File{Kind: kind, Key: key, Path: f.Path, Data: []byte(f.Content)})
	}
	return plan, nil
}
