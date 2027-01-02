package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/sortie-ai/sortie/internal/storage"
)

var _ storage.IdentityStore = (*Store)(nil)

// Fixed width, so that text order is time order in SQL comparisons.
const identityTimeLayout = "2006-01-02T15:04:05.000000Z"

func identityTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	// The layout's Z is literal text and converts nothing.
	return t.UTC().Format(identityTimeLayout)
}

func parseIdentityTime(text string) (time.Time, error) {
	if text == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(identityTimeLayout, text)
	// time.Parse also takes a one-digit hour or a decimal comma, and either
	// would sort wrongly.
	if err != nil || identityTime(t) != text {
		return time.Time{}, errors.New("stored time is malformed")
	}
	return t, nil
}

// checkWrite refuses a zero at, which would be stored as "never", and an empty
// actor, which would be recorded as "no caller".
func checkWrite(at time.Time, by storage.Attribution) error {
	if at.IsZero() {
		return errors.New("time is zero")
	}
	if by.Actor == "" {
		return errors.New("actor is empty")
	}
	return nil
}

// administratorExists takes storage.RootScopeID and storage.RoleAdmin.
const administratorExists = `EXISTS (SELECT 1 FROM principals p
	JOIN role_bindings b ON b.principal_id = p.id
	WHERE p.disabled_at = '' AND b.scope_id = ? AND b.role = ?)`

// hasPassword is a condition on the principals row p.
const hasPassword = `EXISTS (SELECT 1 FROM passwords w WHERE w.principal_id = p.id)`

// querier is the database or one transaction on it.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// GetAuthState implements [storage.IdentityStore].
func (s *Store) GetAuthState(ctx context.Context) (storage.AuthState, error) {
	return readAuthState(ctx, s.db)
}

func readAuthState(ctx context.Context, q querier) (storage.AuthState, error) {
	var state storage.AuthState
	if err := q.QueryRowContext(ctx,
		`SELECT mode, legacy_trust, access_revision, `+administratorExists+`
		FROM auth_state WHERE id = 1`,
		storage.RootScopeID, storage.RoleAdmin,
	).Scan(&state.Mode, &state.LegacyTrust, &state.AccessRevision, &state.HasAdministrator); err != nil {
		return storage.AuthState{}, fmt.Errorf("get auth state: %w", err)
	}
	return state, nil
}

// SetAuthMode implements [storage.IdentityStore].
func (s *Store) SetAuthMode(ctx context.Context, mode string, at time.Time, by storage.Attribution) error {
	fail := func(err error) error {
		return fmt.Errorf("set authentication mode %q: %w", mode, err)
	}

	if err := checkWrite(at, by); err != nil {
		return fail(err)
	}
	if mode != storage.AuthModeOn && mode != storage.AuthModeOff {
		return fail(errors.New("unknown authentication mode"))
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback on error path; no-op after commit

	var stored string
	if err := tx.QueryRowContext(ctx,
		`SELECT mode FROM auth_state WHERE id = 1`).Scan(&stored); err != nil {
		return fail(err)
	}
	if stored == mode {
		return nil
	}

	switch mode {
	case storage.AuthModeOn:
		administrators, err := otherAdministrators(ctx, tx, "")
		if err != nil {
			return fail(err)
		}
		if administrators == 0 {
			return fail(storage.ErrSetupRequired)
		}
	case storage.AuthModeOff:
		var declared bool
		if err := tx.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM principals p
				JOIN role_bindings b ON b.principal_id = p.id
				WHERE p.disabled_at = '' AND b.scope_id = ? AND b.role = ? AND b.declared <> 0)`,
			storage.RootScopeID, storage.RoleAdmin,
		).Scan(&declared); err != nil {
			return fail(fmt.Errorf("check declared administrator: %w", err))
		}
		if declared {
			return fail(storage.ErrDeclaredAdministrator)
		}
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE auth_state SET mode = ? WHERE id = 1`, mode); err != nil {
		return fail(err)
	}
	if err := appendAuditEvent(ctx, tx, storage.AuditEvent{
		At:          at,
		Attribution: by,
		Action:      storage.AuditAuthModeChanged,
		Detail:      mode,
	}); err != nil {
		return fail(err)
	}

	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	return nil
}

// GetPrincipal implements [storage.IdentityStore].
func (s *Store) GetPrincipal(ctx context.Context, id string) (storage.Principal, bool, error) {
	p, found, err := scanPrincipal(s.db.QueryRowContext(ctx,
		`SELECT id, kind, name, disabled_at, declared FROM principals WHERE id = ?`, id))
	if err != nil {
		return storage.Principal{}, false, fmt.Errorf("get principal %q: %w", id, err)
	}
	return p, found, nil
}

// GetLinkedPrincipal implements [storage.IdentityStore].
func (s *Store) GetLinkedPrincipal(ctx context.Context, identity storage.ExternalIdentity) (storage.Principal, bool, error) {
	p, found, err := scanPrincipal(s.db.QueryRowContext(ctx,
		`SELECT p.id, p.kind, p.name, p.disabled_at, p.declared
		FROM external_identities e
		JOIN principals p ON p.id = e.principal_id
		WHERE e.issuer = ? AND e.subject = ?`, identity.Issuer, identity.Subject))
	if err != nil {
		return storage.Principal{}, false, fmt.Errorf("get linked principal: %w", err)
	}
	return p, found, nil
}

// ListRoleBindings implements [storage.IdentityStore].
func (s *Store) ListRoleBindings(ctx context.Context, principalID string) ([]storage.RoleBinding, error) {
	fail := func(err error) ([]storage.RoleBinding, error) {
		return nil, fmt.Errorf("list role bindings of principal %q: %w", principalID, err)
	}

	rows, err := s.db.QueryContext(ctx,
		`SELECT b.principal_id, b.scope_id, b.role, b.declared
		FROM role_bindings b
		JOIN principals p ON p.id = b.principal_id
		WHERE b.principal_id = ? AND p.disabled_at = ''
		ORDER BY b.scope_id ASC`, principalID)
	if err != nil {
		return fail(err)
	}
	defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable

	bindings := []storage.RoleBinding{}
	for rows.Next() {
		var b storage.RoleBinding
		if err := rows.Scan(&b.PrincipalID, &b.ScopeID, &b.Role, &b.Declared); err != nil {
			return fail(err)
		}
		bindings = append(bindings, b)
	}
	if err := rows.Err(); err != nil {
		return fail(err)
	}
	return bindings, nil
}

// ListUsers implements [storage.IdentityStore].
func (s *Store) ListUsers(ctx context.Context) ([]storage.User, error) {
	fail := func(err error) ([]storage.User, error) {
		return nil, fmt.Errorf("list users: %w", err)
	}

	rows, err := s.db.QueryContext(ctx,
		`SELECT p.id, p.kind, p.name, p.disabled_at, p.declared, COALESCE(b.role, ''), `+hasPassword+`
		FROM principals p
		LEFT JOIN role_bindings b ON b.principal_id = p.id AND b.scope_id = ?
		WHERE p.kind = ?
		ORDER BY p.name_key ASC`, storage.RootScopeID, storage.PrincipalUser)
	if err != nil {
		return fail(err)
	}
	defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable

	users := []storage.User{}
	for rows.Next() {
		var u storage.User
		var disabledAt string
		if err := rows.Scan(&u.ID, &u.Kind, &u.Name, &disabledAt, &u.Declared, &u.Role, &u.HasPassword); err != nil {
			return fail(err)
		}
		if u.DisabledAt, err = parseIdentityTime(disabledAt); err != nil {
			return fail(fmt.Errorf("principal %q: %w", u.ID, err))
		}
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return fail(err)
	}
	return users, nil
}

// ListServiceAccounts implements [storage.IdentityStore].
func (s *Store) ListServiceAccounts(ctx context.Context, now time.Time) ([]storage.ServiceAccount, error) {
	return listServiceAccounts(ctx, s.db, now)
}

func listServiceAccounts(ctx context.Context, q querier, now time.Time) ([]storage.ServiceAccount, error) {
	fail := func(err error) ([]storage.ServiceAccount, error) {
		return nil, fmt.Errorf("list service accounts: %w", err)
	}
	if now.IsZero() {
		return fail(errors.New("zero time"))
	}

	// An active token is one that GetAPIToken accepts from an enabled owner.
	rows, err := q.QueryContext(ctx,
		`SELECT p.id, p.kind, p.name, p.disabled_at, p.declared, COALESCE(b.role, ''), COALESCE(t.last_used_at, ''),
			COALESCE(t.active_tokens, 0), COALESCE(t.next_expiry, ''), COALESCE(t.last_expired, '')
		FROM principals p
		LEFT JOIN (SELECT principal_id,
				MAX(last_used_at) AS last_used_at,
				COUNT(*) FILTER (WHERE revoked_at = '' AND (expires_at = '' OR expires_at > ?1)) AS active_tokens,
				MIN(expires_at) FILTER (WHERE revoked_at = '' AND expires_at > ?1) AS next_expiry,
				MAX(expires_at) FILTER (WHERE revoked_at = '' AND expires_at <> '' AND expires_at <= ?1) AS last_expired
			FROM api_tokens GROUP BY principal_id) t
			ON t.principal_id = p.id
		LEFT JOIN role_bindings b ON b.principal_id = p.id AND b.scope_id = ?2
		WHERE p.kind = ?3
		ORDER BY p.name_key ASC`, identityTime(now), storage.RootScopeID, storage.PrincipalService)
	if err != nil {
		return fail(err)
	}
	defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable

	accounts := []storage.ServiceAccount{}
	for rows.Next() {
		var a storage.ServiceAccount
		var disabledAt, lastUsedAt, nextExpiry, lastExpired string
		if err := rows.Scan(&a.ID, &a.Kind, &a.Name, &disabledAt, &a.Declared, &a.Role, &lastUsedAt,
			&a.ActiveTokens, &nextExpiry, &lastExpired); err != nil {
			return fail(err)
		}
		var disabledErr, lastUsedErr, nextErr, expiredErr error
		a.DisabledAt, disabledErr = parseIdentityTime(disabledAt)
		a.LastUsedAt, lastUsedErr = parseIdentityTime(lastUsedAt)
		a.NextTokenExpiry, nextErr = parseIdentityTime(nextExpiry)
		a.LastTokenExpired, expiredErr = parseIdentityTime(lastExpired)
		if err := errors.Join(disabledErr, lastUsedErr, nextErr, expiredErr); err != nil {
			return fail(fmt.Errorf("principal %q: %w", a.ID, err))
		}
		accounts = append(accounts, a)
	}
	if err := rows.Err(); err != nil {
		return fail(err)
	}
	return accounts, nil
}

// CreatePrincipal implements [storage.IdentityStore].
func (s *Store) CreatePrincipal(ctx context.Context, p storage.Principal, role string, identities []storage.ExternalIdentity, at time.Time, by storage.Attribution) error {
	fail := func(err error) error {
		return fmt.Errorf("create principal %q: %w", p.ID, err)
	}

	if err := checkWrite(at, by); err != nil {
		return fail(err)
	}
	if p.Kind != storage.PrincipalUser && p.Kind != storage.PrincipalService {
		return fail(fmt.Errorf("unknown principal kind %q", p.Kind))
	}
	nameKey, err := storage.PrincipalNameKey(p.Name)
	if err != nil {
		return fail(err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback on error path; no-op after commit

	for _, identity := range identities {
		var linked bool
		if err := tx.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM external_identities WHERE issuer = ? AND subject = ?)`,
			identity.Issuer, identity.Subject,
		).Scan(&linked); err != nil {
			return fail(err)
		}
		if linked {
			return fail(storage.ErrIdentityLinked)
		}
	}
	taken, err := principalNameTaken(ctx, tx, p.Kind, nameKey)
	if err != nil {
		return fail(err)
	}
	if taken {
		return fail(storage.ErrNameTaken)
	}
	if role == storage.RoleAdmin {
		administrators, err := otherAdministrators(ctx, tx, "")
		if err != nil {
			return fail(err)
		}
		if administrators == 0 {
			return fail(storage.ErrSetupRequired)
		}
	}

	for _, identity := range identities {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO external_identities (issuer, subject, principal_id) VALUES (?, ?, ?)`,
			identity.Issuer, identity.Subject, p.ID,
		); err != nil {
			return fail(fmt.Errorf("link identity: %w", err))
		}
	}
	if err := insertPrincipal(ctx, tx, p, nameKey); err != nil {
		return fail(err)
	}
	created := storage.AuditEvent{
		At:          at,
		Attribution: by,
		Action:      storage.AuditPrincipalCreated,
		PrincipalID: p.ID,
	}
	if role != "" {
		binding := storage.RoleBinding{PrincipalID: p.ID, ScopeID: storage.RootScopeID, Role: role}
		if err := upsertRoleBinding(ctx, tx, binding); err != nil {
			return fail(err)
		}
		created.ObjectID, created.Detail = binding.ScopeID, binding.Role
	}
	if err := appendAuditEvent(ctx, tx, created); err != nil {
		return fail(err)
	}

	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	return nil
}

// SaveRoleBinding implements [storage.IdentityStore].
func (s *Store) SaveRoleBinding(ctx context.Context, b storage.RoleBinding, at time.Time, by storage.Attribution) error {
	fail := func(err error) error {
		return fmt.Errorf("save role binding for principal %q: %w", b.PrincipalID, err)
	}

	if err := checkWrite(at, by); err != nil {
		return fail(err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback on error path; no-op after commit

	_, found, err := enabledPrincipalKind(ctx, tx, b.PrincipalID)
	if err != nil {
		return fail(err)
	}
	if !found {
		return fail(storage.ErrUnknownPrincipal)
	}

	var scopeExists bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM scopes WHERE id = ?)`, b.ScopeID,
	).Scan(&scopeExists); err != nil {
		return fail(err)
	}
	if !scopeExists {
		return fail(storage.ErrUnknownScope)
	}

	if b.ScopeID == storage.RootScopeID {
		if b.Role != storage.RoleAdmin {
			if err := requireSuccessor(ctx, tx, b.PrincipalID, by.Actor); err != nil {
				return fail(err)
			}
		} else {
			others, err := otherAdministrators(ctx, tx, b.PrincipalID)
			if err != nil {
				return fail(err)
			}
			if others == 0 {
				isAdministrator, err := administers(ctx, tx, b.PrincipalID)
				if err != nil {
					return fail(err)
				}
				if !isAdministrator {
					return fail(storage.ErrSetupRequired)
				}
			}
		}
	}

	var unchanged bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM role_bindings
			WHERE principal_id = ? AND scope_id = ? AND role = ? AND declared = ?)`,
		b.PrincipalID, b.ScopeID, b.Role, b.Declared,
	).Scan(&unchanged); err != nil {
		return fail(err)
	}
	if unchanged {
		return nil
	}

	if err := upsertRoleBinding(ctx, tx, b); err != nil {
		return fail(err)
	}
	if err := appendAuditEvent(ctx, tx, storage.AuditEvent{
		At:          at,
		Attribution: by,
		Action:      storage.AuditRoleBindingSaved,
		PrincipalID: b.PrincipalID,
		ObjectID:    b.ScopeID,
		Detail:      b.Role,
	}); err != nil {
		return fail(err)
	}

	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	return nil
}

// DeleteRoleBinding implements [storage.IdentityStore].
func (s *Store) DeleteRoleBinding(ctx context.Context, principalID, scopeID string, at time.Time, by storage.Attribution) error {
	fail := func(err error) error {
		return fmt.Errorf("delete role binding of principal %q: %w", principalID, err)
	}

	if err := checkWrite(at, by); err != nil {
		return fail(err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback on error path; no-op after commit

	if scopeID == storage.RootScopeID {
		if err := requireSuccessor(ctx, tx, principalID, by.Actor); err != nil {
			return fail(err)
		}
	}

	var role string
	err = tx.QueryRowContext(ctx,
		`DELETE FROM role_bindings WHERE principal_id = ? AND scope_id = ? RETURNING role`,
		principalID, scopeID,
	).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fail(err)
	}

	if err := appendAuditEvent(ctx, tx, storage.AuditEvent{
		At:          at,
		Attribution: by,
		Action:      storage.AuditRoleBindingDeleted,
		PrincipalID: principalID,
		ObjectID:    scopeID,
		Detail:      role,
	}); err != nil {
		return fail(err)
	}

	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	return nil
}

// DisablePrincipal implements [storage.IdentityStore].
func (s *Store) DisablePrincipal(ctx context.Context, id string, at time.Time, by storage.Attribution) error {
	fail := func(err error) error {
		return fmt.Errorf("disable principal %q: %w", id, err)
	}

	if err := checkWrite(at, by); err != nil {
		return fail(err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback on error path; no-op after commit

	var disabledAt string
	err = tx.QueryRowContext(ctx,
		`SELECT disabled_at FROM principals WHERE id = ?`, id).Scan(&disabledAt)
	if errors.Is(err, sql.ErrNoRows) {
		return fail(storage.ErrUnknownPrincipal)
	}
	if err != nil {
		return fail(err)
	}
	if disabledAt != "" {
		return nil
	}

	if err := requireSuccessor(ctx, tx, id, by.Actor); err != nil {
		return fail(err)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE principals SET disabled_at = ? WHERE id = ?`, identityTime(at), id); err != nil {
		return fail(err)
	}
	if err := deleteAuthSessionsOf(ctx, tx, id); err != nil {
		return fail(err)
	}
	if _, err := revokeAPITokensOf(ctx, tx, id, at); err != nil {
		return fail(err)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM single_use_tokens WHERE principal_id = ? AND used_at = ''`, id); err != nil {
		return fail(fmt.Errorf("delete unused single-use tokens: %w", err))
	}
	if err := appendAuditEvent(ctx, tx, storage.AuditEvent{
		At:          at,
		Attribution: by,
		Action:      storage.AuditPrincipalDisabled,
		PrincipalID: id,
	}); err != nil {
		return fail(err)
	}

	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	return nil
}

func scanPrincipal(row *sql.Row) (storage.Principal, bool, error) {
	var p storage.Principal
	var disabledAt string
	err := row.Scan(&p.ID, &p.Kind, &p.Name, &disabledAt, &p.Declared)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.Principal{}, false, nil
	}
	if err != nil {
		return storage.Principal{}, false, err
	}
	if p.DisabledAt, err = parseIdentityTime(disabledAt); err != nil {
		return storage.Principal{}, false, err
	}
	return p, true, nil
}

func enabledPrincipalKind(ctx context.Context, tx *sql.Tx, id string) (kind string, found bool, err error) {
	err = tx.QueryRowContext(ctx,
		`SELECT kind FROM principals WHERE id = ? AND disabled_at = ''`, id).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read principal kind: %w", err)
	}
	return kind, true, nil
}

func principalNameTaken(ctx context.Context, tx *sql.Tx, kind, nameKey string) (bool, error) {
	var taken bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM principals WHERE kind = ? AND name_key = ?)`,
		kind, nameKey,
	).Scan(&taken); err != nil {
		return false, fmt.Errorf("look up principal name: %w", err)
	}
	return taken, nil
}

// insertPrincipal appends no audit event.
func insertPrincipal(ctx context.Context, tx *sql.Tx, p storage.Principal, nameKey string) error {
	switch p.ID {
	case "", storage.HostPrincipalID, storage.NetworkPrincipalID, storage.SystemPrincipalID:
		return fmt.Errorf("insert principal: reserved ID %q", p.ID)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO principals (id, kind, name, name_key, disabled_at, declared)
		VALUES (?, ?, ?, ?, ?, ?)`,
		p.ID, p.Kind, p.Name, nameKey, identityTime(p.DisabledAt), p.Declared,
	); err != nil {
		return fmt.Errorf("insert principal: %w", err)
	}
	return nil
}

func administers(ctx context.Context, tx *sql.Tx, principalID string) (bool, error) {
	var holds bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM principals p
			JOIN role_bindings b ON b.principal_id = p.id
			WHERE p.id = ? AND p.disabled_at = '' AND b.scope_id = ? AND b.role = ?)`,
		principalID, storage.RootScopeID, storage.RoleAdmin,
	).Scan(&holds); err != nil {
		return false, fmt.Errorf("check administrator: %w", err)
	}
	return holds, nil
}

// otherAdministrators counts every administrator when principalID is empty.
func otherAdministrators(ctx context.Context, tx *sql.Tx, principalID string) (int, error) {
	var count int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM principals p
		JOIN role_bindings b ON b.principal_id = p.id
		WHERE p.id <> ? AND p.disabled_at = '' AND b.scope_id = ? AND b.role = ?`,
		principalID, storage.RootScopeID, storage.RoleAdmin,
	).Scan(&count); err != nil {
		return 0, fmt.Errorf("count administrators: %w", err)
	}
	return count, nil
}

// requireSuccessor refuses to let actor end the administratorship of
// principalID without an adequate successor.
func requireSuccessor(ctx context.Context, tx *sql.Tx, principalID, actor string) error {
	var isAdministrator, hasOther, ownPassword, otherPassword, actorDeclared bool
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(p.id = ?1), 0),
			COALESCE(MAX(p.id <> ?1), 0),
			COALESCE(MAX(p.id = ?1 AND `+hasPassword+`), 0),
			COALESCE(MAX(p.id <> ?1 AND `+hasPassword+`), 0),
			COALESCE(MAX(p.id <> ?1 AND p.id = ?2 AND b.declared <> 0), 0)
		FROM principals p
		JOIN role_bindings b ON b.principal_id = p.id
		WHERE p.disabled_at = '' AND b.scope_id = ?3 AND b.role = ?4`,
		principalID, actor, storage.RootScopeID, storage.RoleAdmin,
	).Scan(&isAdministrator, &hasOther, &ownPassword, &otherPassword, &actorDeclared); err != nil {
		return fmt.Errorf("look for another administrator: %w", err)
	}

	switch {
	case !isAdministrator:
		return nil
	case !hasOther:
		return storage.ErrLastAdministrator
	// A declared actor needs no password: its request proves that it can act,
	// and the configuration keeps its account.
	case !ownPassword || otherPassword || actorDeclared:
		return nil
	default:
		return storage.ErrLastPasswordAdministrator
	}
}

// upsertRoleBinding appends no audit event.
func upsertRoleBinding(ctx context.Context, tx *sql.Tx, b storage.RoleBinding) error {
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO role_bindings (principal_id, scope_id, role, declared)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (principal_id, scope_id) DO UPDATE SET
			role     = excluded.role,
			declared = excluded.declared`,
		b.PrincipalID, b.ScopeID, b.Role, b.Declared,
	); err != nil {
		return fmt.Errorf("upsert role binding: %w", err)
	}
	return nil
}
