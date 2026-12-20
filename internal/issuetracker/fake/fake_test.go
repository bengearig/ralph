package fake

import (
	"context"
	"errors"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/store"
)

var ref = issuetracker.Ref{Provider: "fake", Namespace: "o", Repository: "r", Number: 7}

func TestFakeReadsAndErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := New()
	if f.Name() != "fake" {
		t.Errorf("Name = %q", f.Name())
	}
	for _, raw := range []string{"fake/o/r#7", "o/r#7"} {
		got, err := f.ParseRef(raw)
		if err != nil || got != ref {
			t.Errorf("ParseRef(%q) = %v, %v; want %v", raw, got, err, ref)
		}
	}
	if _, err := f.ParseRef("nonsense"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("ParseRef(nonsense) err = %v, want ErrInvalid", err)
	}
	if _, err := f.Read(ctx, ref); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Read of an unset issue err = %v, want ErrNotFound", err)
	}
	f.Set(ref, issuetracker.Issue{Title: "T", Body: "B", State: issuetracker.StateOpen})
	got, err := f.Read(ctx, ref)
	if err != nil || got.Title != "T" || got.Ref != ref {
		t.Errorf("Read = %+v, %v", got, err)
	}
	boom := errors.New("boom")
	f.SetReadError(ref, boom)
	if _, err := f.Read(ctx, ref); !errors.Is(err, boom) {
		t.Errorf("Read err = %v, want boom", err)
	}
}

func TestFakeUpsertKeepsLatestPerMarker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := New()
	for _, c := range [][2]string{{"m1", "one"}, {"m2", "other"}, {"m1", "two"}} {
		if err := f.UpsertStatusComment(ctx, ref, c[0], c[1]); err != nil {
			t.Fatal(err)
		}
	}
	if body, ok := f.Comment(ref, "m1"); !ok || body != "two" {
		t.Errorf("m1 = %q, %v", body, ok)
	}
	if body, _ := f.Comment(ref, "m2"); body != "other" {
		t.Errorf("m2 = %q", body)
	}
}

func TestFakeCloseIsIdempotent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := New()
	f.Set(ref, issuetracker.Issue{State: issuetracker.StateOpen})
	for range 2 {
		if err := f.Close(ctx, ref); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := f.Read(ctx, ref)
	if got.State != issuetracker.StateClosed {
		t.Errorf("State = %q", got.State)
	}
}

func TestFakeRecordsCallsInOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := New()
	f.Set(ref, issuetracker.Issue{})
	_, _ = f.Read(ctx, ref)
	_ = f.UpsertStatusComment(ctx, ref, "m", "b")
	_ = f.Close(ctx, ref)
	want := []Call{{Op: OpRead, Ref: ref}, {Op: OpUpsert, Ref: ref, Marker: "m", Body: "b"}, {Op: OpClose, Ref: ref}}
	got := f.Calls()
	if len(got) != len(want) {
		t.Fatalf("calls = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("call %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestFakeFailNextFailsOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := New()
	f.Set(ref, issuetracker.Issue{})
	boom := errors.New("boom")
	f.FailNext(OpClose, boom)
	if err := f.Close(ctx, ref); !errors.Is(err, boom) {
		t.Errorf("first Close err = %v, want boom", err)
	}
	if err := f.Close(ctx, ref); err != nil {
		t.Errorf("second Close err = %v", err)
	}
}
