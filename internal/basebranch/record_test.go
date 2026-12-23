package basebranch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
)

var recordTime = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

func (e *mergeEnv) mergedEvents(t *testing.T) int {
	t.Helper()
	es, err := e.st.ListEvents(t.Context(), e.pid, event.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, ev := range es {
		if ev.Type == event.MilestoneMerged {
			n++
		}
	}
	return n
}

func (e *mergeEnv) mergedAt(t *testing.T, id string) string {
	t.Helper()
	m, err := e.svc.GetMilestone(t.Context(), mustID(t, domain.KindMilestone, id))
	if err != nil {
		t.Fatal(err)
	}
	return m.MergedAt
}

func (e *mergeEnv) recordMerges(t *testing.T, ref string) ([]string, []string) {
	t.Helper()
	ids, warnings, err := RecordMerges(t.Context(), e.svc, e.cfg, e.dir, ref, recordTime)
	if err != nil {
		t.Fatal(err)
	}
	return ids, warnings
}

func TestRecordMergesRecordsMergedDoneMilestones(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.newMilestone(t, "unmerged", "ralph/unmerged", doneSteps...)
	e.git(t, "merge", "--quiet", "--ff-only", mergeBranch)
	ids, warnings := e.recordMerges(t, "main")
	if !reflect.DeepEqual(ids, []string{"M-1"}) || len(warnings) != 0 {
		t.Fatalf("recorded %v, warnings %v", ids, warnings)
	}
	if e.mergedAt(t, "M-1") == "" || e.mergedAt(t, "M-2") != "" {
		t.Errorf("merged_at: M-1 %q, M-2 %q", e.mergedAt(t, "M-1"), e.mergedAt(t, "M-2"))
	}
	if n := e.mergedEvents(t); n != 1 {
		t.Errorf("%d milestone.merged events, want 1", n)
	}
}

func TestRecordMergesIsIdempotent(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.git(t, "merge", "--quiet", "--ff-only", mergeBranch)
	if ids, _ := e.recordMerges(t, "main"); len(ids) != 1 {
		t.Fatalf("first call recorded %v", ids)
	}
	ids, warnings := e.recordMerges(t, "main")
	if len(ids) != 0 || ids == nil || len(warnings) != 0 {
		t.Errorf("second call recorded %v, warnings %v", ids, warnings)
	}
	if n := e.mergedEvents(t); n != 1 {
		t.Errorf("%d milestone.merged events, want 1", n)
	}
}

func TestRecordMergesIgnoresArchivedAndNotDone(t *testing.T) {
	t.Parallel()
	e := newMergedEnv(t)
	e.git(t, "fetch", "--quiet", "origin", "main")
	ids, warnings := e.recordMerges(t, "origin/main")
	if want := []string{"M-1", "M-2", "M-3"}; !reflect.DeepEqual(ids, want) || len(warnings) != 0 {
		t.Errorf("recorded %v, warnings %v, want %v", ids, warnings, want)
	}
	for _, id := range []string{"M-4", "M-5", "M-6", "M-7"} {
		if got := e.mergedAt(t, id); got != "" {
			t.Errorf("%s merged_at = %q, want none", id, got)
		}
	}
}

func TestRecordMergesCheckFailureIsAWarning(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.newMilestone(t, "broken", "ralph/broken", doneSteps...)
	tip := e.rev(t, "ralph/broken")
	e.newMilestone(t, "fine", "ralph/fine", doneSteps...)
	e.git(t, "merge", "--quiet", "--no-ff", "-m", "merge fine", "ralph/fine")
	object := filepath.Join(e.dir, ".git", "objects", tip[:2], tip[2:])
	if err := os.Chmod(object, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(object, []byte("corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	ids, warnings := e.recordMerges(t, "main")
	if !reflect.DeepEqual(ids, []string{"M-3"}) {
		t.Errorf("recorded %v", ids)
	}
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], "could not check M-2: ") {
		t.Errorf("warnings = %v", warnings)
	}
}

func TestRecordMergesCatchesEarlierUnrecordedMerge(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.git(t, "merge", "--quiet", "--ff-only", mergeBranch)
	e.commitFile(t, "later.txt")
	ids, _ := e.recordMerges(t, "main")
	if !reflect.DeepEqual(ids, []string{"M-1"}) {
		t.Errorf("recorded %v", ids)
	}
}

func TestRecordMergesRecordingFailureIsAWarning(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.git(t, "merge", "--quiet", "--ff-only", mergeBranch)
	fail := func(context.Context, int64, time.Time) (bool, error) { return false, errors.New("boom") }
	ids, warnings, err := recordMerges(t.Context(), e.svc, fail, e.cfg, e.dir, "main", recordTime)
	if err != nil || len(ids) != 0 || len(warnings) != 1 || !strings.Contains(warnings[0], "could not record M-1 as merged: boom") {
		t.Errorf("ids %v, warnings %v, err %v", ids, warnings, err)
	}
}

func TestSyncRecordsMerges(t *testing.T) {
	t.Parallel()
	t.Run("fast-forwarded", func(t *testing.T) {
		t.Parallel()
		e := newMergedEnv(t)
		res, err := e.sync(t, SyncOptions{Now: recordTime})
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"M-1", "M-2", "M-3"}; !reflect.DeepEqual(res.RecordedMerges, want) {
			t.Errorf("recorded = %v, want %v", res.RecordedMerges, want)
		}
		if got := e.mergedAt(t, "M-1"); got != "2026-12-20T10:00:00Z" {
			t.Errorf("M-1 merged_at = %q", got)
		}
	})
	t.Run("already current", func(t *testing.T) {
		t.Parallel()
		e := newMergeEnv(t)
		e.git(t, "merge", "--quiet", "--ff-only", mergeBranch)
		e.git(t, "push", "--quiet", "origin", "main")
		res, err := e.sync(t, SyncOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if res.Synced || !reflect.DeepEqual(res.RecordedMerges, []string{"M-1"}) {
			t.Errorf("result = %+v", res)
		}
	})
}

func TestSyncDryRunRecordsNothing(t *testing.T) {
	t.Parallel()
	e := newMergedEnv(t)
	res, err := e.sync(t, SyncOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.RecordedMerges == nil || len(res.RecordedMerges) != 0 || e.mergedEvents(t) != 0 {
		t.Errorf("recorded %v, %d events", res.RecordedMerges, e.mergedEvents(t))
	}
}

func TestSyncFailureRecordsNothing(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.git(t, "merge", "--quiet", "--ff-only", mergeBranch)
	e.commitFile(t, "local.txt")
	advanceRemote(t, e.origin, 1)
	res, err := e.sync(t, SyncOptions{})
	if err == nil || len(res.RecordedMerges) != 0 || e.mergedEvents(t) != 0 {
		t.Errorf("err %v, recorded %v, %d events", err, res.RecordedMerges, e.mergedEvents(t))
	}
}

func TestMergeRecordsMilestone(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	res, err := e.merge(t, MergeOptions{Now: recordTime})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Merged || !res.MergedRecorded || len(res.Warnings) != 0 || e.mergedAt(t, "M-1") != "2026-12-20T10:00:00Z" || e.mergedEvents(t) != 1 {
		t.Errorf("result = %+v", res)
	}
}

func TestMergeDryRunRecordsNothing(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	res, err := e.merge(t, MergeOptions{DryRun: true})
	if err != nil || res.MergedRecorded || e.mergedEvents(t) != 0 {
		t.Errorf("result = %+v, err %v", res, err)
	}
	e.git(t, "merge", "--quiet", "--ff-only", mergeBranch)
	res, err = e.merge(t, MergeOptions{DryRun: true})
	if err != nil || !res.AlreadyMerged || res.MergedRecorded || e.mergedEvents(t) != 0 {
		t.Errorf("already merged dry run: %+v, err %v", res, err)
	}
}

func TestMergeAlreadyMergedRecordsIt(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.git(t, "merge", "--quiet", "--ff-only", mergeBranch)
	res, err := e.merge(t, MergeOptions{})
	if err != nil || !res.AlreadyMerged || !res.MergedRecorded || e.mergedEvents(t) != 1 {
		t.Fatalf("result = %+v, err %v", res, err)
	}
	res, err = e.merge(t, MergeOptions{})
	if err != nil || !res.AlreadyMerged || res.MergedRecorded || e.mergedEvents(t) != 1 {
		t.Errorf("second run = %+v, err %v", res, err)
	}
}

func TestMergeRecordingFailureIsAWarning(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	fail := func(context.Context, int64, time.Time) (bool, error) { return false, errors.New("boom") }
	res, err := e.merge(t, MergeOptions{record: fail})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Merged || res.MergedRecorded || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "could not record M-1 as merged: boom") {
		t.Errorf("result = %+v", res)
	}
	if got := e.rev(t, "main"); got != e.tip {
		t.Errorf("main = %s, want %s", got, e.tip)
	}
}

func (e *mergeEnv) eventCount(t *testing.T, typ event.Type) int {
	t.Helper()
	es, err := e.st.ListEvents(t.Context(), e.pid, event.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, ev := range es {
		if ev.Type == typ {
			n++
		}
	}
	return n
}

func TestRecordMergesIncludesOneOff(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	task := e.newOneOff(t, "Fix login", "ralph/t-oneoff")
	e.git(t, "merge", "--quiet", "--ff-only", mergeBranch)
	e.git(t, "merge", "--quiet", "--no-ff", "-m", "merge one-off", "ralph/t-oneoff")
	ids, warnings := e.recordMerges(t, "main")
	if want := []string{"M-1", task}; !reflect.DeepEqual(ids, want) || len(warnings) != 0 {
		t.Fatalf("recorded %v, warnings %v, want %v", ids, warnings, want)
	}
	if n := e.eventCount(t, event.TaskMerged); n != 1 {
		t.Errorf("%d task.merged events, want 1", n)
	}
	if n := e.eventCount(t, event.MilestoneMerged); n != 1 {
		t.Errorf("%d milestone.merged events, want 1", n)
	}
}

func TestRecordMergesOneOffNotMerged(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.newOneOff(t, "Fix login", "ralph/t-oneoff")
	e.git(t, "merge", "--quiet", "--ff-only", mergeBranch)
	ids, warnings := e.recordMerges(t, "main")
	if !reflect.DeepEqual(ids, []string{"M-1"}) || len(warnings) != 0 {
		t.Errorf("recorded %v, warnings %v", ids, warnings)
	}
	if n := e.eventCount(t, event.TaskMerged); n != 0 {
		t.Errorf("%d task.merged events, want 0", n)
	}
}

func TestRecordMergesOneOffAlreadyRecorded(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	task := e.newOneOff(t, "Fix login", "ralph/t-oneoff")
	e.git(t, "merge", "--quiet", "--ff-only", "ralph/t-oneoff")
	if ids, _ := e.recordMerges(t, "main"); !reflect.DeepEqual(ids, []string{task}) {
		t.Fatalf("first call recorded %v", ids)
	}
	ids, warnings := e.recordMerges(t, "main")
	if len(ids) != 0 || ids == nil || len(warnings) != 0 {
		t.Errorf("second call recorded %v, warnings %v", ids, warnings)
	}
	if n := e.eventCount(t, event.TaskMerged); n != 1 {
		t.Errorf("%d task.merged events, want 1", n)
	}
}

func TestRecordMergesWarningUsesTaskID(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	task := e.newOneOff(t, "Fix login", "ralph/t-broken")
	tip := e.rev(t, "ralph/t-broken")
	object := filepath.Join(e.dir, ".git", "objects", tip[:2], tip[2:])
	if err := os.Chmod(object, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(object, []byte("corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, warnings := e.recordMerges(t, "main")
	if len(warnings) == 0 || !strings.HasPrefix(warnings[len(warnings)-1], "could not check "+task+": ") {
		t.Errorf("warnings = %q, want one for %s", warnings, task)
	}
	for _, w := range warnings {
		if strings.Contains(w, "M-2") {
			t.Errorf("warning names the hidden milestone: %q", w)
		}
	}
	fail := func(context.Context, int64, time.Time) (bool, error) { return false, errors.New("boom") }
	e.git(t, "merge", "--quiet", "--ff-only", mergeBranch)
	_, warnings, err := recordMerges(t.Context(), e.svc, fail, e.cfg, e.dir, "main", recordTime)
	if err != nil || len(warnings) == 0 || !strings.Contains(strings.Join(warnings, "\n"), "could not record M-1 as merged: boom") {
		t.Errorf("warnings = %q, err %v", warnings, err)
	}
}
