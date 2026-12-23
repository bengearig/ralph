package api

import (
	"encoding/base64"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/identity"
)

// walk follows the cursors of a list and returns the items in the order sent.
func walk[T any](f *identityFixture, target string, limit int, name func(T) string) []string {
	f.t.Helper()
	sep := "?"
	if strings.Contains(target, "?") {
		sep = "&"
	}
	var names []string
	cursor := ""
	for range 20 {
		p := list[T](f, target+sep+"limit="+strconv.Itoa(limit)+cursor)
		if len(p.Items) > limit || (p.NextCursor != "" && len(p.Items) != limit) {
			f.t.Fatalf("%s: page of %d items, cursor %q", target, len(p.Items), p.NextCursor)
		}
		for _, item := range p.Items {
			names = append(names, name(item))
		}
		if p.NextCursor == "" {
			return names
		}
		cursor = "&cursor=" + p.NextCursor
	}
	f.t.Fatalf("%s: the pages do not end", target)
	return nil
}

func TestAdminListsArePaged(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	f.project("beta")
	for _, name := range []string{"carol", "alice", "bob"} {
		f.addPrincipal(name, false)
		f.addKey(name)
		f.addKey(name)
		for _, project := range []string{"alpha", "beta"} {
			decoded[identity.Grant](t,
				f.do(http.MethodPut, "/v1/grants/"+name+"/"+project, `{"role":"read"}`), http.StatusOK)
		}
	}
	principal := func(p identity.Principal) string { return p.Name }
	key := func(k identity.Key) string { return k.Prefix }
	grant := func(g identity.Grant) string { return g.Principal + " " + g.Project }

	for _, limit := range []int{1, 2, 3, 500} {
		if got, want := walk(f, "/v1/principals", limit, principal), []string{"root", "carol", "alice", "bob"}; !slices.Equal(got, want) {
			t.Errorf("limit %d: principals = %v, want %v", limit, got, want)
		}
		all := prefixes(list[identity.Key](f, "/v1/keys").Items)
		if got := walk(f, "/v1/keys", limit, key); len(all) != 7 || !slices.Equal(got, all) {
			t.Errorf("limit %d: keys = %v, want %v", limit, got, all)
		}
		if got := walk(f, "/v1/principals/alice/keys", limit, key); !slices.Equal(got, all[3:5]) {
			t.Errorf("limit %d: alice's keys = %v, want %v", limit, got, all[3:5])
		}
		want := []string{"carol alpha", "carol beta", "alice alpha", "alice beta", "bob alpha", "bob beta"}
		if got := walk(f, "/v1/grants", limit, grant); !slices.Equal(got, want) {
			t.Errorf("limit %d: grants = %v, want %v", limit, got, want)
		}
		if got, want := walk(f, "/v1/grants?project=beta", limit, grant), []string{"carol beta", "alice beta", "bob beta"}; !slices.Equal(got, want) {
			t.Errorf("limit %d: beta's grants = %v, want %v", limit, got, want)
		}
	}
}

func TestPageRequestsAreChecked(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	f.addPrincipal("alice", false)
	f.addPrincipal("bob", false)
	f.addKey("alice")
	cursor := func(target string) string {
		t.Helper()
		c := list[any](f, target+"?limit=1").NextCursor
		if c == "" {
			t.Fatalf("%s: no cursor", target)
		}
		return c
	}
	ofPrincipals, ofKeys := cursor("/v1/principals"), cursor("/v1/keys")
	encode := base64.RawURLEncoding.EncodeToString

	for _, target := range []string{
		"/v1/principals", "/v1/keys", "/v1/principals/alice/keys", "/v1/grants",
	} {
		for _, query := range []string{
			"limit=0", "limit=501", "limit=-1", "limit=ten", "limit=", "limit=1.5", "limit=1&limit=1",
			"cursor=", "cursor=!!", "cursor=" + encode([]byte("junk")), "cursor=" + encode([]byte("other\x00x")),
		} {
			wantError(t, f.do(http.MethodGet, target+"?"+query, ""), http.StatusBadRequest, codeInvalid)
		}
	}
	for _, target := range []string{
		"/v1/keys?cursor=" + ofPrincipals,
		"/v1/principals?cursor=" + ofKeys,
		"/v1/principals/alice/keys?cursor=" + ofKeys,
		"/v1/principals?cursor=" + encode([]byte("principals\x00nobody")),
	} {
		wantError(t, f.do(http.MethodGet, target, ""), http.StatusBadRequest, codeInvalid)
	}

	// The item of a cursor that is no longer listed.
	for _, project := range []string{"alice", "bob"} {
		decoded[identity.Grant](t,
			f.do(http.MethodPut, "/v1/grants/"+project+"/alpha", `{"role":"read"}`), http.StatusOK)
	}
	ofGrants := cursor("/v1/grants")
	if w := f.do(http.MethodDelete, "/v1/grants/alice/alpha", ""); w.Code != http.StatusNoContent {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	wantError(t, f.do(http.MethodGet, "/v1/grants?cursor="+ofGrants, ""), http.StatusBadRequest, codeInvalid)
}

func TestDefaultPageLimit(t *testing.T) {
	t.Parallel()
	f := newIdentityFixture(t, nil)
	for i := range defaultPageLimit {
		p := domain.Principal{Name: "p" + strconv.Itoa(i), Kind: domain.PrincipalAPIKey}
		if err := f.store.CreatePrincipal(t.Context(), &p); err != nil {
			t.Fatal(err)
		}
	}
	first := list[identity.Principal](f, "/v1/principals")
	if len(first.Items) != defaultPageLimit || first.NextCursor == "" {
		t.Fatalf("%d items, cursor %q", len(first.Items), first.NextCursor)
	}
	last := list[identity.Principal](f, "/v1/principals?cursor="+first.NextCursor)
	if len(last.Items) != 1 || last.NextCursor != "" {
		t.Errorf("%d items, cursor %q", len(last.Items), last.NextCursor)
	}
}
