package cli

import (
	"context"
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

// work resolves the --milestone and --task flag values, exactly one of which
// must be set. For a one-off it returns an app whose application sees implicit
// rows; otherwise the app itself.
func (a *app) work(ctx context.Context, milestone, task string) (service.Work, *app, error) {
	switch {
	case milestone != "" && task != "":
		return service.Work{}, nil, fmt.Errorf("%w: --milestone and --task cannot be used together", domain.ErrInvalid)
	case milestone == "" && task == "":
		return service.Work{}, nil, fmt.Errorf("%w: one of --milestone or --task is required", domain.ErrInvalid)
	case milestone != "":
		return a.workArg(ctx, milestone)
	}
	return a.workArg(ctx, task)
}

// workArg resolves one positional argument, a milestone or task ID.
func (a *app) workArg(ctx context.Context, id string) (service.Work, *app, error) {
	w, err := a.application.ResolveWork(ctx, id)
	if err != nil {
		return service.Work{}, nil, err
	}
	if !w.OneOff {
		return w, a, nil
	}
	c := *a
	c.svc = a.localService().WithImplicit()
	c.application = c.svc
	return w, &c, nil
}
