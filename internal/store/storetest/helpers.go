package storetest

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
)

var archivedAt = time.Date(2031, 2, 3, 4, 5, 6, 789012345, time.UTC)

var givenTime = time.Date(2019, 3, 4, 5, 6, 7, 123456789, time.UTC)

// checkGiven checks a create kept the identity and creation time it was given.
func checkGiven(t *testing.T, stableID, wantStableID string, createdAt, updatedAt time.Time) {
	t.Helper()
	if stableID != wantStableID {
		t.Fatalf("StableID = %q, want %q", stableID, wantStableID)
	}
	sameTime(t, "CreatedAt", createdAt, givenTime)
	notBefore(t, "UpdatedAt", updatedAt, givenTime.Add(time.Hour))
}

var errSentinel = errors.New("storetest sentinel")

func ptr(v int64) *int64 { return &v }

func noErr(t *testing.T, label string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
}

func wantErr(t *testing.T, label string, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("%s: error = %v, want one wrapping %v", label, err, target)
	}
}

func wantIDs(t *testing.T, label string, got, want []int64) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
}

func sameTime(t *testing.T, label string, got, want time.Time) {
	t.Helper()
	if !got.Equal(want) {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
}

func notBefore(t *testing.T, label string, got, earlier time.Time) {
	t.Helper()
	if got.Before(earlier) {
		t.Fatalf("%s = %v, is before %v", label, got, earlier)
	}
}

// checkStamped checks the identity and times a create must set.
func checkStamped(t *testing.T, label string, id int64, stableID string, times ...time.Time) {
	t.Helper()
	if id <= 0 {
		t.Fatalf("%s: ID = %d, want a positive ID", label, id)
	}
	noErr(t, label+" stable ID", domain.ValidStableID(stableID))
	for _, tm := range times {
		if tm.IsZero() {
			t.Fatalf("%s: a time was not set", label)
		}
		if tm.Location() != time.UTC {
			t.Fatalf("%s: time %v is not UTC", label, tm)
		}
	}
}

// sameValue compares two values of one struct type field by field, comparing
// times, and pointers to them, with Equal and requiring read-back times to be UTC.
func sameValue(t *testing.T, label string, got, want any) {
	t.Helper()
	g, w := reflect.ValueOf(got), reflect.ValueOf(want)
	if g.Type() != w.Type() || g.Kind() != reflect.Struct {
		t.Fatalf("%s: cannot compare %T with %T", label, got, want)
	}
	for i := range g.NumField() {
		name := g.Type().Field(i).Name
		gf, wf := g.Field(i).Interface(), w.Field(i).Interface()
		if gt, ok := gf.(time.Time); ok {
			if !gt.Equal(wf.(time.Time)) {
				t.Errorf("%s.%s = %v, want %v", label, name, gt, wf)
			}
			if gt.Location() != time.UTC {
				t.Errorf("%s.%s = %v, want UTC", label, name, gt)
			}
			continue
		}
		if gt, ok := gf.(*time.Time); ok {
			wt := wf.(*time.Time)
			switch {
			case gt == nil || wt == nil:
				if gt != wt {
					t.Errorf("%s.%s = %v, want %v", label, name, gt, wt)
				}
			case !gt.Equal(*wt):
				t.Errorf("%s.%s = %v, want %v", label, name, *gt, *wt)
			case gt.Location() != time.UTC:
				t.Errorf("%s.%s = %v, want UTC", label, name, *gt)
			}
			continue
		}
		if !reflect.DeepEqual(gf, wf) {
			t.Errorf("%s.%s = %v, want %v", label, name, gf, wf)
		}
	}
}

func idsOf[T any](items []T, id func(T) int64) []int64 {
	out := make([]int64, len(items))
	for i, item := range items {
		out[i] = id(item)
	}
	return out
}

func projectIDs(items []domain.Project) []int64 {
	return idsOf(items, func(p domain.Project) int64 { return p.ID })
}

func repositoryIDs(items []domain.Repository) []int64 {
	return idsOf(items, func(r domain.Repository) int64 { return r.ID })
}

func initiativeIDs(items []domain.Initiative) []int64 {
	return idsOf(items, func(i domain.Initiative) int64 { return i.ID })
}

func milestoneIDs(items []domain.Milestone) []int64 {
	return idsOf(items, func(m domain.Milestone) int64 { return m.ID })
}

func taskIDs(items []domain.Task) []int64 {
	return idsOf(items, func(task domain.Task) int64 { return task.ID })
}

func noteIDs(items []domain.TaskNote) []int64 {
	return idsOf(items, func(n domain.TaskNote) int64 { return n.ID })
}

func documentIDs(items []domain.Document) []int64 {
	return idsOf(items, func(d domain.Document) int64 { return d.ID })
}

func newStableID(t *testing.T) string {
	t.Helper()
	id, err := domain.NewStableID()
	noErr(t, "NewStableID", err)
	return id
}

func commitHash(c byte) string {
	b := make([]byte, 40)
	for i := range b {
		b[i] = c
	}
	return string(b)
}
