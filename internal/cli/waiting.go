package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/loop"
	"github.com/bengearig/ralph/internal/service"
)

type dependencyCheck func(ctx context.Context, svc application.Application, cfg *config.Config, projectDir string, dependent service.MilestoneView, id int64) (loop.DependencyFinding, error)

// waitingKey includes the dependent's initiative because the base a dependency
// is judged against depends on it.
type waitingKey struct{ dependency, initiative string }

// waitingChecker reports why milestones are waiting. It is informational:
// anything that prevents a check yields no findings. Each dependency is
// checked once per dependent initiative.
type waitingChecker struct {
	a     *app
	check dependencyCheck
	cache map[waitingKey]loop.DependencyFinding
	// repo is unset until the first check, then whether the project is in a git repository.
	repo *bool
}

func (a *app) newWaitingChecker() *waitingChecker {
	return &waitingChecker{a: a, check: loop.CheckDependency, cache: map[waitingKey]loop.DependencyFinding{}}
}

// findings returns a finding for every dependency of m, in DependsOn order,
// or nil when m has none, is DONE or CANCELLED, or the check cannot be made.
func (w *waitingChecker) findings(ctx context.Context, m service.MilestoneView) []loop.DependencyFinding {
	if len(m.DependsOn) == 0 || m.Status == domain.MilestoneDone || m.Status == domain.MilestoneCancelled {
		return nil
	}
	log := newLogger(w.a.rt.Err, w.a.cfg.Log)
	if w.repo == nil {
		_, err := git.Open(ctx, w.a.projectDir)
		ok := err == nil
		w.repo = &ok
		if err != nil {
			log.Debug("dependency check skipped", "milestone", m.ID, "error", err)
		}
	}
	if !*w.repo {
		return nil
	}
	out := make([]loop.DependencyFinding, 0, len(m.DependsOn))
	for _, ref := range m.DependsOn {
		key := waitingKey{ref, m.InitiativeID}
		if f, ok := w.cache[key]; ok {
			out = append(out, f)
			continue
		}
		id, err := domain.ParseID(domain.KindMilestone, ref)
		if err == nil {
			var f loop.DependencyFinding
			if f, err = w.check(ctx, w.a.application, w.a.cfg, w.a.projectDir, m, id); err == nil {
				w.cache[key] = f
				out = append(out, f)
				continue
			}
		}
		log.Debug("dependency check skipped", "milestone", m.ID, "dependency", ref, "error", err)
		return nil
	}
	return out
}

// dependsOnLine renders the dependencies with their state; without findings
// it is the plain list.
func dependsOnLine(deps []string, findings []loop.DependencyFinding) string {
	if len(findings) != len(deps) {
		return strings.Join(deps, ", ")
	}
	parts := make([]string, len(deps))
	for i, f := range findings {
		switch {
		case f.State == loop.DependencyCancelled:
			parts[i] = fmt.Sprintf("%s (cancelled)", deps[i])
		case f.Satisfied:
			parts[i] = fmt.Sprintf("%s (merged)", deps[i])
		default:
			parts[i] = fmt.Sprintf("%s (waiting: %s)", deps[i], f.Reason)
		}
	}
	return strings.Join(parts, ", ")
}

func findingIDs(fs []loop.DependencyFinding) []string {
	ids := make([]string, len(fs))
	for i, f := range fs {
		ids[i] = f.ID
	}
	return ids
}
