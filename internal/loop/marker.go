package loop

import (
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

// The session marker is "<mode>:<milestone ID>@<store identity>".
const (
	markerMilestone = "milestone"
	markerOneOff    = "one-off"
)

// SessionMarker is the value of names.LoopSessionEnv for a session working the
// milestone, or the one-off it holds, in the store.
func SessionMarker(store string, milestoneID int64, oneOff bool) string {
	mode := markerMilestone
	if oneOff {
		mode = markerOneOff
	}
	return mode + ":" + domain.FormatID(domain.KindMilestone, milestoneID) + "@" + store
}

// ParseSessionMarker returns the scope that value, of names.LoopSessionEnv,
// puts on the store, or nil when it is empty or about another store. A value
// that names the store but cannot be parsed is an error.
func ParseSessionMarker(value, store string) (*service.LoopScope, error) {
	head, path, _ := strings.Cut(value, "@")
	mode, id, _ := strings.Cut(head, ":")
	milestoneID, err := domain.ParseID(domain.KindMilestone, id)
	if err == nil && path != "" && (mode == markerMilestone || mode == markerOneOff) {
		if path != store {
			return nil, nil
		}
		return &service.LoopScope{MilestoneID: milestoneID, OneOff: mode == markerOneOff}, nil
	}
	if strings.Contains(value, store) {
		return nil, fmt.Errorf("%w: %s is %q, which names this store but is not a loop session marker; unset it unless a loop set it",
			domain.ErrInvalid, names.LoopSessionEnv, value)
	}
	return nil, nil
}
