package cards_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
	"github.com/bengearig/ralph/internal/taskmanager/fake"
)

// textStore refuses a card record's last error as PostgreSQL would.
type textStore struct{ store.Store }

func (s textStore) SaveCard(ctx context.Context, r taskmanager.Record) error {
	if !utf8.ValidString(r.LastError) || strings.ContainsRune(r.LastError, 0) {
		return fmt.Errorf("save card: %w", domain.ErrInvalid)
	}
	return s.Store.SaveCard(ctx, r)
}

const (
	dirtyText = "bad \x00gateway \xff"
	cleanText = "bad gateway \uFFFD"
)

func TestProviderFailureIsRecordedAsStorableText(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "initiative")
	w.n.Store = textStore{w.st}
	i := w.initiative(t, "Init")
	cause := errors.New(dirtyText)
	w.fake.FailNext(fake.OpCreate, cause)

	err := w.notify(t, event.InitiativeCreated, i)

	if !errors.Is(err, cause) || !strings.Contains(err.Error(), dirtyText) || errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("err = %q, want the cause unchanged and recorded", err)
	}
	if r := w.record(t, domain.KindInitiative, i); !strings.HasSuffix(r.LastError, ": "+cleanText) {
		t.Errorf("LastError = %q", r.LastError)
	}
}

func TestSprintMessageIsRecordedAsStorableText(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		note string
		err  error
		want string
	}{
		"error": {err: errors.New(dirtyText), want: "not added to a sprint: " + cleanText},
		"note":  {note: dirtyText, want: "sprint: " + cleanText},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newSprintWorld(t, "created")
			w.n.Store = textStore{w.st}
			w.fake.SetSprintResult(tc.note, tc.err)

			w.mustNotify(t, event.MilestoneCreated, w.ms)

			if r := w.record(t, domain.KindMilestone, w.ms); r.LastError != tc.want {
				t.Errorf("LastError = %q, want %q", r.LastError, tc.want)
			}
		})
	}
}
