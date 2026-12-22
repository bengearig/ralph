package drift

import (
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

// origin gives the i-th task the display number it has in another clone.
func (e *env) origin(i int, clone string, display int64) {
	e.t.Helper()
	err := e.st.SaveOriginIDs(e.t.Context(), []store.OriginID{
		{Kind: domain.KindTask, EntityID: e.tasks[i], StoreID: clone, Display: display},
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

// trailed commits a file under a subject no matcher knows, naming id.
func (e *env) trailed(file, id string) string {
	e.t.Helper()
	return e.commit(file, file+"\n", "Work in "+file+"\n\nRalph-Task: "+id)
}

func TestTrailerMatchesOriginID(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "login")
	e.origin(0, "k7q2", 41)
	e.origin(0, "zzz", 57)
	work := e.trailed("login.txt", taskID(57))
	e.done(0)
	e.recordHere()

	r := e.check(e.input())
	wantTasks(t, r, want{MatchTrailer, work})
	wantCommits(t, "unattributed", r.UnattributedCommits)

	sq := e.squashed("Ralph-Task: " + taskID(41))
	r = e.check(e.input())
	wantState(t, r, StateMerged)
	wantMergedBy(t, r, MergedByTasks)
	wantTasks(t, r, want{MatchTrailer, sq})
}

func TestTrailerOwnIDWinsOverOriginID(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "login")
	e.origin(0, "k7q2", 41)
	own := e.trailed("own.txt", taskID(e.tasks[0]))
	other := e.trailed("other.txt", taskID(41))
	e.done(0)
	e.recordHere()

	r := e.check(e.input())
	wantTasks(t, r, want{MatchTrailer, own})
	wantCommits(t, "unattributed", r.UnattributedCommits, other)
}

func TestTrailerOriginIDSecondChanceOnly(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "login")
	e.origin(0, "k7q2", 41)
	recorded := e.do(0, false)
	other := e.trailed("other.txt", taskID(41))
	e.recordHere()

	r := e.check(e.input())
	wantTasks(t, r, want{MatchPresent, recorded})
	wantCommits(t, "unattributed", r.UnattributedCommits, other)
}

func TestTrailerNoPrefixMatch(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "login")
	e.origin(0, "k7q2", 4)
	own := e.trailed("own.txt", taskID(e.tasks[0])+"2")
	other := e.trailed("other.txt", taskID(41))
	e.done(0)
	e.recordHere()

	r := e.check(e.input())
	wantTasks(t, r, want{MatchMissing, ""})
	wantCommits(t, "unattributed", r.UnattributedCommits, other, own)
}

func TestTrailerWithoutOriginIDsUnchanged(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "login", "logout")
	// A milestone's origin ID with a task's entity ID is not the task's.
	err := e.st.SaveOriginIDs(t.Context(), []store.OriginID{
		{Kind: domain.KindMilestone, EntityID: e.tasks[1], StoreID: "k7q2", Display: 41},
	})
	if err != nil {
		t.Fatal(err)
	}
	own := e.trailed("own.txt", taskID(e.tasks[0]))
	other := e.trailed("other.txt", taskID(41))
	e.done(0)
	e.done(1)
	e.recordHere()

	r := e.check(e.input())
	wantTasks(t, r, want{MatchTrailer, own}, want{MatchMissing, ""})
	wantCommits(t, "unattributed", r.UnattributedCommits, other)
}
