package service

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/issuetracker/fake"
	"github.com/bengearig/ralph/internal/store"
)

var checkTime = time.Date(2030, 7, 1, 9, 0, 0, 0, time.UTC)

// checkEnv is an initiative created from the test issue, with a fake tracker
// holding that issue.
type checkEnv struct {
	svc     *Service
	st      store.Store
	project domain.Project
	id      int64
	ref     issuetracker.Ref
	issue   issuetracker.Issue
	fk      *fake.Tracker
	brief   string
}

func newCheckEnv(t *testing.T) *checkEnv {
	t.Helper()
	svc, st, p := taskSvc(t, 0)
	issue := testIssue()
	v, err := svc.CreateInitiativeFromIssue(t.Context(), issue)
	if err != nil {
		t.Fatal(err)
	}
	fk := fake.New()
	fk.Set(issue.Ref, issue)
	return &checkEnv{svc: svc, st: st, project: p, id: parseID(t, v.ID), ref: issue.Ref, issue: issue, fk: fk, brief: v.Brief}
}

func (e *checkEnv) change(body, revision string) {
	e.issue.Body = body
	e.issue.Revision = revision
	e.fk.Set(e.ref, e.issue)
}

func (e *checkEnv) source(t *testing.T) domain.InitiativeSource {
	t.Helper()
	src, err := e.st.GetInitiativeSource(t.Context(), e.id)
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func (e *checkEnv) requireBrief(t *testing.T) {
	t.Helper()
	i, err := e.st.GetInitiative(t.Context(), e.id)
	if err != nil {
		t.Fatal(err)
	}
	if i.Brief != e.brief {
		t.Errorf("brief = %q, want %q", i.Brief, e.brief)
	}
}

func (e *checkEnv) sourceEvents(t *testing.T) int {
	t.Helper()
	n := 0
	for _, ev := range eventsOf(t, e.st, e.project.ID) {
		if ev.Type == event.InitiativeSourceUpdated {
			n++
		}
	}
	return n
}

func TestCheckNoDrift(t *testing.T) {
	t.Parallel()
	e := newCheckEnv(t)
	res, err := e.svc.CheckSource(t.Context(), e.id, e.fk, checkTime)
	if err != nil {
		t.Fatal(err)
	}
	if res.State != DriftNone || res.Initiative != "I-1" || res.Ref != "acme/widgets#12" || !res.CheckedAt.Equal(checkTime) || !res.DriftFlaggedAt.IsZero() {
		t.Errorf("result = %+v", res)
	}
	src := e.source(t)
	if !src.CheckedAt.Equal(checkTime) || src.DriftFlagged() {
		t.Errorf("source = %+v, want CheckedAt set and no flag", src)
	}
	if n := e.sourceEvents(t); n != 0 {
		t.Errorf("source_updated events = %d, want 0", n)
	}
}

func TestCheckFlagsDrift(t *testing.T) {
	t.Parallel()
	e := newCheckEnv(t)
	before := e.source(t)
	e.change("Make them differently.", "rev-2")

	res, err := e.svc.CheckSource(t.Context(), e.id, e.fk, checkTime)
	if err != nil {
		t.Fatal(err)
	}
	if res.State != DriftFlagged || !res.DriftFlaggedAt.Equal(checkTime) {
		t.Errorf("result = %+v, want drift_flagged at now", res)
	}
	src := e.source(t)
	if !src.DriftFlaggedAt.Equal(checkTime) || !src.CheckedAt.Equal(checkTime) {
		t.Errorf("source = %+v", src)
	}
	if src.SnapshotHash != before.SnapshotHash || src.Revision != before.Revision {
		t.Errorf("source hash/revision = %q/%q, want unchanged %q/%q", src.SnapshotHash, src.Revision, before.SnapshotHash, before.Revision)
	}
	e.requireBrief(t)
	if n := e.sourceEvents(t); n != 1 {
		t.Errorf("source_updated events = %d, want 1", n)
	}
}

func TestCheckKeepsFirstFlaggedTime(t *testing.T) {
	t.Parallel()
	e := newCheckEnv(t)
	e.change("Different.", "rev-2")
	if _, err := e.svc.CheckSource(t.Context(), e.id, e.fk, checkTime); err != nil {
		t.Fatal(err)
	}
	e.change("Different again.", "rev-3")
	later := checkTime.Add(time.Hour)
	res, err := e.svc.CheckSource(t.Context(), e.id, e.fk, later)
	if err != nil {
		t.Fatal(err)
	}
	if res.State != DriftStillFlagged || !res.DriftFlaggedAt.Equal(checkTime) || !res.CheckedAt.Equal(later) {
		t.Errorf("result = %+v, want still flagged since the first time, checked later", res)
	}
	src := e.source(t)
	if !src.DriftFlaggedAt.Equal(checkTime) || !src.CheckedAt.Equal(later) {
		t.Errorf("source = %+v", src)
	}
	if n := e.sourceEvents(t); n != 1 {
		t.Errorf("source_updated events = %d, want 1 (the first flag only)", n)
	}
}

func TestCheckClearsWhenTextMatchesAgain(t *testing.T) {
	t.Parallel()
	e := newCheckEnv(t)
	e.change("Different.", "rev-2")
	if _, err := e.svc.CheckSource(t.Context(), e.id, e.fk, checkTime); err != nil {
		t.Fatal(err)
	}
	e.fk.Set(e.ref, testIssue())
	later := checkTime.Add(time.Hour)
	res, err := e.svc.CheckSource(t.Context(), e.id, e.fk, later)
	if err != nil {
		t.Fatal(err)
	}
	if res.State != DriftCleared || !res.DriftFlaggedAt.IsZero() {
		t.Errorf("result = %+v, want drift_cleared", res)
	}
	if src := e.source(t); src.DriftFlagged() || !src.CheckedAt.Equal(later) {
		t.Errorf("source = %+v, want no flag", src)
	}
	if n := e.sourceEvents(t); n != 2 {
		t.Errorf("source_updated events = %d, want 2 (set and cleared)", n)
	}
}

func TestCheckUnreachableRecordsNothing(t *testing.T) {
	t.Parallel()
	e := newCheckEnv(t)
	before := e.source(t)
	e.fk.SetReadError(e.ref, errors.New("tracker down"))

	if _, err := e.svc.CheckSource(t.Context(), e.id, e.fk, checkTime); err == nil {
		t.Fatal("CheckSource succeeded against an unreachable tracker")
	}
	if got := e.source(t); !got.CheckedAt.Equal(before.CheckedAt) || got.DriftFlagged() {
		t.Errorf("source = %+v, want unchanged", got)
	}
	if n := e.sourceEvents(t); n != 0 {
		t.Errorf("source_updated events = %d, want 0", n)
	}
}

func TestCheckWithoutSource(t *testing.T) {
	t.Parallel()
	svc, _, _ := taskSvc(t, 0)
	id := newInitiative(t, svc, "Plain")
	_, err := svc.CheckSource(t.Context(), id, fake.New(), checkTime)
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
	if got := err.Error(); !containsAll(got, "has no source") {
		t.Errorf("error = %q, want it to say the initiative has no source", got)
	}
}

func containsAll(s string, parts ...string) bool {
	for _, p := range parts {
		if !strings.Contains(s, p) {
			return false
		}
	}
	return true
}

func TestCheckIgnoresRevisionChangeWhenTextEqual(t *testing.T) {
	t.Parallel()
	e := newCheckEnv(t)
	e.change(e.issue.Body, "rev-9")
	res, err := e.svc.CheckSource(t.Context(), e.id, e.fk, checkTime)
	if err != nil {
		t.Fatal(err)
	}
	if res.State != DriftNone {
		t.Errorf("state = %q, want no_drift", res.State)
	}
	if n := e.sourceEvents(t); n != 0 {
		t.Errorf("source_updated events = %d, want 0", n)
	}
}

func TestCheckArchivedInitiative(t *testing.T) {
	t.Parallel()
	e := newCheckEnv(t)
	if _, err := e.svc.ArchiveInitiative(t.Context(), e.id, DocumentChoice{}); err != nil {
		t.Fatal(err)
	}
	e.change("Different.", "rev-2")
	res, err := e.svc.CheckSource(t.Context(), e.id, e.fk, checkTime)
	if err != nil || res.State != DriftFlagged {
		t.Fatalf("CheckSource = %+v, %v; want drift_flagged", res, err)
	}
}

func TestAcceptRecordsHashAndRevisionAndClearsFlag(t *testing.T) {
	t.Parallel()
	e := newCheckEnv(t)
	e.change("Different.", "rev-2")
	if _, err := e.svc.CheckSource(t.Context(), e.id, e.fk, checkTime); err != nil {
		t.Fatal(err)
	}
	later := checkTime.Add(time.Hour)
	v, err := e.svc.AcceptSource(t.Context(), e.id, e.fk, later)
	if err != nil {
		t.Fatal(err)
	}
	if v.Drift || v.Revision != "rev-2" || !v.CheckedAt.Equal(later) {
		t.Errorf("view = %+v", v)
	}
	src := e.source(t)
	if want := issuetracker.Hash(issuetracker.Text(e.issue)); src.SnapshotHash != want || src.Revision != "rev-2" || src.DriftFlagged() {
		t.Errorf("source = %+v, want the new hash and revision and no flag", src)
	}
	e.requireBrief(t)
	if n := e.sourceEvents(t); n != 2 {
		t.Errorf("source_updated events = %d, want 2 (flag, accept)", n)
	}
	res, err := e.svc.CheckSource(t.Context(), e.id, e.fk, later.Add(time.Hour))
	if err != nil || res.State != DriftNone {
		t.Fatalf("check after accept = %+v, %v; want no_drift", res, err)
	}
}

func TestAcceptWithoutDriftRecordsHash(t *testing.T) {
	t.Parallel()
	e := newCheckEnv(t)
	if _, err := e.svc.AcceptSource(t.Context(), e.id, e.fk, checkTime); err != nil {
		t.Fatal(err)
	}
	if n := e.sourceEvents(t); n != 1 {
		t.Errorf("source_updated events = %d, want 1", n)
	}
}

func TestAcceptUnreachableChangesNothing(t *testing.T) {
	t.Parallel()
	e := newCheckEnv(t)
	e.change("Different.", "rev-2")
	if _, err := e.svc.CheckSource(t.Context(), e.id, e.fk, checkTime); err != nil {
		t.Fatal(err)
	}
	before := e.source(t)
	e.fk.SetReadError(e.ref, errors.New("tracker down"))

	if _, err := e.svc.AcceptSource(t.Context(), e.id, e.fk, checkTime.Add(time.Hour)); err == nil {
		t.Fatal("AcceptSource succeeded against an unreachable tracker")
	}
	got := e.source(t)
	if got.SnapshotHash != before.SnapshotHash || !got.DriftFlagged() || !got.CheckedAt.Equal(before.CheckedAt) {
		t.Errorf("source = %+v, want unchanged %+v", got, before)
	}
	if n := e.sourceEvents(t); n != 1 {
		t.Errorf("source_updated events = %d, want 1", n)
	}
}
