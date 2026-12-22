package api

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/store"
)

type adminChange struct{ name, method, target, body string }

// takingAway returns the changes that stop the principal being a usable admin,
// given that the key is its only usable one.
func takingAway(principal string, k domain.APIKey) []adminChange {
	return []adminChange{
		{"revoke", http.MethodPost, "/v1/keys/" + k.Prefix + "/revoke", ""},
		{"disable", http.MethodPost, "/v1/principals/" + principal + "/disable", ""},
		{"unset admin", http.MethodPatch, "/v1/principals/" + principal, `{"admin":false}`},
	}
}

func (f *identityFixture) usableAdmins() int {
	f.t.Helper()
	n, err := f.store.CountUsableAdmins(f.t.Context(), f.clock.Now())
	if err != nil {
		f.t.Fatal(err)
	}
	return n
}

// otherPrincipals adds principals that do not make a second usable admin.
func (f *identityFixture) otherPrincipals() {
	f.t.Helper()
	now := f.clock.Now()
	f.user("plain", false)
	keyless := domain.Principal{Name: "keyless", Kind: domain.PrincipalAPIKey, Admin: true}
	expired := domain.Principal{Name: "expired", Kind: domain.PrincipalAPIKey, Admin: true}
	revoked := domain.Principal{Name: "revoked", Kind: domain.PrincipalAPIKey, Admin: true}
	disabled := domain.Principal{Name: "disabled", Kind: domain.PrincipalAPIKey, Admin: true}
	for _, p := range []*domain.Principal{&keyless, &expired, &revoked, &disabled} {
		if err := f.store.CreatePrincipal(f.t.Context(), p); err != nil {
			f.t.Fatal(err)
		}
	}
	f.key(expired, &now)
	_, k := f.key(revoked, nil)
	f.revoke(k)
	f.key(disabled, nil)
	if err := f.store.SetPrincipalDisabled(f.t.Context(), disabled.ID, &now); err != nil {
		f.t.Fatal(err)
	}
}

func TestLastAdminIsKept(t *testing.T) {
	t.Parallel()
	for i, name := range []string{"revoke", "disable", "unset admin"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newIdentityFixture(t, nil)
			f.otherPrincipals()
			change := takingAway("root", f.rootKey)[i]

			f.log.Reset()
			detail := wantError(t, f.do(change.method, change.target, change.body), http.StatusConflict, codeLastAdmin)
			if want := identity.ErrLastAdmin.Error(); detail.Message != want {
				t.Errorf("message = %q, want %q", detail.Message, want)
			}
			for _, msg := range []string{"API key revoked", "principal disabled", "principal admin right changed"} {
				if lines := logLines(t, f.log, msg); len(lines) != 0 {
					t.Errorf("a refused change was logged: %v", lines)
				}
			}
			root := f.getPrincipal("root")
			keys := list[identity.Key](f, "/v1/principals/root/keys").Items
			if !root.Admin || root.DisabledAt != "" || keys[0].State != identity.KeyActive || keys[0].RevokedBy != "" {
				t.Errorf("changed all the same: %+v %+v", root, keys)
			}

			// A key with a time still to run counts.
			later := f.clock.Now().Add(time.Hour)
			other := domain.Principal{Name: "other", Kind: domain.PrincipalAPIKey, Admin: true}
			if err := f.store.CreatePrincipal(t.Context(), &other); err != nil {
				t.Fatal(err)
			}
			f.key(other, &later)
			if w := f.do(change.method, change.target, change.body); w.Code != http.StatusOK {
				t.Errorf("with another admin: %d %s", w.Code, w.Body)
			}
			if n := f.usableAdmins(); n != 1 {
				t.Errorf("%d usable admins, want 1", n)
			}
		})
	}
}

func TestChangesThatKeepAnAdmin(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	f.otherPrincipals()
	_, spare := f.key(f.root, nil)

	// The admin keeps a key, so one of two can go.
	decoded[identity.Key](t, f.do(http.MethodPost, "/v1/keys/"+spare.Prefix+"/revoke", ""), http.StatusOK)
	// Repeating it, or taking away what never counted, changes no admin.
	decoded[identity.Key](t, f.do(http.MethodPost, "/v1/keys/"+spare.Prefix+"/revoke", ""), http.StatusOK)
	for _, name := range []string{"keyless", "expired", "revoked", "disabled", "plain"} {
		decoded[identity.Principal](t, f.do(http.MethodPost, "/v1/principals/"+name+"/disable", ""), http.StatusOK)
		decoded[identity.Principal](t, f.do(http.MethodPatch, "/v1/principals/"+name, `{"admin":false}`), http.StatusOK)
	}
	for _, k := range list[identity.Key](f, "/v1/keys").Items {
		if k.Principal != "root" {
			decoded[identity.Key](t, f.do(http.MethodPost, "/v1/keys/"+k.Prefix+"/revoke", ""), http.StatusOK)
		}
	}
	// So do the changes that leave the last admin as it is.
	decoded[identity.Principal](t, f.do(http.MethodPatch, "/v1/principals/root", `{"admin":true}`), http.StatusOK)
	decoded[identity.Principal](t, f.do(http.MethodPost, "/v1/principals/root/enable", ""), http.StatusOK)
	if n := f.usableAdmins(); n != 1 {
		t.Errorf("%d usable admins, want 1", n)
	}
}

// heldIdentity holds authentication back until every request has arrived, so
// that all of them are let in before any of them changes anything.
type heldIdentity struct {
	store.IdentityStore
	arrived sync.WaitGroup
}

func (s *heldIdentity) GetPrincipal(ctx context.Context, id int64) (domain.Principal, error) {
	p, err := s.IdentityStore.GetPrincipal(ctx, id)
	s.arrived.Done()
	s.arrived.Wait()
	return p, err
}

func TestConcurrentChangesKeepOneAdmin(t *testing.T) {
	t.Parallel()
	for i, name := range []string{"revoke", "disable", "unset admin"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			held := &heldIdentity{}
			f := newIdentityFixture(t, func(st store.IdentityStore) store.IdentityStore {
				held.IdentityStore = st
				return held
			})
			other := domain.Principal{Name: "other", Kind: domain.PrincipalAPIKey, Admin: true}
			if err := f.store.CreatePrincipal(t.Context(), &other); err != nil {
				t.Fatal(err)
			}
			otherSecret, otherKey := f.key(other, nil)
			requests := []struct {
				as     string
				change adminChange
			}{
				{f.rootSecret, takingAway("other", otherKey)[i]},
				{otherSecret, takingAway("root", f.rootKey)[i]},
			}

			held.arrived.Add(len(requests))
			codes := make([]int, len(requests))
			var wg sync.WaitGroup
			for n, r := range requests {
				wg.Go(func() {
					codes[n] = f.send(r.as, r.change.method, r.change.target, r.change.body).Code
				})
			}
			wg.Wait()

			slices.Sort(codes)
			if want := []int{http.StatusOK, http.StatusConflict}; !slices.Equal(codes, want) {
				t.Errorf("statuses = %v, want %v", codes, want)
			}
			if n := f.usableAdmins(); n != 1 {
				t.Errorf("%d usable admins, want 1", n)
			}
		})
	}
}
