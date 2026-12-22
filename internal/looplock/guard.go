package looplock

import (
	"context"
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
)

// NewGuard returns the service's loop guard for the lock at path. It refuses an
// action that touches the milestone a running loop holds, whatever force says.
// An unparsable holder is assumed to touch everything.
func NewGuard(path string) func(ctx context.Context, action, target string, milestoneIDs []int64) error {
	return func(_ context.Context, action, target string, milestoneIDs []int64) error {
		h, held, err := Probe(path)
		if err != nil {
			return err
		}
		if !held {
			return nil
		}
		if h.Milestone == "" {
			return fmt.Errorf("%w: cannot %s %s while a loop%s holds the lock (holder unknown)",
				ErrLoopRunning, action, target, h.In())
		}
		for _, id := range milestoneIDs {
			if domain.FormatID(domain.KindMilestone, id) == h.Milestone {
				return fmt.Errorf("%w: cannot %s %s while the loop (pid %d)%s is working on %s",
					ErrLoopRunning, action, target, h.PID, h.In(), h.Milestone)
			}
		}
		return nil
	}
}
