package drift

import (
	"errors"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

func TestCheckRepository(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	if _, err := e.svc.AddRepository(ctx, service.RepositoryInput{Name: "api"}); err != nil {
		t.Fatal(err)
	}
	primary := e.proj.Repository.Name

	check := func(current, wantRepository string) {
		t.Helper()
		repo, err := CheckRepository(ctx, e.svc, e.mID, current)
		if err != nil || repo.Name != wantRepository {
			t.Errorf("CheckRepository(%q) = %q, %v, want %q", current, repo.Name, err, wantRepository)
		}
	}
	refused := func(current, want string) {
		t.Helper()
		_, err := CheckRepository(ctx, e.svc, e.mID, current)
		other, ok := errors.AsType[*OtherRepositoryError](err)
		if !ok || !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("CheckRepository(%q) = %v, want an OtherRepositoryError", current, err)
		}
		if got := other.Error(); got != want {
			t.Errorf("message = %q, want %q", got, want)
		}
	}
	const only = "; git commands work on the project's own work tree only"

	check(PrimaryRepository, primary)
	check(primary, primary)
	refused("api", `invalid input: M-1 belongs to repository "`+primary+`", which is not repository "api"`+only)

	name := "api"
	if _, err := e.svc.UpdateMilestone(ctx, e.mID, service.MilestonePatch{Repository: &name}); err != nil {
		t.Fatal(err)
	}
	check("api", "api")
	refused(PrimaryRepository, `invalid input: M-1 belongs to repository "api", which is not the project's primary repository`+only)
}
