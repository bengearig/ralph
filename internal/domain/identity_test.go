package domain

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestIdentityValidate(t *testing.T) {
	t.Parallel()
	validPrincipal := func(name string) Principal {
		return Principal{Name: name, Kind: PrincipalAPIKey}
	}
	validKey := func() APIKey {
		return APIKey{Name: "ci", Prefix: "abcdef27", Hash: strings.Repeat("0f", 32)}
	}
	fullKey := "ralph_abcdefgh_" + strings.Repeat("s", 52)
	type validator interface{ Validate() error }
	cases := []struct {
		name  string
		v     validator
		field string // empty means the value must pass
	}{
		{"principal ok", validPrincipal("ci-bot.1_a"), ""},
		{"principal one character", validPrincipal("7"), ""},
		{"principal longest", validPrincipal(strings.Repeat("a", 64)), ""},
		{"principal too long", validPrincipal(strings.Repeat("a", 65)), "Name"},
		{"principal empty", validPrincipal(""), "Name"},
		{"principal uppercase", validPrincipal("Bot"), "Name"},
		{"principal leading dot", validPrincipal(".bot"), "Name"},
		{"principal leading dash", validPrincipal("-bot"), "Name"},
		{"principal leading underscore", validPrincipal("_bot"), "Name"},
		{"principal space", validPrincipal("a b"), "Name"},
		{"principal trailing newline", validPrincipal("bot\n"), "Name"},
		{"principal named by a key", validPrincipal(fullKey), "Name"},
		{"principal no kind", Principal{Name: "bot"}, "Kind"},
		{"principal kind", Principal{Name: "bot", Kind: "user"}, "Kind"},

		{"key ok", validKey(), ""},
		{"key name", func() APIKey { k := validKey(); k.Name = " "; return k }(), "Name"},
		{"key prefix empty", func() APIKey { k := validKey(); k.Prefix = ""; return k }(), "Prefix"},
		{"key prefix short", func() APIKey { k := validKey(); k.Prefix = "abc"; return k }(), "Prefix"},
		{"key prefix is a key", func() APIKey { k := validKey(); k.Prefix = fullKey; return k }(), "Prefix"},
		{"key hash empty", func() APIKey { k := validKey(); k.Hash = ""; return k }(), "Hash"},
		{"key hash uppercase", func() APIKey { k := validKey(); k.Hash = strings.Repeat("A", 64); return k }(), "Hash"},
		{"key hash is a key", func() APIKey { k := validKey(); k.Hash = fullKey; return k }(), "Hash"},

		{"grant read", Grant{Role: RoleRead}, ""},
		{"grant write", Grant{Role: RoleWrite}, ""},
		{"grant no role", Grant{}, "Role"},
		{"grant role", Grant{Role: "admin"}, "Role"},
		{"grant role is a key", Grant{Role: Role(fullKey)}, "Role"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tc.v.Validate()
			if tc.field == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Validate() = %v, want ErrInvalid", err)
			}
			if !strings.Contains(err.Error(), tc.field) {
				t.Errorf("error %q does not name %s", err, tc.field)
			}
			if strings.Contains(err.Error(), fullKey) {
				t.Errorf("error %q quotes the key", err)
			}
		})
	}
}

func TestAPIKeyUsable(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	before, after := now.Add(-time.Nanosecond), now.Add(time.Nanosecond)
	cases := []struct {
		name string
		key  APIKey
		want bool
	}{
		{"no expiry", APIKey{}, true},
		{"expires later", APIKey{ExpiresAt: &after}, true},
		{"expires now", APIKey{ExpiresAt: &now}, false},
		{"expired", APIKey{ExpiresAt: &before}, false},
		{"revoked", APIKey{RevokedAt: &before}, false},
		{"revoked at a later time", APIKey{RevokedAt: &after}, false},
		{"revoked before expiry", APIKey{RevokedAt: &before, ExpiresAt: &after}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.key.Usable(now); got != tc.want {
				t.Errorf("Usable() = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestRoleAllowsWrite(t *testing.T) {
	t.Parallel()
	for role, want := range map[Role]bool{RoleWrite: true, RoleRead: false, "": false, "WRITE": false} {
		if got := role.AllowsWrite(); got != want {
			t.Errorf("Role(%q).AllowsWrite() = %t, want %t", role, got, want)
		}
	}
}
