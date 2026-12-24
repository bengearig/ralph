package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/store"
)

// ErrClaimed marks what a milestone's claim refuses. Such an error is also
// looplock.ErrLoopRunning, as a claim says a run is at work.
var ErrClaimed = errors.New("claimed")

type claimedError struct{ msg string }

func (e *claimedError) Error() string { return e.msg }
func (e *claimedError) Is(target error) bool {
	return target == ErrClaimed || target == looplock.ErrLoopRunning
}

// LoopGuard refuses an action that touches a milestone a run is working on.
// Reads go through st, the store of the action's transaction.
type LoopGuard func(ctx context.Context, st store.Store, action, target string, milestoneIDs []int64) error

// WithoutStore is the LoopGuard of a guard that reads nothing from the store.
func WithoutStore(guard func(ctx context.Context, action, target string, milestoneIDs []int64) error) LoopGuard {
	return func(ctx context.Context, _ store.Store, action, target string, milestoneIDs []int64) error {
		return guard(ctx, action, target, milestoneIDs)
	}
}

// ClaimGuard is the LoopGuard of a server, where claims say what is being run.
func ClaimGuard(ctx context.Context, st store.Store, action, target string, milestoneIDs []int64) error {
	for _, id := range milestoneIDs {
		c, err := st.GetMilestoneClaim(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		return &claimedError{fmt.Sprintf("cannot %s %s: %s; release the claim first", action, target, claimView(c).Describe())}
	}
	return nil
}

// ClaimView is a claim on a milestone. Work is the ID of what is run: the
// milestone's, or a one-off task's.
type ClaimView struct {
	MilestoneID string    `json:"milestone_id"`
	Work        string    `json:"work"`
	Holder      string    `json:"holder"`
	Host        string    `json:"host"`
	Principal   string    `json:"principal,omitempty"`
	StartedAt   time.Time `json:"started_at"`
}

// Describe names what is claimed, the holder and the start.
func (v ClaimView) Describe() string {
	by := ""
	if v.Principal != "" {
		by = " by " + v.Principal
	}
	return fmt.Sprintf("%s is claimed%s on host %s since %s", v.Work, by, v.Host, v.StartedAt.Format(time.RFC3339))
}

func claimView(c domain.MilestoneClaim) ClaimView {
	return ClaimView{
		MilestoneID: domain.FormatID(domain.KindMilestone, c.MilestoneID), Work: c.Work,
		Holder: c.Holder, Host: c.Host, Principal: c.Principal, StartedAt: c.StartedAt,
	}
}

// ClaimInput says who claims: the holder's ID, and the name of its host.
type ClaimInput struct {
	Holder string
	Host   string
}

// ClaimMilestone claims the milestone, a one-off's hidden one included, for the
// holder and the service's actor. The holder may claim it again. It returns an
// error wrapping ErrClaimed while another holder has it, and ErrArchived when
// it cannot be changed. A claim is no change to the plan and records no event.
func (s *Service) ClaimMilestone(ctx context.Context, milestoneID int64, in ClaimInput) (ClaimView, error) {
	var out ClaimView
	err := s.InTx(ctx, func(tx *Service) error {
		work, err := tx.WorkOf(ctx, milestoneID)
		if err != nil {
			return err
		}
		if err := tx.requireWritable(ctx, domain.KindMilestone, milestoneID); err != nil {
			return err
		}
		kept, err := tx.store.ClaimMilestone(ctx, domain.MilestoneClaim{
			MilestoneID: milestoneID, Holder: in.Holder, Host: in.Host, Work: work.DisplayID,
			PrincipalID: tx.actor.ID, StartedAt: tx.now().UTC(),
		})
		if err != nil {
			return err
		}
		if kept.Holder != in.Holder {
			return &claimedError{claimView(kept).Describe()}
		}
		out = claimView(kept)
		return nil
	})
	if err != nil {
		return ClaimView{}, err
	}
	return out, nil
}

// ReleaseClaim releases the holder's claim on the milestone and returns it, or
// nil when the milestone has none. It returns an error wrapping ErrClaimed for
// another holder's claim.
func (s *Service) ReleaseClaim(ctx context.Context, milestoneID int64, holder string) (*ClaimView, error) {
	if strings.TrimSpace(holder) == "" {
		return nil, fmt.Errorf("%w: a release names its holder", domain.ErrInvalid)
	}
	return s.releaseClaim(ctx, milestoneID, func(c domain.MilestoneClaim) error {
		if c.Holder != holder {
			return &claimedError{claimView(c).Describe()}
		}
		return nil
	})
}

// ForceReleaseClaim releases the milestone's claim, whoever holds it, and
// returns it, or nil when the milestone has none.
func (s *Service) ForceReleaseClaim(ctx context.Context, milestoneID int64) (*ClaimView, error) {
	v, err := s.releaseClaim(ctx, milestoneID, func(domain.MilestoneClaim) error { return nil })
	if err == nil && v != nil {
		s.log.InfoContext(ctx, "claim force released", "project", s.projectID, "work", v.Work,
			"host", v.Host, "claimed_by", v.Principal, "by", s.actor.Name)
	}
	return v, err
}

func (s *Service) releaseClaim(ctx context.Context, milestoneID int64, allow func(domain.MilestoneClaim) error) (*ClaimView, error) {
	var out *ClaimView
	err := s.InTx(ctx, func(tx *Service) error {
		if _, _, err := tx.WithImplicit().ownMilestone(ctx, milestoneID); err != nil {
			return err
		}
		c, err := tx.store.GetMilestoneClaim(ctx, milestoneID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := allow(c); err != nil {
			return err
		}
		v := claimView(c)
		out = &v
		return tx.store.DeleteMilestoneClaim(ctx, milestoneID)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListClaims returns the project's claims in milestone order.
func (s *Service) ListClaims(ctx context.Context) ([]ClaimView, error) {
	claims, err := s.store.ListMilestoneClaims(ctx, s.projectID)
	if err != nil {
		return nil, err
	}
	out := make([]ClaimView, len(claims))
	for i, c := range claims {
		out[i] = claimView(c)
	}
	return out, nil
}
