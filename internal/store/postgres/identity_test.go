package postgres

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/postgres/postgrestest"
)

func testAPIKey(principalID int64, prefix string) domain.APIKey {
	return domain.APIKey{PrincipalID: principalID, Name: "key", Prefix: prefix, Hash: strings.Repeat("a", 64)}
}

func testAdmin(t *testing.T, s *Store, name, prefix string) (domain.Principal, domain.APIKey) {
	t.Helper()
	p := domain.Principal{Name: name, Kind: domain.PrincipalAPIKey, Admin: true}
	if err := s.CreatePrincipal(t.Context(), &p); err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	k := testAPIKey(p.ID, prefix)
	if err := s.CreateAPIKey(t.Context(), &k); err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	return p, k
}

func TestTwoRemovalsOfTheLastAdminsCannotBothSucceed(t *testing.T) {
	t.Parallel()
	removals := map[string]func(ctx context.Context, a *identity.Admin) error{
		"demote": func(ctx context.Context, a *identity.Admin) error {
			_, err := a.SetAdmin(ctx, "second", false)
			return err
		},
		"disable": func(ctx context.Context, a *identity.Admin) error {
			_, err := a.SetDisabled(ctx, "second", true)
			return err
		},
		"revoke": func(ctx context.Context, a *identity.Admin) error {
			_, err := a.RevokeKey(ctx, "bbbbbbbb")
			return err
		},
	}
	for name, remove := range removals {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			first, dsn, schema := migratedStore(t)
			u, err := url.Parse(dsn)
			if err != nil {
				t.Fatalf("parsing %s", postgrestest.URLVar)
			}
			application := schema + "_b"
			q := u.Query()
			q.Set("application_name", application)
			u.RawQuery = q.Encode()
			second := openStore(t, u.String(), schema, WithLockTimeout(time.Minute))
			testAdmin(t, first, "first", "aaaaaaaa")
			testAdmin(t, first, "second", "bbbbbbbb")

			ctx := t.Context()
			a := identity.New(identity.Options{Store: first, KeepAdmin: true})
			b := identity.New(identity.Options{Store: second, KeepAdmin: true})
			done := make(chan error, 1)
			demote := false
			// The check runs inside the first removal's transaction, so the second
			// starts before the first has committed.
			_, err = a.UpdatePrincipal(ctx, "first", &demote, func(identity.Principal) error {
				go func() { done <- remove(ctx, b) }()
				waiting := `SELECT pid::text FROM pg_stat_activity WHERE application_name = '` + application +
					`' AND wait_event_type = 'Lock' AND wait_event = 'advisory'`
				tick := time.NewTicker(5 * time.Millisecond)
				defer tick.Stop()
				deadline := time.After(30 * time.Second)
				for len(postgrestest.Strings(t, dsn, waiting)) == 0 {
					select {
					case <-deadline:
						return errors.New("the second removal never waited for the first")
					case <-tick.C:
					}
				}
				return nil
			})
			if err != nil {
				t.Fatalf("the first removal: %v", err)
			}
			if err := <-done; !errors.Is(err, identity.ErrLastAdmin) {
				t.Errorf("the second removal: err = %v, want %v", err, identity.ErrLastAdmin)
			}
			n, err := first.CountUsableAdmins(ctx, time.Now())
			if err != nil || n != 1 {
				t.Errorf("usable admins = %d, %v, want 1", n, err)
			}
		})
	}
}

func TestIdentityRefusesAMissingAuthor(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	ctx := t.Context()
	project := testProject(t, s, "p").ID
	admin, k := testAdmin(t, s, "admin", "aaaaaaaa")
	missing := int64(999999)

	second := testAPIKey(admin.ID, "bbbbbbbb")
	second.CreatedBy = &missing
	if err := s.CreateAPIKey(ctx, &second); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("CreateAPIKey = %v, want ErrNotFound", err)
	}
	if err := s.RevokeAPIKey(ctx, k.ID, claimTime, &missing); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RevokeAPIKey = %v, want ErrNotFound", err)
	}
	g := domain.Grant{PrincipalID: admin.ID, ProjectID: project, Role: domain.RoleRead, CreatedBy: &missing}
	if err := s.SetGrant(ctx, &g); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SetGrant = %v, want ErrNotFound", err)
	}
	if n := count(t, s, `SELECT COUNT(*) FROM api_keys WHERE revoked_at IS NULL`); n != 1 {
		t.Errorf("%d unrevoked keys, want 1", n)
	}
	if n := count(t, s, `SELECT COUNT(*) FROM project_access`); n != 0 {
		t.Errorf("%d grants, want 0", n)
	}
}

func TestIdentityTextPostgresCannotHold(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	ctx := t.Context()
	admin, _ := testAdmin(t, s, "admin", "aaaaaaaa")
	err := s.InTx(ctx, func(tx store.Store) error {
		ids := tx.(*Store)
		for _, bad := range []string{"a\x00b", "a\xffb"} {
			if _, err := ids.GetPrincipalByName(ctx, bad); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("GetPrincipalByName(%q) = %v, want ErrNotFound", bad, err)
			}
			if _, err := ids.GetAPIKeyByPrefix(ctx, bad); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("GetAPIKeyByPrefix(%q) = %v, want ErrNotFound", bad, err)
			}
			k := testAPIKey(admin.ID, "bbbbbbbb")
			k.Name = bad
			if err := ids.CreateAPIKey(ctx, &k); !errors.Is(err, domain.ErrInvalid) {
				t.Errorf("CreateAPIKey named %q = %v, want ErrInvalid", bad, err)
			}
		}
		// The transaction is still usable.
		_, err := ids.GetPrincipal(ctx, admin.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestProjectDeleteRemovesItsGrantsOnly(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	ctx := t.Context()
	deleted, kept := testProject(t, s, "deleted").ID, testProject(t, s, "kept").ID
	admin, _ := testAdmin(t, s, "admin", "aaaaaaaa")
	for _, project := range []int64{deleted, kept} {
		g := domain.Grant{PrincipalID: admin.ID, ProjectID: project, Role: domain.RoleRead}
		if err := s.SetGrant(ctx, &g); err != nil {
			t.Fatal(err)
		}
	}
	contents, err := s.DeleteProject(ctx, deleted)
	if err != nil {
		t.Fatal(err)
	}
	if contents.Grants != 1 {
		t.Errorf("Grants = %d, want 1", contents.Grants)
	}
	grants, err := s.ListGrants(ctx, store.GrantFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(grants) != 1 || grants[0].ProjectID != kept {
		t.Errorf("grants = %+v, want only the one on project %d", grants, kept)
	}
	if n := count(t, s, `SELECT COUNT(*) FROM principals`) + count(t, s, `SELECT COUNT(*) FROM api_keys`); n != 2 {
		t.Errorf("%d principals and keys remain, want 2", n)
	}
}
