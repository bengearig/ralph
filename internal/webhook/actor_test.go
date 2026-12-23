package webhook_test

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/notifier"
	"github.com/bengearig/ralph/internal/processor"
	"github.com/bengearig/ralph/internal/service"
)

func TestDeliveredPayloadNamesTheActor(t *testing.T) {
	t.Parallel()
	for name, hosted := range map[string]bool{"hosted": true, "local": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			var actor service.Actor
			if hosted {
				p := domain.Principal{Name: "alice", Kind: domain.PrincipalAPIKey}
				if err := w.st.CreatePrincipal(t.Context(), &p); err != nil {
					t.Fatal(err)
				}
				actor = service.Actor{ID: p.ID, Name: p.Name}
			}
			bodies := make(chan []byte, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				bodies <- body
			}))
			t.Cleanup(srv.Close)
			w.subscribe(t, "alerts", srv.URL, true)

			hs, err := notifier.Handlers([]notifier.Notifier{w.n})
			if err != nil {
				t.Fatal(err)
			}
			p, err := processor.New(processor.Options{Store: w.st, ProjectID: w.project, Handlers: hs, Clock: w.clock.Now})
			if err != nil {
				t.Fatal(err)
			}
			pass := func() {
				t.Helper()
				if _, err := p.Once(t.Context(), processor.PassOptions{}); err != nil {
					t.Fatalf("Once: %v", err)
				}
			}
			// The first pass sets the consumer's mark.
			pass()
			svc, err := service.New(w.st, service.Options{ProjectID: w.project, Actor: actor})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.CreateInitiative(t.Context(), service.InitiativeInput{Title: "Changed"}); err != nil {
				t.Fatal(err)
			}
			pass()

			var body map[string]json.RawMessage
			select {
			case raw := <-bodies:
				if err := json.Unmarshal(raw, &body); err != nil {
					t.Fatal(err)
				}
			default:
				t.Fatal("nothing was delivered")
			}
			want := []string{"created_at", "id", "kind", "payload", "project_id", "resource_id", "type", "version"}
			if hosted {
				want = append([]string{"actor"}, want...)
				if got := string(body["actor"]); got != `"alice"` {
					t.Errorf("actor = %s, want \"alice\"", got)
				}
			}
			if got := slices.Sorted(maps.Keys(body)); !slices.Equal(got, want) {
				t.Errorf("keys = %v, want %v", got, want)
			}
		})
	}
}
