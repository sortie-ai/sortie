package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/sortie-ai/sortie/internal/storage"
)

var _ storage.APITokenStore = (*Store)(nil)

// CreateAPIToken implements [storage.APITokenStore].
func (s *Store) CreateAPIToken(ctx context.Context, token storage.APIToken, session [sha256.Size]byte, at time.Time, by storage.Attribution) error {
	if err := checkWrite(at, by); err != nil {
		return fmt.Errorf("create api token %q: %w", token.ID, err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin create api token %q: %w", token.ID, err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback on error path; no-op after commit

	_, found, err := enabledPrincipalKind(ctx, tx, token.PrincipalID)
	if err != nil {
		return fmt.Errorf("create api token %q for principal %q: %w", token.ID, token.PrincipalID, err)
	}
	if !found {
		return fmt.Errorf("create api token %q for principal %q: %w", token.ID, token.PrincipalID, storage.ErrUnknownPrincipal)
	}

	if session != [sha256.Size]byte{} {
		// A reset or a sign-out can commit after the caller's session was
		// checked, so it is read again in the transaction that stores the token.
		var live bool
		if err := tx.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM auth_sessions WHERE id_hash = ? AND principal_id = ?)`,
			hex.EncodeToString(session[:]), token.PrincipalID,
		).Scan(&live); err != nil {
			return fmt.Errorf("create api token %q for principal %q: %w", token.ID, token.PrincipalID, err)
		}
		if !live {
			return fmt.Errorf("create api token %q for principal %q: %w", token.ID, token.PrincipalID, storage.ErrSessionEnded)
		}
	}

	token.RevokedAt = time.Time{}
	if err := insertAPIToken(ctx, tx, token, at); err != nil {
		return err
	}

	if err := appendAuditEvent(ctx, tx, storage.AuditEvent{
		At:          at,
		Attribution: by,
		Action:      storage.AuditAPITokenCreated,
		PrincipalID: token.PrincipalID,
		ObjectID:    token.ID,
	}); err != nil {
		return fmt.Errorf("create api token %q for principal %q: %w", token.ID, token.PrincipalID, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit create api token %q for principal %q: %w", token.ID, token.PrincipalID, err)
	}
	return nil
}

// insertAPIToken appends no audit event. It takes at as the creation time of the
// token and ignores token.CreatedAt.
func insertAPIToken(ctx context.Context, tx *sql.Tx, token storage.APIToken, at time.Time) error {
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO api_tokens (id, principal_id, name, prefix, token_hash, role_cap, created_at, expires_at, last_used_at, revoked_at, declared)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		token.ID, token.PrincipalID, token.Name, token.Prefix, hex.EncodeToString(token.Hash[:]), token.RoleCap,
		identityTime(at), identityTime(token.ExpiresAt), identityTime(token.LastUsedAt), identityTime(token.RevokedAt), token.Declared,
	); err != nil {
		return fmt.Errorf("insert api token %q for principal %q: %w", token.ID, token.PrincipalID, err)
	}
	return nil
}

// GetAPIToken implements [storage.APITokenStore].
func (s *Store) GetAPIToken(ctx context.Context, hash [sha256.Size]byte, now time.Time) (storage.APIToken, bool, error) {
	if now.IsZero() {
		return storage.APIToken{}, false, errors.New("get api token: zero time")
	}

	token := storage.APIToken{Hash: hash}
	var createdAt, expiresAt, lastUsedAt string
	err := s.db.QueryRowContext(ctx,
		`SELECT api_tokens.id, api_tokens.principal_id, api_tokens.name, api_tokens.prefix, api_tokens.role_cap,
			api_tokens.created_at, api_tokens.expires_at, api_tokens.last_used_at, api_tokens.declared
		FROM api_tokens
		JOIN principals ON principals.id = api_tokens.principal_id
		WHERE api_tokens.token_hash = ? AND api_tokens.revoked_at = ''
			AND (api_tokens.expires_at = '' OR api_tokens.expires_at > ?)
			AND principals.disabled_at = ''`,
		hex.EncodeToString(hash[:]), identityTime(now),
	).Scan(&token.ID, &token.PrincipalID, &token.Name, &token.Prefix, &token.RoleCap,
		&createdAt, &expiresAt, &lastUsedAt, &token.Declared)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.APIToken{}, false, nil
	}
	if err != nil {
		return storage.APIToken{}, false, fmt.Errorf("get api token: %w", err)
	}

	var createdErr, expiresErr, lastUsedErr error
	token.CreatedAt, createdErr = parseIdentityTime(createdAt)
	token.ExpiresAt, expiresErr = parseIdentityTime(expiresAt)
	token.LastUsedAt, lastUsedErr = parseIdentityTime(lastUsedAt)
	if err := errors.Join(createdErr, expiresErr, lastUsedErr); err != nil {
		return storage.APIToken{}, false, fmt.Errorf("get api token %q: %w", token.ID, err)
	}
	return token, true, nil
}

// ListAPITokens implements [storage.APITokenStore].
func (s *Store) ListAPITokens(ctx context.Context, principalID string) ([]storage.APIToken, error) {
	fail := func(err error) ([]storage.APIToken, error) {
		return nil, fmt.Errorf("list api tokens of principal %q: %w", principalID, err)
	}

	rows, err := s.db.QueryContext(ctx,
		`SELECT id, principal_id, name, prefix, role_cap, created_at, expires_at, last_used_at, revoked_at, declared
		FROM api_tokens
		WHERE principal_id = ?
		ORDER BY name COLLATE NOCASE ASC, id ASC`, principalID)
	if err != nil {
		return fail(err)
	}
	defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable

	tokens := []storage.APIToken{}
	for rows.Next() {
		var token storage.APIToken
		var createdAt, expiresAt, lastUsedAt, revokedAt string
		if err := rows.Scan(&token.ID, &token.PrincipalID, &token.Name, &token.Prefix, &token.RoleCap,
			&createdAt, &expiresAt, &lastUsedAt, &revokedAt, &token.Declared); err != nil {
			return fail(err)
		}
		var createdErr, expiresErr, lastUsedErr, revokedErr error
		token.CreatedAt, createdErr = parseIdentityTime(createdAt)
		token.ExpiresAt, expiresErr = parseIdentityTime(expiresAt)
		token.LastUsedAt, lastUsedErr = parseIdentityTime(lastUsedAt)
		token.RevokedAt, revokedErr = parseIdentityTime(revokedAt)
		if err := errors.Join(createdErr, expiresErr, lastUsedErr, revokedErr); err != nil {
			return fail(fmt.Errorf("token %q: %w", token.ID, err))
		}
		tokens = append(tokens, token)
	}
	if err := rows.Err(); err != nil {
		return fail(err)
	}
	return tokens, nil
}

// TouchAPIToken implements [storage.APITokenStore].
func (s *Store) TouchAPIToken(ctx context.Context, id string, at, unusedSince time.Time) error {
	if at.IsZero() || unusedSince.IsZero() {
		return fmt.Errorf("touch api token %q: zero time", id)
	}

	if _, err := s.db.ExecContext(ctx,
		`UPDATE api_tokens SET last_used_at = ? WHERE id = ? AND last_used_at <= ?`,
		identityTime(at), id, identityTime(unusedSince),
	); err != nil {
		return fmt.Errorf("touch api token %q: %w", id, err)
	}
	return nil
}

// RevokeAPIToken implements [storage.APITokenStore].
func (s *Store) RevokeAPIToken(ctx context.Context, principalID, id string, at time.Time, by storage.Attribution) error {
	if err := checkWrite(at, by); err != nil {
		return fmt.Errorf("revoke api token %q: %w", id, err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin revoke api token %q: %w", id, err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback on error path; no-op after commit

	update, err := tx.ExecContext(ctx,
		`UPDATE api_tokens SET revoked_at = ?
		WHERE id = ? AND principal_id = ? AND revoked_at = ''`,
		identityTime(at), id, principalID)
	if err != nil {
		return fmt.Errorf("revoke api token %q of principal %q: %w", id, principalID, err)
	}
	revoked, err := update.RowsAffected()
	if err != nil {
		return fmt.Errorf("revoke api token %q of principal %q: %w", id, principalID, err)
	}
	if revoked == 0 {
		var exists bool
		if err := tx.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM api_tokens WHERE id = ? AND principal_id = ?)`,
			id, principalID,
		).Scan(&exists); err != nil {
			return fmt.Errorf("revoke api token %q of principal %q: %w", id, principalID, err)
		}
		if !exists {
			return fmt.Errorf("revoke api token %q of principal %q: %w", id, principalID, storage.ErrUnknownToken)
		}
		return nil
	}

	if err := appendAuditEvent(ctx, tx, storage.AuditEvent{
		At:          at,
		Attribution: by,
		Action:      storage.AuditAPITokenRevoked,
		PrincipalID: principalID,
		ObjectID:    id,
	}); err != nil {
		return fmt.Errorf("revoke api token %q of principal %q: %w", id, principalID, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit revoke api token %q of principal %q: %w", id, principalID, err)
	}
	return nil
}

// revokeAPITokensOf revokes every token of the principal that is not revoked
// yet, expired ones included, and returns their IDs. It appends no audit event.
func revokeAPITokensOf(ctx context.Context, tx *sql.Tx, principalID string, at time.Time) (tokenIDs []string, err error) {
	fail := func(err error) ([]string, error) {
		return nil, fmt.Errorf("revoke api tokens of principal %q: %w", principalID, err)
	}

	rows, err := tx.QueryContext(ctx,
		`UPDATE api_tokens SET revoked_at = ? WHERE principal_id = ? AND revoked_at = '' RETURNING id`,
		identityTime(at), principalID)
	if err != nil {
		return fail(err)
	}
	defer rows.Close() //nolint:errcheck // rows.Err reports what ends the iteration

	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return fail(err)
		}
		tokenIDs = append(tokenIDs, id)
	}
	if err := rows.Err(); err != nil {
		return fail(err)
	}
	return tokenIDs, nil
}
