package service

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

var sourceTime = time.Date(2030, 6, 7, 12, 0, 0, 0, time.UTC)

func sourceInput(initiativeID int64) domain.InitiativeSource {
	return domain.InitiativeSource{
		InitiativeID: initiativeID,
		Provider:     "github",
		Namespace:    "acme",
		Repository:   "widgets",
		IssueNumber:  7,
		URL:          "https://github.example/acme/widgets/issues/7",
		SnapshotHash: "h1",
		Revision:     "r1",
		CheckedAt:    sourceTime,
	}
}

func TestGetSource(t *testing.T) {
	t.Parallel()
	svc, st, _ := taskSvc(t, 0)
	id := newInitiative(t, svc, "Init")

	if _, ok, err := svc.GetSource(t.Context(), id); err != nil || ok {
		t.Fatalf("GetSource of none = %t, %v; want false, nil", ok, err)
	}
	if _, _, err := svc.GetSource(t.Context(), 987654); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetSource of a missing initiative: %v, want ErrNotFound", err)
	}

	src := sourceInput(id)
	if err := st.CreateInitiativeSource(t.Context(), &src); err != nil {
		t.Fatal(err)
	}
	got, ok, err := svc.GetSource(t.Context(), id)
	if err != nil || !ok {
		t.Fatalf("GetSource = %t, %v; want true, nil", ok, err)
	}
	want := SourceView{
		Provider: "github", Namespace: "acme", Repository: "widgets", Number: 7,
		URL: src.URL, Revision: "r1", CheckedAt: sourceTime,
	}
	if got != want {
		t.Fatalf("GetSource = %+v, want %+v", got, want)
	}

	src.DriftFlaggedAt = sourceTime.Add(time.Hour)
	if err := st.UpdateInitiativeSource(t.Context(), &src); err != nil {
		t.Fatal(err)
	}
	got, _, err = svc.GetSource(t.Context(), id)
	if err != nil || !got.Drift || !got.DriftFlaggedAt.Equal(src.DriftFlaggedAt) {
		t.Fatalf("GetSource after flagging = %+v, %v; want Drift with the flag time", got, err)
	}
}

func TestSourceViewJSONOmitsZeroTimes(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(sourceView(domain.InitiativeSource{Provider: "github", Namespace: "a", Repository: "b", IssueNumber: 1}))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"provider":"github","namespace":"a","repository":"b","number":1,"drift":false}`; string(raw) != want {
		t.Fatalf("JSON = %s, want %s", raw, want)
	}
}

func TestSourceHelpersRecordEvents(t *testing.T) {
	t.Parallel()
	svc, st, p := taskSvc(t, 0)
	id := newInitiative(t, svc, "Init")
	base := len(eventsOf(t, st, p.ID))

	err := svc.InTx(t.Context(), func(tx *Service) error {
		_, err := tx.createSource(t.Context(), sourceInput(id))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	es := eventsAfter(t, st, p.ID, base)
	requireTypes(t, es, event.InitiativeSourceLinked)
	if es[0].Kind != domain.KindInitiative || es[0].ResourceID != id {
		t.Fatalf("event = %+v, want an initiative event for %d", es[0], id)
	}

	src, err := st.GetInitiativeSource(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	src.DriftFlaggedAt = sourceTime
	err = svc.InTx(t.Context(), func(tx *Service) error {
		_, err := tx.saveSource(t.Context(), src)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	requireTypes(t, eventsAfter(t, st, p.ID, base)[1:], event.InitiativeSourceUpdated)
	if got, err := st.GetInitiativeSource(t.Context(), id); err != nil || !got.DriftFlagged() {
		t.Fatalf("stored source = %+v, %v; want it flagged", got, err)
	}

	boom := errors.New("boom")
	other := newInitiative(t, svc, "Other")
	n := len(eventsOf(t, st, p.ID))
	err = svc.InTx(t.Context(), func(tx *Service) error {
		if _, err := tx.createSource(t.Context(), sourceInput(other)); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("InTx = %v, want boom", err)
	}
	if got := len(eventsOf(t, st, p.ID)); got != n {
		t.Errorf("%d events after a failed transaction, want %d", got, n)
	}
	if _, ok, _ := svc.GetSource(t.Context(), other); ok {
		t.Error("a source survived the failed transaction")
	}
}
