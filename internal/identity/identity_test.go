package identity_test

import (
	"bytes"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

func TestChangesNameTheirCaller(t *testing.T) {
	t.Parallel()
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "server.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	root := domain.Principal{Name: "root", Kind: domain.PrincipalAPIKey, Admin: true}
	if err := st.CreatePrincipal(t.Context(), &root); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	admin := identity.New(identity.Options{Store: st, Log: slog.New(slog.NewTextHandler(&log, nil)), Caller: &root})

	if _, err := admin.CreatePrincipal(t.Context(), "alice", false); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.CreateProject(t.Context(), "Alpha", ""); err != nil {
		t.Fatal(err)
	}
	key, err := admin.CreateKey(t.Context(), "alice", "k", "")
	if err != nil {
		t.Fatal(err)
	}
	grant, err := admin.SetGrant(t.Context(), "alice", "alpha", domain.RoleRead)
	if err != nil {
		t.Fatal(err)
	}
	revoked, err := admin.RevokeKey(t.Context(), key.Prefix)
	if err != nil {
		t.Fatal(err)
	}
	if key.CreatedBy != "root" || grant.CreatedBy != "root" || revoked.RevokedBy != "root" {
		t.Errorf("created by %q, granted by %q, revoked by %q; want root", key.CreatedBy, grant.CreatedBy, revoked.RevokedBy)
	}

	again, err := identity.New(identity.Options{Store: st}).RevokeKey(t.Context(), key.Prefix)
	if err != nil || again != revoked {
		t.Errorf("revoked again = %+v, %v; want %+v kept", again, err, revoked)
	}
	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	if len(lines) != 5 {
		t.Errorf("log lines = %q, want one for each change", lines)
	}
	for _, line := range lines {
		if !strings.Contains(line, "by=root") || strings.Contains(line, key.Secret) {
			t.Errorf("log line = %q", line)
		}
	}
}

type failingRandom struct{}

func (failingRandom) Read([]byte) (int, error) { return 0, errors.New("no randomness") }

func TestKeyWithoutRandomness(t *testing.T) {
	t.Parallel()
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "server.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	admin := identity.New(identity.Options{Store: st, Random: failingRandom{}})
	if _, err := admin.CreatePrincipal(t.Context(), "alice", false); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.CreateKey(t.Context(), "alice", "k", ""); err == nil {
		t.Error("a key was created without randomness")
	}
	if keys, err := admin.ListKeys(t.Context(), ""); err != nil || len(keys) != 0 {
		t.Errorf("keys = %v, %v; want none", keys, err)
	}
}

func TestLastAdminRuleIsOptional(t *testing.T) {
	t.Parallel()
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "server.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	cli := identity.New(identity.Options{Store: st})
	if _, err := cli.CreatePrincipal(t.Context(), "root", true); err != nil {
		t.Fatal(err)
	}
	key, err := cli.CreateKey(t.Context(), "root", "k", "")
	if err != nil {
		t.Fatal(err)
	}

	kept := identity.New(identity.Options{Store: st, KeepAdmin: true})
	for name, change := range map[string]func() error{
		"revoke":  func() error { _, err := kept.RevokeKey(t.Context(), key.Prefix); return err },
		"disable": func() error { _, err := kept.SetDisabled(t.Context(), "root", true); return err },
		"unset":   func() error { _, err := kept.SetAdmin(t.Context(), "root", false); return err },
	} {
		if err := change(); !errors.Is(err, identity.ErrLastAdmin) {
			t.Errorf("%s: error = %v, want ErrLastAdmin", name, err)
		}
	}

	if _, err := cli.SetAdmin(t.Context(), "root", false); err != nil {
		t.Errorf("without the rule: %v", err)
	}
	// With no usable admin left to lose, the rule refuses nothing.
	if _, err := kept.RevokeKey(t.Context(), key.Prefix); err != nil {
		t.Errorf("revoke with no admin: %v", err)
	}
}
