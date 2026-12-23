package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

var _ store.IdentityStore = (*Store)(nil)

// The identity errors name rows by ID only: a name or prefix passed in could be
// a key.

const principalColumns = `id, name, kind, is_admin, created_at, disabled_at`

const apiKeyColumns = `id, principal_id, name, key_prefix, key_hash, created_at, created_by,
	expires_at, revoked_at, revoked_by, last_used_at`

const grantColumns = `principal_id, project_id, role, created_at, created_by`

// optionalTimeColumn is NULL for nil. A zero time is stored as it is, so that an
// expiry is never silently dropped.
func optionalTimeColumn(t *time.Time) any {
	if t == nil {
		return nil
	}
	return formatTime(*t)
}

func parseTimeColumn(s sql.NullString) (*time.Time, error) {
	if !s.Valid {
		return nil, nil
	}
	t, err := parseTime(s.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func utcTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	utc := t.UTC()
	return &utc
}

func scanPrincipal(row scanner) (domain.Principal, error) {
	var p domain.Principal
	var kind, created string
	var disabled sql.NullString
	if err := row.Scan(&p.ID, &p.Name, &kind, &p.Admin, &created, &disabled); err != nil {
		return domain.Principal{}, err
	}
	p.Kind = domain.PrincipalKind(kind)
	var err error
	if p.CreatedAt, err = parseTime(created); err != nil {
		return domain.Principal{}, err
	}
	if p.DisabledAt, err = parseTimeColumn(disabled); err != nil {
		return domain.Principal{}, err
	}
	return p, nil
}

func scanAPIKey(row scanner) (domain.APIKey, error) {
	var k domain.APIKey
	var created string
	var expires, revoked, used sql.NullString
	if err := row.Scan(&k.ID, &k.PrincipalID, &k.Name, &k.Prefix, &k.Hash, &created, &k.CreatedBy,
		&expires, &revoked, &k.RevokedBy, &used); err != nil {
		return domain.APIKey{}, err
	}
	var err error
	if k.CreatedAt, err = parseTime(created); err != nil {
		return domain.APIKey{}, err
	}
	if k.ExpiresAt, err = parseTimeColumn(expires); err != nil {
		return domain.APIKey{}, err
	}
	if k.RevokedAt, err = parseTimeColumn(revoked); err != nil {
		return domain.APIKey{}, err
	}
	if k.LastUsedAt, err = parseTimeColumn(used); err != nil {
		return domain.APIKey{}, err
	}
	return k, nil
}

func scanGrant(row scanner) (domain.Grant, error) {
	var g domain.Grant
	var role, created string
	if err := row.Scan(&g.PrincipalID, &g.ProjectID, &role, &created, &g.CreatedBy); err != nil {
		return domain.Grant{}, err
	}
	g.Role = domain.Role(role)
	var err error
	if g.CreatedAt, err = parseTime(created); err != nil {
		return domain.Grant{}, err
	}
	return g, nil
}

func queryIdentity[T any](ctx context.Context, q querier, what string, scan func(scanner) (T, error), query string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// CreatePrincipal stores an enabled principal.
func (s *Store) CreatePrincipal(ctx context.Context, p *domain.Principal) error {
	const what = "creating principal"
	if err := p.Validate(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	created := s.now().UTC()
	res, err := s.q.ExecContext(ctx,
		`INSERT INTO principals (name, kind, is_admin, created_at) VALUES (?, ?, ?, ?)`,
		p.Name, string(p.Kind), p.Admin, formatTime(created))
	if err != nil {
		return mapError(err, what, false)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	p.ID, p.CreatedAt, p.DisabledAt = id, created, nil
	return nil
}

// GetPrincipal returns the principal with the ID.
func (s *Store) GetPrincipal(ctx context.Context, id int64) (domain.Principal, error) {
	p, err := scanPrincipal(s.q.QueryRowContext(ctx, `SELECT `+principalColumns+` FROM principals WHERE id = ?`, id))
	return p, mapError(err, fmt.Sprintf("principal %d", id), false)
}

// GetPrincipalByName returns the principal with the name.
func (s *Store) GetPrincipalByName(ctx context.Context, name string) (domain.Principal, error) {
	p, err := scanPrincipal(s.q.QueryRowContext(ctx, `SELECT `+principalColumns+` FROM principals WHERE name = ?`, name))
	return p, mapError(err, "getting principal by name", false)
}

// ListPrincipals returns every principal in ascending ID order.
func (s *Store) ListPrincipals(ctx context.Context) ([]domain.Principal, error) {
	return queryIdentity(ctx, s.q, "listing principals", scanPrincipal,
		`SELECT `+principalColumns+` FROM principals ORDER BY id`)
}

// SetPrincipalAdmin gives or takes the server-admin right.
func (s *Store) SetPrincipalAdmin(ctx context.Context, id int64, admin bool) error {
	what := fmt.Sprintf("setting the admin right of principal %d", id)
	res, err := s.q.ExecContext(ctx, `UPDATE principals SET is_admin = ? WHERE id = ?`, admin, id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

// SetPrincipalDisabled disables the principal as of at, or enables it when at is nil.
func (s *Store) SetPrincipalDisabled(ctx context.Context, id int64, at *time.Time) error {
	what := fmt.Sprintf("disabling or enabling principal %d", id)
	if at != nil && at.IsZero() {
		return fmt.Errorf("%s: zero time: %w", what, domain.ErrInvalid)
	}
	res, err := s.q.ExecContext(ctx, `UPDATE principals SET disabled_at = ? WHERE id = ?`, optionalTimeColumn(at), id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

// CreateAPIKey stores a key that is neither revoked nor used.
func (s *Store) CreateAPIKey(ctx context.Context, k *domain.APIKey) error {
	const what = "creating API key"
	if err := k.Validate(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	created, expires := s.now().UTC(), utcTime(k.ExpiresAt)
	res, err := s.q.ExecContext(ctx,
		`INSERT INTO api_keys (principal_id, name, key_prefix, key_hash, created_at, created_by, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		k.PrincipalID, k.Name, k.Prefix, k.Hash, formatTime(created), nullableID(k.CreatedBy), optionalTimeColumn(expires))
	if err != nil {
		return mapError(err, what, false)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	k.ID, k.CreatedAt, k.ExpiresAt = id, created, expires
	k.RevokedAt, k.RevokedBy, k.LastUsedAt = nil, nil, nil
	return nil
}

// GetAPIKeyByPrefix returns the key with the prefix, usable or not.
func (s *Store) GetAPIKeyByPrefix(ctx context.Context, prefix string) (domain.APIKey, error) {
	k, err := scanAPIKey(s.q.QueryRowContext(ctx, `SELECT `+apiKeyColumns+` FROM api_keys WHERE key_prefix = ?`, prefix))
	return k, mapError(err, "getting API key by prefix", false)
}

// ListAPIKeys returns the principal's keys, or every key when principalID is 0.
func (s *Store) ListAPIKeys(ctx context.Context, principalID int64) ([]domain.APIKey, error) {
	query, args := `SELECT `+apiKeyColumns+` FROM api_keys`, []any{}
	if principalID != 0 {
		query += ` WHERE principal_id = ?`
		args = append(args, principalID)
	}
	return queryIdentity(ctx, s.q, "listing API keys", scanAPIKey, query+` ORDER BY id`, args...)
}

// RevokeAPIKey records when and by whom the key was revoked, once.
func (s *Store) RevokeAPIKey(ctx context.Context, id int64, at time.Time, by *int64) error {
	what := fmt.Sprintf("revoking API key %d", id)
	if at.IsZero() {
		return fmt.Errorf("%s: zero time: %w", what, domain.ErrInvalid)
	}
	res, err := s.q.ExecContext(ctx,
		`UPDATE api_keys SET
		   revoked_by = CASE WHEN revoked_at IS NULL THEN ? ELSE revoked_by END,
		   revoked_at = COALESCE(revoked_at, ?)
		 WHERE id = ?`, nullableID(by), formatTime(at), id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

// TouchAPIKey records when the key was last used.
func (s *Store) TouchAPIKey(ctx context.Context, id int64, at time.Time) error {
	what := fmt.Sprintf("recording the use of API key %d", id)
	if at.IsZero() {
		return fmt.Errorf("%s: zero time: %w", what, domain.ErrInvalid)
	}
	res, err := s.q.ExecContext(ctx, `UPDATE api_keys SET last_used_at = ? WHERE id = ?`, formatTime(at), id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

// SetGrant gives the principal the role on the project.
func (s *Store) SetGrant(ctx context.Context, g *domain.Grant) error {
	what := fmt.Sprintf("granting principal %d access to project %d", g.PrincipalID, g.ProjectID)
	if err := g.Validate(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	var stored domain.Grant
	err := s.inTx(ctx, func(tx *Store) error {
		if _, err := tx.q.ExecContext(ctx,
			`INSERT INTO project_access (principal_id, project_id, role, created_at, created_by) VALUES (?, ?, ?, ?, ?)
			 ON CONFLICT (principal_id, project_id) DO UPDATE SET role = excluded.role`,
			g.PrincipalID, g.ProjectID, string(g.Role), formatTime(tx.now()), nullableID(g.CreatedBy)); err != nil {
			return mapError(err, what, false)
		}
		var err error
		stored, err = tx.GetGrant(ctx, g.PrincipalID, g.ProjectID)
		return err
	})
	if err != nil {
		return err
	}
	*g = stored
	return nil
}

// DeleteGrant removes the principal's grant on the project.
func (s *Store) DeleteGrant(ctx context.Context, principalID, projectID int64) error {
	what := fmt.Sprintf("deleting the grant of principal %d on project %d", principalID, projectID)
	res, err := s.q.ExecContext(ctx,
		`DELETE FROM project_access WHERE principal_id = ? AND project_id = ?`, principalID, projectID)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(res, what)
}

// GetGrant returns the principal's grant on the project.
func (s *Store) GetGrant(ctx context.Context, principalID, projectID int64) (domain.Grant, error) {
	g, err := scanGrant(s.q.QueryRowContext(ctx,
		`SELECT `+grantColumns+` FROM project_access WHERE principal_id = ? AND project_id = ?`, principalID, projectID))
	return g, mapError(err, fmt.Sprintf("grant of principal %d on project %d", principalID, projectID), false)
}

// ListGrants returns the filtered grants by principal ID, then project ID.
func (s *Store) ListGrants(ctx context.Context, f store.GrantFilter) ([]domain.Grant, error) {
	query, args := `SELECT `+grantColumns+` FROM project_access WHERE 1 = 1`, []any{}
	if f.PrincipalID != 0 {
		query += ` AND principal_id = ?`
		args = append(args, f.PrincipalID)
	}
	if f.ProjectID != 0 {
		query += ` AND project_id = ?`
		args = append(args, f.ProjectID)
	}
	return queryIdentity(ctx, s.q, "listing grants", scanGrant, query+` ORDER BY principal_id, project_id`, args...)
}

// CountUsableAdmins counts the enabled admin principals with a key usable at now.
func (s *Store) CountUsableAdmins(ctx context.Context, now time.Time) (int, error) {
	// Expiry is judged in Go: stored times drop trailing zeros of the fraction,
	// so their text does not sort by time.
	keys, err := queryIdentity(ctx, s.q, "counting usable admins", scanAPIKey,
		`SELECT `+apiKeyColumns+` FROM api_keys
		 WHERE principal_id IN (SELECT id FROM principals WHERE is_admin = 1 AND disabled_at IS NULL)`)
	if err != nil {
		return 0, err
	}
	admins := map[int64]bool{}
	for _, k := range keys {
		if k.Usable(now) {
			admins[k.PrincipalID] = true
		}
	}
	return len(admins), nil
}
