package sqlite

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/apikey"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlmigrate"
	"github.com/bengearig/ralph/internal/store/storetest"
)

var identityTables = []string{"principals", "api_keys", "project_access"}

func TestMigrationAddsEmptyIdentityTables(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "ralph.db")
	old, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	ms, err := sqlmigrate.Load(migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	const last = 15
	if len(ms) <= last || ms[last].Name != "0016_identity.sql" {
		t.Fatalf("migration %d is not 0016_identity.sql", last+1)
	}
	stmts := []string{`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`}
	for _, m := range ms[:last] {
		stmts = append(stmts, m.SQL,
			`INSERT INTO schema_migrations VALUES (`+strconv.Itoa(m.Version)+`, '`+m.Name+`', '2026-01-01T00:00:00Z')`)
	}
	stmts = append(stmts,
		`INSERT INTO projects (stable_id, slug, name, created_at, updated_at) VALUES ('s', 'kept', 'Kept', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`)
	for _, stmt := range stmts {
		if _, err := old.ExecContext(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	s := openStore(t, path)
	if _, err := s.GetProjectBySlug(t.Context(), "kept"); err != nil {
		t.Fatalf("project after upgrade: %v", err)
	}
	for _, table := range identityTables {
		if n := countRows(t, s, `SELECT COUNT(*) FROM `+table); n != 0 {
			t.Errorf("%s holds %d rows after the upgrade, want 0", table, n)
		}
	}
}

// identityFixture returns a store with an admin, its key and a grant on a
// project that holds no plan, and the full key.
func identityFixture(t *testing.T) (*Store, domain.Project, domain.APIKey, string) {
	t.Helper()
	s := openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
	ctx := t.Context()
	project := domain.Project{Slug: "proj", Name: "Project"}
	if err := s.CreateProject(ctx, &project); err != nil {
		t.Fatal(err)
	}
	admin := domain.Principal{Name: "admin", Kind: domain.PrincipalAPIKey, Admin: true}
	if err := s.CreatePrincipal(ctx, &admin); err != nil {
		t.Fatal(err)
	}
	full, prefix, hash, err := apikey.Generate(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	k := domain.APIKey{PrincipalID: admin.ID, Name: "first", Prefix: prefix, Hash: hash, CreatedBy: &admin.ID}
	if err := s.CreateAPIKey(ctx, &k); err != nil {
		t.Fatal(err)
	}
	g := domain.Grant{PrincipalID: admin.ID, ProjectID: project.ID, Role: domain.RoleWrite, CreatedBy: &admin.ID}
	if err := s.SetGrant(ctx, &g); err != nil {
		t.Fatal(err)
	}
	return s, project, k, full
}

func TestNoColumnHoldsAFullKey(t *testing.T) {
	t.Parallel()
	s, _, k, full := identityFixture(t)
	secret := full[strings.LastIndex(full, "_")+1:]
	if secret == "" || !apikey.Matches(full, k.Hash) {
		t.Fatal("the fixture key does not have a secret matching its hash")
	}
	var stored string
	if err := s.db.QueryRowContext(t.Context(), `SELECT key_hash FROM api_keys`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != k.Hash {
		t.Errorf("key_hash is not the hash of the key")
	}
	for _, table := range schemaObjects(t, s.db, "table") {
		rows, err := s.db.QueryContext(t.Context(), `SELECT * FROM "`+table+`"`)
		if err != nil {
			t.Fatal(err)
		}
		columns, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			values := make([]any, len(columns))
			for i := range values {
				values[i] = new(any)
			}
			if err := rows.Scan(values...); err != nil {
				t.Fatal(err)
			}
			for i, v := range values {
				value := *v.(*any)
				text := fmt.Sprint(value)
				if b, ok := value.([]byte); ok {
					text = string(b)
				}
				if strings.Contains(text, secret) {
					t.Errorf("%s.%s holds the key's secret", table, columns[i])
				}
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
	}
}

func TestProjectDeleteRemovesItsGrantsOnly(t *testing.T) {
	t.Parallel()
	s, project, k, _ := identityFixture(t)
	ctx := t.Context()
	other := domain.Project{Slug: "other", Name: "Other"}
	if err := s.CreateProject(ctx, &other); err != nil {
		t.Fatal(err)
	}
	kept := domain.Grant{PrincipalID: k.PrincipalID, ProjectID: other.ID, Role: domain.RoleRead}
	if err := s.SetGrant(ctx, &kept); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM projects WHERE id = ?`, project.ID); err != nil {
		t.Fatal(err)
	}
	grants, err := s.ListGrants(ctx, store.GrantFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(grants) != 1 || grants[0].ProjectID != other.ID {
		t.Errorf("grants = %+v, want only the one on project %d", grants, other.ID)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM principals`) + countRows(t, s, `SELECT COUNT(*) FROM api_keys`); n != 2 {
		t.Errorf("%d principals and keys remain, want 2", n)
	}
}

func TestIdentityRefusesAMissingAuthor(t *testing.T) {
	t.Parallel()
	s, project, k, _ := identityFixture(t)
	ctx := t.Context()
	missing := int64(999999)

	second := k
	second.Prefix, second.CreatedBy = "bbbbbbbb", &missing
	if err := s.CreateAPIKey(ctx, &second); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("CreateAPIKey = %v, want ErrNotFound", err)
	}
	if err := s.RevokeAPIKey(ctx, k.ID, k.CreatedAt, &missing); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RevokeAPIKey = %v, want ErrNotFound", err)
	}
	p := domain.Principal{Name: "reader", Kind: domain.PrincipalAPIKey}
	if err := s.CreatePrincipal(ctx, &p); err != nil {
		t.Fatal(err)
	}
	g := domain.Grant{PrincipalID: p.ID, ProjectID: project.ID, Role: domain.RoleRead, CreatedBy: &missing}
	if err := s.SetGrant(ctx, &g); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SetGrant = %v, want ErrNotFound", err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM api_keys WHERE revoked_at IS NOT NULL`); n != 0 {
		t.Errorf("%d keys revoked, want 0", n)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM project_access`); n != 1 {
		t.Errorf("%d grants, want 1", n)
	}
}

func TestIdentityRowsLeaveAProjectRestorable(t *testing.T) {
	t.Parallel()
	s, project, _, _ := identityFixture(t)
	ctx := t.Context()
	if err := store.CheckRestoreTarget(ctx, s, project.ID); err != nil {
		t.Fatalf("CheckRestoreTarget: %v", err)
	}
	if err := s.RestorePlan(ctx, storetest.Snapshot(t, project.ID)); err != nil {
		t.Fatalf("RestorePlan: %v", err)
	}
	for _, table := range identityTables {
		if n := countRows(t, s, `SELECT COUNT(*) FROM `+table); n != 1 {
			t.Errorf("%s holds %d rows after the restore, want 1", table, n)
		}
	}
}
