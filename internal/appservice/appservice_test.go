package appservice_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

func load(t *testing.T, environ ...string) *config.Config {
	t.Helper()
	loaded, err := config.Load(config.Sources{Environ: environ})
	if err != nil {
		t.Fatal(err)
	}
	return loaded.Config
}

func TestOptionsComeFromTheConfiguration(t *testing.T) {
	t.Parallel()
	cfg := load(t, "RALPH_EMBEDDINGS__PROVIDER=none")
	cfg.Loop.StallThreshold = 7
	cfg.Search.Limit = 4
	cfg.TaskManager.Provider = config.TaskManagerNone
	cfg.TaskManager.CardKinds = []string{"task"}
	cfg.TaskManager.StoreID = "abc"
	cfg.TaskManager.Jira.CanceledStatus = "Cancelled"

	got := appservice.Options(cfg, nil)
	if got.StallThreshold != 7 || got.SearchLimit != 4 || got.StoreID != "abc" || got.CardProvider != "" ||
		got.CardCanceledStatus != "Cancelled" ||
		!slices.Equal(got.CardKinds, []string{"task"}) {
		t.Errorf("Options = %+v", got)
	}
	if got.Index == nil || got.Index.Embedder != nil || got.Index.Chunker.MaxChars != cfg.Embeddings.Chunk.MaxChars {
		t.Errorf("Index = %+v, want keyword only", got.Index)
	}
	if got.ProjectID != 0 || got.LoopGuard != nil || got.LoopScope != nil || got.TakenStoreIDs != nil {
		t.Errorf("Options = %+v, want nothing of a project or checkout", got)
	}

	cfg.TaskManager.Provider = "jira"
	if got := appservice.Options(cfg, nil); got.CardProvider != "jira" {
		t.Errorf("CardProvider = %q, want jira", got.CardProvider)
	}
}

func TestFactoryWithAnUnreachableEmbedder(t *testing.T) {
	t.Parallel()
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(down.Close)
	cfg := load(t, "RALPH_EMBEDDINGS__PROVIDER=ollama", "RALPH_EMBEDDINGS__OLLAMA__BASE_URL="+down.URL)

	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "server.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	p := domain.Project{Slug: "alpha", Name: "Alpha"}
	if err := st.CreateProject(t.Context(), &p); err != nil {
		t.Fatal(err)
	}
	f := appservice.NewFactory(st, cfg, nil)
	if _, err := f.Service(0, domain.Principal{}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("Service(0) = %v, want ErrInvalid", err)
	}
	svc, err := f.Service(p.ID, domain.Principal{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateInitiative(t.Context(), service.InitiativeInput{Title: "Words"}); err != nil {
		t.Fatalf("a write: %v", err)
	}
	if _, err := svc.Reindex(t.Context(), false, nil); !errors.Is(err, embed.ErrUnavailable) {
		t.Errorf("Reindex = %v, want embed.ErrUnavailable", err)
	}
	if _, err := svc.Search(t.Context(), service.SearchInput{Query: "words"}); err == nil {
		t.Error("Search succeeded without the embedder")
	}
}
