package api

import (
	"net/http"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/service"
)

func TestConcurrentRequestsRecordTheirOwnActors(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t, nil)
	alpha := f.project("alpha")
	names := []string{"alice", "bob"}
	// Each handler waits for the other, so both services exist before either writes.
	var built sync.WaitGroup
	built.Add(len(names))
	f.server.handleProject(http.MethodPost, "/initiatives/{title}", domain.RoleWrite, nil, false, func(w http.ResponseWriter, r *http.Request) {
		svc, _ := requestService(r.Context())
		built.Done()
		built.Wait()
		if _, err := svc.CreateInitiative(r.Context(), service.InitiativeInput{Title: r.PathValue("title")}); err != nil {
			f.server.fail(w, r, err)
		}
	})

	principals := map[string]domain.Principal{}
	headers := map[string]string{}
	for _, name := range names {
		p, as := f.user(name, false)
		f.grant(p, alpha, domain.RoleWrite)
		principals[name], headers[name] = p, as
	}

	var done sync.WaitGroup
	for _, name := range names {
		done.Go(func() {
			if w := f.request(http.MethodPost, "/v1/projects/alpha/initiatives/"+name, headers[name]); w.Code != http.StatusOK {
				t.Errorf("%s: %d %s", name, w.Code, w.Body)
			}
		})
	}
	done.Wait()

	events, err := f.store.ListEvents(t.Context(), alpha.ID, event.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != len(names) {
		t.Fatalf("%d events, want %d", len(events), len(names))
	}
	svc, err := service.New(f.store, service.Options{ProjectID: alpha.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		initiative, err := svc.GetInitiative(t.Context(), e.ResourceID)
		if err != nil {
			t.Fatal(err)
		}
		// The title is the name of the principal who sent the request.
		want := principals[initiative.Title]
		if e.ActorID != want.ID || e.Actor != want.Name {
			t.Errorf("initiative of %s: actor %d %q, want %d %q", initiative.Title, e.ActorID, e.Actor, want.ID, want.Name)
		}
	}
}
