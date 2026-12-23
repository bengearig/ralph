package service_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

func TestSourceTargetRename(t *testing.T) {
	t.Parallel()
	oneOff := service.SourceTarget{InitiativeID: 1, TaskID: 4, Display: "T-4"}
	for name, tt := range map[string]struct {
		target service.SourceTarget
		err    error
		want   string
	}{
		"a one-off": {
			oneOff, fmt.Errorf("%w: I-1 has no source, I-12 and API-1 stay", store.ErrNotFound),
			"not found: T-4 has no source, I-12 and API-1 stay",
		},
		"a tracker's": {oneOff, fmt.Errorf("%w: o/I-1#3", issuetracker.ErrNotFound), "issue not found: o/I-1#3"},
		"an initiative": {
			service.SourceTarget{InitiativeID: 1, Display: "I-1"}, fmt.Errorf("%w: I-1", store.ErrNotFound), "not found: I-1",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := tt.target.Rename(tt.err)
			if got.Error() != tt.want || !errors.Is(got, errors.Unwrap(tt.err)) {
				t.Errorf("Rename(%v) = %v, want %q matching the same", tt.err, got, tt.want)
			}
		})
	}
	if err := oneOff.Rename(nil); err != nil {
		t.Errorf("Rename(nil) = %v", err)
	}
}
