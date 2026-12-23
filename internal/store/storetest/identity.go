package storetest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

// identityGroup is not in the registry: store.IdentityStore is optional.
var identityGroup = group{"identity", identityCases}

// RunIdentity runs the identity group against stores from f, each of which must
// also implement store.IdentityStore.
func RunIdentity(t *testing.T, f Factory) {
	t.Helper()
	runGroup(t, f, identityGroup)
}

var identityTime = time.Date(2030, 9, 10, 11, 12, 13, 123456789, time.UTC)

const (
	missingID = 999999
	// keyShaped looks like a whole key, which no error may repeat.
	keyShaped = "ralph_abcdefgh_abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrst"
)

func identityOf(t *testing.T, st store.Store) store.IdentityStore {
	t.Helper()
	ids, err := asIdentity(st)
	noErr(t, "identity store", err)
	return ids
}

// asIdentity returns an error, not a test failure, for use inside InTx.
func asIdentity(st store.Store) (store.IdentityStore, error) {
	ids, ok := st.(store.IdentityStore)
	if !ok {
		return nil, fmt.Errorf("%T does not implement store.IdentityStore", st)
	}
	return ids, nil
}

func principalValue() domain.Principal {
	return domain.Principal{Name: unique("principal"), Kind: domain.PrincipalAPIKey}
}

func keyValue(principalID int64) domain.APIKey {
	const alphabet = "abcdefghijklmnopqrstuvwxyz234567"
	n := sequence.Add(1)
	prefix := make([]byte, 8)
	for i, rest := len(prefix)-1, n; i >= 0; i, rest = i-1, rest/int64(len(alphabet)) {
		prefix[i] = alphabet[rest%int64(len(alphabet))]
	}
	return domain.APIKey{
		PrincipalID: principalID,
		Name:        unique("key"),
		Prefix:      string(prefix),
		Hash:        fmt.Sprintf("%064x", n),
	}
}

func newPrincipal(t *testing.T, ids store.IdentityStore, admin bool) domain.Principal {
	t.Helper()
	p := principalValue()
	p.Admin = admin
	noErr(t, "CreatePrincipal", ids.CreatePrincipal(t.Context(), &p))
	return p
}

func newKey(t *testing.T, ids store.IdentityStore, principalID int64) domain.APIKey {
	t.Helper()
	k := keyValue(principalID)
	noErr(t, "CreateAPIKey", ids.CreateAPIKey(t.Context(), &k))
	return k
}

func setGrant(t *testing.T, ids store.IdentityStore, principalID, projectID int64, role domain.Role) domain.Grant {
	t.Helper()
	g := domain.Grant{PrincipalID: principalID, ProjectID: projectID, Role: role}
	noErr(t, "SetGrant", ids.SetGrant(t.Context(), &g))
	return g
}

func getPrincipal(t *testing.T, ids store.IdentityStore, id int64) domain.Principal {
	t.Helper()
	p, err := ids.GetPrincipal(t.Context(), id)
	noErr(t, "GetPrincipal", err)
	return p
}

func getKey(t *testing.T, ids store.IdentityStore, prefix string) domain.APIKey {
	t.Helper()
	k, err := ids.GetAPIKeyByPrefix(t.Context(), prefix)
	noErr(t, "GetAPIKeyByPrefix", err)
	return k
}

func getGrant(t *testing.T, ids store.IdentityStore, principalID, projectID int64) domain.Grant {
	t.Helper()
	g, err := ids.GetGrant(t.Context(), principalID, projectID)
	noErr(t, "GetGrant", err)
	return g
}

func wantPrincipals(t *testing.T, ids store.IdentityStore, want ...int64) {
	t.Helper()
	list, err := ids.ListPrincipals(t.Context())
	noErr(t, "ListPrincipals", err)
	if list == nil {
		t.Fatal("ListPrincipals returned nil, want a non-nil slice")
	}
	wantIDs(t, "principal IDs", idsOf(list, func(p domain.Principal) int64 { return p.ID }), want)
}

func wantKeys(t *testing.T, ids store.IdentityStore, principalID int64, want ...int64) {
	t.Helper()
	list, err := ids.ListAPIKeys(t.Context(), principalID)
	noErr(t, "ListAPIKeys", err)
	if list == nil {
		t.Fatal("ListAPIKeys returned nil, want a non-nil slice")
	}
	wantIDs(t, "key IDs", idsOf(list, func(k domain.APIKey) int64 { return k.ID }), want)
}

func wantGrants(t *testing.T, ids store.IdentityStore, f store.GrantFilter, want ...domain.Grant) {
	t.Helper()
	list, err := ids.ListGrants(t.Context(), f)
	noErr(t, "ListGrants", err)
	if list == nil {
		t.Fatal("ListGrants returned nil, want a non-nil slice")
	}
	if len(list) != len(want) {
		t.Fatalf("ListGrants(%+v) = %+v, want %+v", f, list, want)
	}
	for i := range want {
		sameValue(t, fmt.Sprintf("ListGrants(%+v)[%d]", f, i), list[i], want[i])
	}
}

func wantAdmins(t *testing.T, ids store.IdentityStore, now time.Time, want int) {
	t.Helper()
	got, err := ids.CountUsableAdmins(t.Context(), now)
	noErr(t, "CountUsableAdmins", err)
	if got != want {
		t.Fatalf("CountUsableAdmins(%v) = %d, want %d", now, got, want)
	}
}

func wantUnquoted(t *testing.T, label string, err, target error) {
	t.Helper()
	wantErr(t, label, err, target)
	if strings.Contains(err.Error(), keyShaped) {
		t.Fatalf("%s: the error quotes the value passed in", label)
	}
}

var identityCases = []Case{
	{
		Name:   "principal-create-assigns-identity-and-stores-every-field",
		Covers: []string{"CreatePrincipal", "GetPrincipal", "GetPrincipalByName"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			admin := newPrincipal(t, ids, true)
			plain := principalValue()
			plain.Name = "0" + strings.Repeat("a._-", 15) + "abc"
			noErr(t, "CreatePrincipal with a 64-character name", ids.CreatePrincipal(t.Context(), &plain))
			if admin.ID <= 0 || plain.ID <= admin.ID {
				t.Fatalf("IDs = %d, %d, want ascending positive IDs", admin.ID, plain.ID)
			}
			if admin.CreatedAt.IsZero() || admin.CreatedAt.Location() != time.UTC {
				t.Fatalf("CreatedAt = %v, want a UTC time from the store clock", admin.CreatedAt)
			}
			for _, want := range []domain.Principal{admin, plain} {
				sameValue(t, "principal by ID", getPrincipal(t, ids, want.ID), want)
				got, err := ids.GetPrincipalByName(t.Context(), want.Name)
				noErr(t, "GetPrincipalByName", err)
				sameValue(t, "principal by name", got, want)
			}
		},
	},
	{
		Name:   "principal-create-starts-enabled",
		Covers: []string{"CreatePrincipal", "GetPrincipal"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			p := principalValue()
			at := identityTime
			p.DisabledAt = &at
			noErr(t, "CreatePrincipal", ids.CreatePrincipal(t.Context(), &p))
			if p.DisabledAt != nil {
				t.Fatalf("DisabledAt = %v after a create, want nil", p.DisabledAt)
			}
			sameValue(t, "principal", getPrincipal(t, ids, p.ID), p)
		},
	},
	{
		Name:   "principal-create-refuses-invalid-values",
		Covers: []string{"CreatePrincipal", "ListPrincipals"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			invalid := map[string]func(*domain.Principal){
				"empty name":      func(p *domain.Principal) { p.Name = "" },
				"upper-case name": func(p *domain.Principal) { p.Name = "Alice" },
				"leading dash":    func(p *domain.Principal) { p.Name = "-alice" },
				"name with space": func(p *domain.Principal) { p.Name = "a b" },
				"name too long":   func(p *domain.Principal) { p.Name = strings.Repeat("a", 65) },
				"empty kind":      func(p *domain.Principal) { p.Kind = "" },
				"unknown kind":    func(p *domain.Principal) { p.Kind = "password" },
			}
			for label, mutate := range invalid {
				p := principalValue()
				mutate(&p)
				wantErr(t, "CreatePrincipal with "+label, ids.CreatePrincipal(t.Context(), &p), domain.ErrInvalid)
				if p.ID != 0 {
					t.Errorf("%s: ID = %d after a failed create, want 0", label, p.ID)
				}
			}
			wantPrincipals(t, ids)
		},
	},
	{
		Name:   "principal-create-refuses-a-duplicate-name",
		Covers: []string{"CreatePrincipal", "ListPrincipals"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			first := newPrincipal(t, ids, false)
			dup := principalValue()
			dup.Name, dup.Admin = first.Name, true
			wantErr(t, "CreatePrincipal", ids.CreatePrincipal(t.Context(), &dup), store.ErrConflict)
			wantPrincipals(t, ids, first.ID)
			sameValue(t, "first principal", getPrincipal(t, ids, first.ID), first)
		},
	},
	{
		Name:   "get-missing-principal-is-not-found",
		Covers: []string{"GetPrincipal", "GetPrincipalByName"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			_, err := ids.GetPrincipal(t.Context(), missingID)
			wantErr(t, "GetPrincipal", err, store.ErrNotFound)
			_, err = ids.GetPrincipalByName(t.Context(), "nobody")
			wantErr(t, "GetPrincipalByName", err, store.ErrNotFound)
		},
	},
	{
		Name:   "principals-list-in-ascending-id-order",
		Covers: []string{"ListPrincipals", "CreatePrincipal"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			wantPrincipals(t, ids)
			var want []int64
			for _, name := range []string{"charlie", "alpha", "bravo"} {
				p := principalValue()
				p.Name = name
				noErr(t, "CreatePrincipal", ids.CreatePrincipal(t.Context(), &p))
				want = append(want, p.ID)
			}
			wantPrincipals(t, ids, want...)
		},
	},
	{
		Name:   "set-admin-changes-only-the-flag",
		Covers: []string{"SetPrincipalAdmin", "GetPrincipal"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			p, other := newPrincipal(t, ids, false), newPrincipal(t, ids, false)
			for _, admin := range []bool{true, true, false} {
				noErr(t, "SetPrincipalAdmin", ids.SetPrincipalAdmin(t.Context(), p.ID, admin))
				p.Admin = admin
				sameValue(t, "principal", getPrincipal(t, ids, p.ID), p)
				sameValue(t, "other principal", getPrincipal(t, ids, other.ID), other)
			}
		},
	},
	{
		Name:   "set-disabled-disables-and-enables",
		Covers: []string{"SetPrincipalDisabled", "GetPrincipal"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			p, other := newPrincipal(t, ids, true), newPrincipal(t, ids, true)
			local := identityTime.In(time.FixedZone("east", 5*60*60))
			later := identityTime.Add(time.Hour)
			for _, at := range []*time.Time{&local, &later, nil} {
				noErr(t, "SetPrincipalDisabled", ids.SetPrincipalDisabled(t.Context(), p.ID, at))
				p.DisabledAt = nil
				if at != nil {
					utc := at.UTC()
					p.DisabledAt = &utc
				}
				sameValue(t, "principal", getPrincipal(t, ids, p.ID), p)
				sameValue(t, "other principal", getPrincipal(t, ids, other.ID), other)
			}
		},
	},
	{
		Name:   "set-disabled-refuses-a-zero-time",
		Covers: []string{"SetPrincipalDisabled", "GetPrincipal"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			p := newPrincipal(t, ids, false)
			wantErr(t, "SetPrincipalDisabled", ids.SetPrincipalDisabled(t.Context(), p.ID, &time.Time{}), domain.ErrInvalid)
			sameValue(t, "principal", getPrincipal(t, ids, p.ID), p)
		},
	},
	{
		Name:   "setters-on-a-missing-principal-are-not-found",
		Covers: []string{"SetPrincipalAdmin", "SetPrincipalDisabled"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			at := identityTime
			wantErr(t, "SetPrincipalAdmin", ids.SetPrincipalAdmin(t.Context(), missingID, true), store.ErrNotFound)
			wantErr(t, "SetPrincipalDisabled", ids.SetPrincipalDisabled(t.Context(), missingID, &at), store.ErrNotFound)
			wantErr(t, "SetPrincipalDisabled to enable", ids.SetPrincipalDisabled(t.Context(), missingID, nil), store.ErrNotFound)
		},
	},
	{
		Name:   "key-create-assigns-identity-and-stores-every-field",
		Covers: []string{"CreateAPIKey", "GetAPIKeyByPrefix"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			creator, owner := newPrincipal(t, ids, true), newPrincipal(t, ids, false)
			full := keyValue(owner.ID)
			expires := identityTime.In(time.FixedZone("west", -3*60*60))
			full.CreatedBy, full.ExpiresAt = ptr(creator.ID), &expires
			noErr(t, "CreateAPIKey", ids.CreateAPIKey(t.Context(), &full))
			bare := newKey(t, ids, owner.ID)
			if full.ID <= 0 || bare.ID <= full.ID {
				t.Fatalf("IDs = %d, %d, want ascending positive IDs", full.ID, bare.ID)
			}
			if full.CreatedAt.IsZero() || full.CreatedAt.Location() != time.UTC {
				t.Fatalf("CreatedAt = %v, want a UTC time from the store clock", full.CreatedAt)
			}
			utc := identityTime
			full.ExpiresAt = &utc
			sameValue(t, "key with every field", getKey(t, ids, full.Prefix), full)
			sameValue(t, "key without optional fields", getKey(t, ids, bare.Prefix), bare)
		},
	},
	{
		Name:   "key-create-starts-unrevoked-and-unused",
		Covers: []string{"CreateAPIKey", "GetAPIKeyByPrefix"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			p := newPrincipal(t, ids, false)
			k := keyValue(p.ID)
			at := identityTime
			k.RevokedAt, k.RevokedBy, k.LastUsedAt = &at, ptr(p.ID), &at
			noErr(t, "CreateAPIKey", ids.CreateAPIKey(t.Context(), &k))
			if k.RevokedAt != nil || k.RevokedBy != nil || k.LastUsedAt != nil {
				t.Fatalf("after a create RevokedAt = %v, RevokedBy = %v, LastUsedAt = %v, want nil", k.RevokedAt, k.RevokedBy, k.LastUsedAt)
			}
			sameValue(t, "key", getKey(t, ids, k.Prefix), k)
		},
	},
	{
		Name:   "key-create-refuses-invalid-values",
		Covers: []string{"CreateAPIKey", "ListAPIKeys"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			p := newPrincipal(t, ids, false)
			invalid := map[string]func(*domain.APIKey){
				"blank name":        func(k *domain.APIKey) { k.Name = "  " },
				"short prefix":      func(k *domain.APIKey) { k.Prefix = "abc" },
				"upper-case hash":   func(k *domain.APIKey) { k.Hash = strings.Repeat("A", 64) },
				"empty hash":        func(k *domain.APIKey) { k.Hash = "" },
				"a key as prefix":   func(k *domain.APIKey) { k.Prefix = keyShaped },
				"a key as hash":     func(k *domain.APIKey) { k.Hash = keyShaped },
				"prefix not base32": func(k *domain.APIKey) { k.Prefix = "abcdefg1" },
			}
			for label, mutate := range invalid {
				k := keyValue(p.ID)
				mutate(&k)
				wantUnquoted(t, "CreateAPIKey with "+label, ids.CreateAPIKey(t.Context(), &k), domain.ErrInvalid)
				if k.ID != 0 {
					t.Errorf("%s: ID = %d after a failed create, want 0", label, k.ID)
				}
			}
			wantKeys(t, ids, 0)
		},
	},
	{
		Name:   "key-create-refuses-a-duplicate-prefix",
		Covers: []string{"CreateAPIKey", "ListAPIKeys"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			a, b := newPrincipal(t, ids, false), newPrincipal(t, ids, false)
			first := newKey(t, ids, a.ID)
			for _, owner := range []int64{a.ID, b.ID} {
				dup := keyValue(owner)
				dup.Prefix = first.Prefix
				wantErr(t, "CreateAPIKey", ids.CreateAPIKey(t.Context(), &dup), store.ErrConflict)
			}
			sameName := keyValue(a.ID)
			sameName.Name = first.Name
			noErr(t, "CreateAPIKey with a used name", ids.CreateAPIKey(t.Context(), &sameName))
			wantKeys(t, ids, 0, first.ID, sameName.ID)
		},
	},
	{
		Name:   "key-create-for-a-missing-principal-is-not-found",
		Covers: []string{"CreateAPIKey", "ListAPIKeys"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			k := keyValue(missingID)
			wantErr(t, "CreateAPIKey", ids.CreateAPIKey(t.Context(), &k), store.ErrNotFound)
			wantKeys(t, ids, 0)
		},
	},
	{
		Name:   "get-key-by-an-unknown-prefix-is-not-found",
		Covers: []string{"GetAPIKeyByPrefix"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			newKey(t, ids, newPrincipal(t, ids, false).ID)
			_, err := ids.GetAPIKeyByPrefix(t.Context(), "zzzzzzzz")
			wantErr(t, "GetAPIKeyByPrefix", err, store.ErrNotFound)
			_, err = ids.GetAPIKeyByPrefix(t.Context(), keyShaped)
			wantUnquoted(t, "GetAPIKeyByPrefix with a whole key", err, store.ErrNotFound)
		},
	},
	{
		Name:   "keys-list-by-principal-or-all-in-ascending-id-order",
		Covers: []string{"ListAPIKeys", "CreateAPIKey"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			a, b := newPrincipal(t, ids, false), newPrincipal(t, ids, false)
			wantKeys(t, ids, 0)
			wantKeys(t, ids, a.ID)
			a1, b1, a2 := newKey(t, ids, a.ID), newKey(t, ids, b.ID), newKey(t, ids, a.ID)
			wantKeys(t, ids, 0, a1.ID, b1.ID, a2.ID)
			wantKeys(t, ids, a.ID, a1.ID, a2.ID)
			wantKeys(t, ids, b.ID, b1.ID)
			wantKeys(t, ids, missingID)
			list, err := ids.ListAPIKeys(t.Context(), b.ID)
			noErr(t, "ListAPIKeys", err)
			sameValue(t, "listed key", list[0], b1)
		},
	},
	{
		Name:   "revoke-records-the-time-and-author",
		Covers: []string{"RevokeAPIKey", "GetAPIKeyByPrefix", "ListAPIKeys"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			admin, p := newPrincipal(t, ids, true), newPrincipal(t, ids, false)
			k, other := newKey(t, ids, p.ID), newKey(t, ids, p.ID)
			noErr(t, "RevokeAPIKey", ids.RevokeAPIKey(t.Context(), k.ID, identityTime.In(time.FixedZone("east", 60*60)), ptr(admin.ID)))
			at := identityTime
			k.RevokedAt, k.RevokedBy = &at, ptr(admin.ID)
			sameValue(t, "revoked key", getKey(t, ids, k.Prefix), k)
			sameValue(t, "other key", getKey(t, ids, other.Prefix), other)
			wantKeys(t, ids, p.ID, k.ID, other.ID)
		},
	},
	{
		Name:   "revoking-twice-keeps-the-first-time-and-author",
		Covers: []string{"RevokeAPIKey", "GetAPIKeyByPrefix"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			admin, p := newPrincipal(t, ids, true), newPrincipal(t, ids, false)
			later := identityTime.Add(time.Hour)
			for _, c := range []struct{ first, second *int64 }{
				{ptr(admin.ID), nil},
				{nil, ptr(admin.ID)},
				{ptr(admin.ID), ptr(p.ID)},
			} {
				k := newKey(t, ids, p.ID)
				noErr(t, "RevokeAPIKey", ids.RevokeAPIKey(t.Context(), k.ID, identityTime, c.first))
				noErr(t, "RevokeAPIKey again", ids.RevokeAPIKey(t.Context(), k.ID, later, c.second))
				at := identityTime
				k.RevokedAt, k.RevokedBy = &at, c.first
				sameValue(t, "key", getKey(t, ids, k.Prefix), k)
			}
		},
	},
	{
		Name:   "touch-records-the-last-use",
		Covers: []string{"TouchAPIKey", "GetAPIKeyByPrefix"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			p := newPrincipal(t, ids, false)
			k, other := newKey(t, ids, p.ID), newKey(t, ids, p.ID)
			for _, at := range []time.Time{identityTime, identityTime.Add(time.Minute)} {
				noErr(t, "TouchAPIKey", ids.TouchAPIKey(t.Context(), k.ID, at.In(time.FixedZone("east", 60*60))))
				k.LastUsedAt = &at
				sameValue(t, "touched key", getKey(t, ids, k.Prefix), k)
				sameValue(t, "other key", getKey(t, ids, other.Prefix), other)
			}
		},
	},
	{
		Name:   "revoke-and-touch-refuse-a-zero-time",
		Covers: []string{"RevokeAPIKey", "TouchAPIKey", "GetAPIKeyByPrefix"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			k := newKey(t, ids, newPrincipal(t, ids, false).ID)
			wantErr(t, "RevokeAPIKey", ids.RevokeAPIKey(t.Context(), k.ID, time.Time{}, nil), domain.ErrInvalid)
			wantErr(t, "TouchAPIKey", ids.TouchAPIKey(t.Context(), k.ID, time.Time{}), domain.ErrInvalid)
			sameValue(t, "key", getKey(t, ids, k.Prefix), k)
		},
	},
	{
		Name:   "revoke-and-touch-of-a-missing-key-are-not-found",
		Covers: []string{"RevokeAPIKey", "TouchAPIKey"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			wantErr(t, "RevokeAPIKey", ids.RevokeAPIKey(t.Context(), missingID, identityTime, nil), store.ErrNotFound)
			wantErr(t, "TouchAPIKey", ids.TouchAPIKey(t.Context(), missingID, identityTime), store.ErrNotFound)
		},
	},
	{
		Name:   "set-grant-creates-a-grant-that-get-reads",
		Covers: []string{"SetGrant", "GetGrant"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			admin, p := newPrincipal(t, ids, true), newPrincipal(t, ids, false)
			first, second := newProject(t, st), newProject(t, st)
			g := domain.Grant{PrincipalID: p.ID, ProjectID: first.ID, Role: domain.RoleRead, CreatedBy: ptr(admin.ID)}
			noErr(t, "SetGrant", ids.SetGrant(t.Context(), &g))
			if g.CreatedAt.IsZero() || g.CreatedAt.Location() != time.UTC {
				t.Fatalf("CreatedAt = %v, want a UTC time from the store clock", g.CreatedAt)
			}
			fromCLI := setGrant(t, ids, p.ID, second.ID, domain.RoleWrite)
			sameValue(t, "grant", getGrant(t, ids, p.ID, first.ID), g)
			sameValue(t, "grant without an author", getGrant(t, ids, p.ID, second.ID), fromCLI)
		},
	},
	{
		Name:   "set-grant-changes-only-the-role-of-an-existing-grant",
		Covers: []string{"SetGrant", "GetGrant", "ListGrants"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			admin, p, other := newPrincipal(t, ids, true), newPrincipal(t, ids, false), newPrincipal(t, ids, false)
			project := newProject(t, st)
			want := domain.Grant{PrincipalID: p.ID, ProjectID: project.ID, Role: domain.RoleRead, CreatedBy: ptr(admin.ID)}
			noErr(t, "SetGrant", ids.SetGrant(t.Context(), &want))
			untouched := setGrant(t, ids, other.ID, project.ID, domain.RoleRead)
			for _, role := range []domain.Role{domain.RoleWrite, domain.RoleWrite, domain.RoleRead} {
				change := domain.Grant{PrincipalID: p.ID, ProjectID: project.ID, Role: role, CreatedBy: ptr(other.ID)}
				noErr(t, "SetGrant", ids.SetGrant(t.Context(), &change))
				want.Role = role
				sameValue(t, "struct passed in", change, want)
				sameValue(t, "stored grant", getGrant(t, ids, p.ID, project.ID), want)
				wantGrants(t, ids, store.GrantFilter{}, want, untouched)
			}
		},
	},
	{
		Name:   "set-grant-refuses-an-invalid-role",
		Covers: []string{"SetGrant", "GetGrant", "ListGrants"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			p := newPrincipal(t, ids, false)
			held, empty := newProject(t, st), newProject(t, st)
			want := setGrant(t, ids, p.ID, held.ID, domain.RoleRead)
			for _, role := range []domain.Role{"", "admin", "Write"} {
				for _, projectID := range []int64{held.ID, empty.ID} {
					g := domain.Grant{PrincipalID: p.ID, ProjectID: projectID, Role: role}
					wantErr(t, fmt.Sprintf("SetGrant %q", role), ids.SetGrant(t.Context(), &g), domain.ErrInvalid)
				}
			}
			wantGrants(t, ids, store.GrantFilter{}, want)
		},
	},
	{
		Name:   "set-grant-for-a-missing-principal-or-project-is-not-found",
		Covers: []string{"SetGrant", "ListGrants"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			p, project := newPrincipal(t, ids, false), newProject(t, st)
			for label, g := range map[string]domain.Grant{
				"missing principal": {PrincipalID: missingID, ProjectID: project.ID, Role: domain.RoleRead},
				"missing project":   {PrincipalID: p.ID, ProjectID: missingID, Role: domain.RoleRead},
			} {
				wantErr(t, "SetGrant with a "+label, ids.SetGrant(t.Context(), &g), store.ErrNotFound)
			}
			wantGrants(t, ids, store.GrantFilter{})
		},
	},
	{
		Name:   "get-and-delete-of-a-missing-grant-are-not-found",
		Covers: []string{"GetGrant", "DeleteGrant"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			p, project := newPrincipal(t, ids, false), newProject(t, st)
			for label, c := range map[string]struct{ principalID, projectID int64 }{
				"no grant":          {p.ID, project.ID},
				"missing principal": {missingID, project.ID},
				"missing project":   {p.ID, missingID},
			} {
				_, err := ids.GetGrant(t.Context(), c.principalID, c.projectID)
				wantErr(t, "GetGrant with "+label, err, store.ErrNotFound)
				wantErr(t, "DeleteGrant with "+label, ids.DeleteGrant(t.Context(), c.principalID, c.projectID), store.ErrNotFound)
			}
		},
	},
	{
		Name:   "delete-grant-removes-only-that-grant",
		Covers: []string{"DeleteGrant", "GetGrant", "ListGrants", "SetGrant"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			a, b := newPrincipal(t, ids, false), newPrincipal(t, ids, false)
			first, second := newProject(t, st), newProject(t, st)
			setGrant(t, ids, a.ID, first.ID, domain.RoleWrite)
			sameProject := setGrant(t, ids, b.ID, first.ID, domain.RoleRead)
			samePrincipal := setGrant(t, ids, a.ID, second.ID, domain.RoleRead)
			noErr(t, "DeleteGrant", ids.DeleteGrant(t.Context(), a.ID, first.ID))
			_, err := ids.GetGrant(t.Context(), a.ID, first.ID)
			wantErr(t, "GetGrant", err, store.ErrNotFound)
			wantErr(t, "DeleteGrant again", ids.DeleteGrant(t.Context(), a.ID, first.ID), store.ErrNotFound)
			wantGrants(t, ids, store.GrantFilter{}, samePrincipal, sameProject)
			again := setGrant(t, ids, a.ID, first.ID, domain.RoleRead)
			sameValue(t, "grant set again", getGrant(t, ids, a.ID, first.ID), again)
		},
	},
	{
		Name:   "grants-list-by-principal-and-project-in-order",
		Covers: []string{"ListGrants", "SetGrant"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			a, b := newPrincipal(t, ids, false), newPrincipal(t, ids, false)
			first, second := newProject(t, st), newProject(t, st)
			wantGrants(t, ids, store.GrantFilter{})
			b2 := setGrant(t, ids, b.ID, second.ID, domain.RoleRead)
			a2 := setGrant(t, ids, a.ID, second.ID, domain.RoleWrite)
			b1 := setGrant(t, ids, b.ID, first.ID, domain.RoleWrite)
			a1 := setGrant(t, ids, a.ID, first.ID, domain.RoleRead)
			wantGrants(t, ids, store.GrantFilter{}, a1, a2, b1, b2)
			wantGrants(t, ids, store.GrantFilter{PrincipalID: b.ID}, b1, b2)
			wantGrants(t, ids, store.GrantFilter{ProjectID: second.ID}, a2, b2)
			wantGrants(t, ids, store.GrantFilter{PrincipalID: b.ID, ProjectID: first.ID}, b1)
			wantGrants(t, ids, store.GrantFilter{PrincipalID: missingID})
			wantGrants(t, ids, store.GrantFilter{ProjectID: missingID})
		},
	},
	{
		Name:   "usable-admins-are-principals-not-keys",
		Covers: []string{"CountUsableAdmins", "CreateAPIKey"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			wantAdmins(t, ids, identityTime, 0)
			first := newPrincipal(t, ids, true)
			wantAdmins(t, ids, identityTime, 0)
			newKey(t, ids, first.ID)
			newKey(t, ids, first.ID)
			wantAdmins(t, ids, identityTime, 1)
			newKey(t, ids, newPrincipal(t, ids, true).ID)
			wantAdmins(t, ids, identityTime, 2)
		},
	},
	{
		Name:   "usable-admins-exclude-non-admins",
		Covers: []string{"CountUsableAdmins", "SetPrincipalAdmin"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			p := newPrincipal(t, ids, false)
			newKey(t, ids, p.ID)
			wantAdmins(t, ids, identityTime, 0)
			noErr(t, "SetPrincipalAdmin", ids.SetPrincipalAdmin(t.Context(), p.ID, true))
			wantAdmins(t, ids, identityTime, 1)
			noErr(t, "SetPrincipalAdmin", ids.SetPrincipalAdmin(t.Context(), p.ID, false))
			wantAdmins(t, ids, identityTime, 0)
		},
	},
	{
		Name:   "usable-admins-exclude-disabled-principals",
		Covers: []string{"CountUsableAdmins", "SetPrincipalDisabled"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			p, other := newPrincipal(t, ids, true), newPrincipal(t, ids, true)
			newKey(t, ids, p.ID)
			newKey(t, ids, other.ID)
			// Disabled means a time is set, even one after now.
			for _, at := range []time.Time{identityTime.Add(-time.Hour), identityTime.Add(time.Hour)} {
				noErr(t, "SetPrincipalDisabled", ids.SetPrincipalDisabled(t.Context(), p.ID, &at))
				wantAdmins(t, ids, identityTime, 1)
			}
			noErr(t, "SetPrincipalDisabled", ids.SetPrincipalDisabled(t.Context(), p.ID, nil))
			wantAdmins(t, ids, identityTime, 2)
		},
	},
	{
		Name:   "usable-admins-exclude-revoked-keys",
		Covers: []string{"CountUsableAdmins", "RevokeAPIKey"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			p := newPrincipal(t, ids, true)
			first, second := newKey(t, ids, p.ID), newKey(t, ids, p.ID)
			noErr(t, "RevokeAPIKey", ids.RevokeAPIKey(t.Context(), first.ID, identityTime.Add(-time.Hour), nil))
			wantAdmins(t, ids, identityTime, 1)
			// Revoked means a time is set, even one after now.
			noErr(t, "RevokeAPIKey", ids.RevokeAPIKey(t.Context(), second.ID, identityTime.Add(time.Hour), nil))
			wantAdmins(t, ids, identityTime, 0)
		},
	},
	{
		Name:   "usable-admins-exclude-expired-keys",
		Covers: []string{"CountUsableAdmins", "CreateAPIKey", "RevokeAPIKey"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			p := newPrincipal(t, ids, true)
			// Whole and fractional seconds: their text forms do not sort by time.
			second := identityTime.Truncate(time.Second)
			half := second.Add(500 * time.Millisecond)
			for _, expires := range []time.Time{second, half, identityTime} {
				k := keyValue(p.ID)
				k.ExpiresAt = &expires
				noErr(t, "CreateAPIKey", ids.CreateAPIKey(t.Context(), &k))
				for _, before := range []time.Duration{time.Hour, 100 * time.Millisecond, time.Nanosecond} {
					wantAdmins(t, ids, expires.Add(-before), 1)
				}
				for _, after := range []time.Duration{0, time.Nanosecond, 500 * time.Millisecond, time.Hour} {
					wantAdmins(t, ids, expires.Add(after), 0)
				}
				zone := time.FixedZone("east", 5*60*60)
				wantAdmins(t, ids, expires.Add(-time.Minute).In(zone), 1)
				wantAdmins(t, ids, expires.Add(time.Minute).In(zone), 0)
				noErr(t, "RevokeAPIKey", ids.RevokeAPIKey(t.Context(), k.ID, identityTime, nil))
			}
			newKey(t, ids, p.ID)
			wantAdmins(t, ids, identityTime.AddDate(100, 0, 0), 1)
		},
	},
	{
		Name: "a-transaction-commits-identity-writes",
		Covers: []string{"CreatePrincipal", "CreateAPIKey", "SetGrant", "GetPrincipal",
			"GetAPIKeyByPrefix", "GetGrant"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			project := newProject(t, st)
			p := principalValue()
			var k domain.APIKey
			var g domain.Grant
			noErr(t, "InTx", st.InTx(t.Context(), func(tx store.Store) error {
				txIDs, err := asIdentity(tx)
				if err != nil {
					return err
				}
				if err := txIDs.CreatePrincipal(t.Context(), &p); err != nil {
					return err
				}
				k = keyValue(p.ID)
				if err := txIDs.CreateAPIKey(t.Context(), &k); err != nil {
					return err
				}
				g = domain.Grant{PrincipalID: p.ID, ProjectID: project.ID, Role: domain.RoleWrite}
				return txIDs.SetGrant(t.Context(), &g)
			}))
			sameValue(t, "principal", getPrincipal(t, ids, p.ID), p)
			sameValue(t, "key", getKey(t, ids, k.Prefix), k)
			sameValue(t, "grant", getGrant(t, ids, p.ID, project.ID), g)
		},
	},
	{
		Name:   "a-nested-transaction-reads-its-own-identity-writes",
		Covers: []string{"CreatePrincipal", "CreateAPIKey", "CountUsableAdmins"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			err := st.InTx(t.Context(), func(outer store.Store) error {
				outerIDs, err := asIdentity(outer)
				if err != nil {
					return err
				}
				p := principalValue()
				p.Admin = true
				if err := outerIDs.CreatePrincipal(t.Context(), &p); err != nil {
					return err
				}
				if err := outer.InTx(t.Context(), func(inner store.Store) error {
					innerIDs, err := asIdentity(inner)
					if err != nil {
						return err
					}
					k := keyValue(p.ID)
					return innerIDs.CreateAPIKey(t.Context(), &k)
				}); err != nil {
					return err
				}
				n, err := outerIDs.CountUsableAdmins(t.Context(), identityTime)
				if err != nil {
					return err
				}
				if n != 1 {
					t.Errorf("usable admins inside the transaction = %d, want 1", n)
				}
				return errSentinel
			})
			wantErr(t, "InTx", err, errSentinel)
			wantPrincipals(t, ids)
			wantKeys(t, ids, 0)
		},
	},
	{
		Name: "a-failed-transaction-discards-identity-creates",
		Covers: []string{"CreatePrincipal", "CreateAPIKey", "SetGrant", "ListPrincipals",
			"ListAPIKeys", "ListGrants"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			project := newProject(t, st)
			err := st.InTx(t.Context(), func(tx store.Store) error {
				txIDs, err := asIdentity(tx)
				if err != nil {
					return err
				}
				p := principalValue()
				if err := txIDs.CreatePrincipal(t.Context(), &p); err != nil {
					return err
				}
				k := keyValue(p.ID)
				if err := txIDs.CreateAPIKey(t.Context(), &k); err != nil {
					return err
				}
				g := domain.Grant{PrincipalID: p.ID, ProjectID: project.ID, Role: domain.RoleWrite}
				if err := txIDs.SetGrant(t.Context(), &g); err != nil {
					return err
				}
				return errSentinel
			})
			wantErr(t, "InTx", err, errSentinel)
			wantPrincipals(t, ids)
			wantKeys(t, ids, 0)
			wantGrants(t, ids, store.GrantFilter{})
		},
	},
	{
		Name: "a-failed-transaction-discards-identity-changes",
		Covers: []string{"SetPrincipalAdmin", "SetPrincipalDisabled", "RevokeAPIKey", "TouchAPIKey",
			"SetGrant", "DeleteGrant"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			p := newPrincipal(t, ids, false)
			k := newKey(t, ids, p.ID)
			changed, deleted := newProject(t, st), newProject(t, st)
			changedGrant := setGrant(t, ids, p.ID, changed.ID, domain.RoleRead)
			deletedGrant := setGrant(t, ids, p.ID, deleted.ID, domain.RoleRead)
			err := st.InTx(t.Context(), func(tx store.Store) error {
				txIDs, err := asIdentity(tx)
				if err != nil {
					return err
				}
				at := identityTime
				if err := txIDs.SetPrincipalAdmin(t.Context(), p.ID, true); err != nil {
					return err
				}
				if err := txIDs.SetPrincipalDisabled(t.Context(), p.ID, &at); err != nil {
					return err
				}
				if err := txIDs.RevokeAPIKey(t.Context(), k.ID, at, nil); err != nil {
					return err
				}
				if err := txIDs.TouchAPIKey(t.Context(), k.ID, at); err != nil {
					return err
				}
				g := domain.Grant{PrincipalID: p.ID, ProjectID: changed.ID, Role: domain.RoleWrite}
				if err := txIDs.SetGrant(t.Context(), &g); err != nil {
					return err
				}
				if err := txIDs.DeleteGrant(t.Context(), p.ID, deleted.ID); err != nil {
					return err
				}
				return errSentinel
			})
			wantErr(t, "InTx", err, errSentinel)
			sameValue(t, "principal", getPrincipal(t, ids, p.ID), p)
			sameValue(t, "key", getKey(t, ids, k.Prefix), k)
			wantGrants(t, ids, store.GrantFilter{}, changedGrant, deletedGrant)
		},
	},
	{
		Name:   "events-carry-the-actor-and-its-name",
		Covers: []string{"CreatePrincipal", "SetPrincipalDisabled"},
		Run: func(t *testing.T, st store.Store) {
			ids := identityOf(t, st)
			p := newProject(t, st)
			alice, bob := newPrincipal(t, ids, false), newPrincipal(t, ids, false)
			want := []domain.Principal{alice, {}, bob}
			appended := make([]event.Event, len(want))
			for i, by := range want {
				e := eventValue(p.ID)
				e.ActorID, e.Actor = by.ID, "ignored"
				noErr(t, "AppendEvent", st.AppendEvent(t.Context(), &e))
				appended[i] = e
				deliver(t, st, e.ID, "webhooks", eventTime)
			}
			// A disabled principal is still the author of its changes.
			at := identityTime
			noErr(t, "SetPrincipalDisabled", ids.SetPrincipalDisabled(t.Context(), alice.ID, &at))

			check := func(what string, i int, got event.Event) {
				t.Helper()
				expected := appended[i]
				expected.Actor = want[i].Name
				sameValue(t, what, got, expected)
			}
			listed, err := st.ListEvents(t.Context(), p.ID, event.Filter{})
			noErr(t, "ListEvents", err)
			claimed := claim(t, st, claimOptions(p.ID, "webhooks"))
			queued, err := st.ListDeliveries(t.Context(), p.ID, event.DeliveryFilter{})
			noErr(t, "ListDeliveries", err)
			if len(listed) != len(want) || len(claimed) != len(want) || len(queued) != len(want) {
				t.Fatalf("%d listed, %d claimed, %d queued, want %d of each", len(listed), len(claimed), len(queued), len(want))
			}
			for i := range want {
				check("listed event", i, listed[i])
				check("claimed event", i, claimed[i].Event)
				// ListDeliveries is newest event first.
				check("queued event", i, queued[len(want)-1-i].Event)
			}
		},
	},
	{
		Name:   "append-with-a-missing-actor-is-not-found",
		Covers: []string{"CreatePrincipal"},
		Run: func(t *testing.T, st store.Store) {
			p := newProject(t, st)
			e := eventValue(p.ID)
			e.ActorID = missingID
			wantErr(t, "AppendEvent", st.AppendEvent(t.Context(), &e), store.ErrNotFound)
			got, err := st.ListEvents(t.Context(), p.ID, event.Filter{})
			noErr(t, "ListEvents", err)
			if len(got) != 0 {
				t.Fatalf("%d events after a refused append, want 0", len(got))
			}
		},
	},
}
