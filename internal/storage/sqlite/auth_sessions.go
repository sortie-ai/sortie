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

var _ storage.AuthSessionStore = (*Store)(nil)

// CreateAuthSession implements [storage.AuthSessionStore].
func (s *Store) CreateAuthSession(ctx context.Context, session storage.AuthSession, passwordHash string, replaced [sha256.Size]byte) error {
	if session.CreatedAt.IsZero() {
		return fmt.Errorf("create auth session for principal %q: zero creation time", session.PrincipalID)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin create auth session for principal %q: %w", session.PrincipalID, err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback on error path; no-op after commit

	_, found, err := enabledPrincipalKind(ctx, tx, session.PrincipalID)
	if err != nil {
		return fmt.Errorf("create auth session for principal %q: %w", session.PrincipalID, err)
	}
	if !found {
		return fmt.Errorf("create auth session for principal %q: %w", session.PrincipalID, storage.ErrUnknownPrincipal)
	}

	if passwordHash != "" {
		var matches bool
		if err := tx.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM passwords WHERE principal_id = ? AND hash = ?)`,
			session.PrincipalID, passwordHash,
		).Scan(&matches); err != nil {
			return fmt.Errorf("check password of principal %q: %w", session.PrincipalID, err)
		}
		if !matches {
			return fmt.Errorf("create auth session for principal %q: %w", session.PrincipalID, storage.ErrPasswordChanged)
		}
	}

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM auth_sessions WHERE id_hash = ? OR expires_at <= ?`,
		hex.EncodeToString(replaced[:]), identityTime(session.CreatedAt),
	); err != nil {
		return fmt.Errorf("delete replaced and expired auth sessions for principal %q: %w", session.PrincipalID, err)
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO auth_sessions (id_hash, principal_id, method, created_at, last_used_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		hex.EncodeToString(session.IDHash[:]), session.PrincipalID, session.Method,
		identityTime(session.CreatedAt), identityTime(session.LastUsedAt), identityTime(session.ExpiresAt),
	); err != nil {
		return fmt.Errorf("insert auth session for principal %q: %w", session.PrincipalID, err)
	}

	if err := appendAuditEvent(ctx, tx, storage.AuditEvent{
		At:          session.CreatedAt,
		Attribution: storage.Attribution{Actor: session.PrincipalID},
		Action:      storage.AuditSignedIn,
		PrincipalID: session.PrincipalID,
	}); err != nil {
		return fmt.Errorf("create auth session for principal %q: %w", session.PrincipalID, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit create auth session for principal %q: %w", session.PrincipalID, err)
	}
	return nil
}

// GetAuthSession implements [storage.AuthSessionStore].
func (s *Store) GetAuthSession(ctx context.Context, idHash [sha256.Size]byte, now time.Time) (storage.AuthSession, bool, error) {
	if now.IsZero() {
		return storage.AuthSession{}, false, errors.New("get auth session: zero time")
	}

	session := storage.AuthSession{IDHash: idHash}
	var createdAt, lastUsedAt, expiresAt string
	err := s.db.QueryRowContext(ctx,
		`SELECT auth_sessions.principal_id, auth_sessions.method, auth_sessions.created_at,
			auth_sessions.last_used_at, auth_sessions.expires_at
		FROM auth_sessions
		JOIN principals ON principals.id = auth_sessions.principal_id
		WHERE auth_sessions.id_hash = ? AND auth_sessions.expires_at > ? AND principals.disabled_at = ''`,
		hex.EncodeToString(idHash[:]), identityTime(now),
	).Scan(&session.PrincipalID, &session.Method, &createdAt, &lastUsedAt, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.AuthSession{}, false, nil
	}
	if err != nil {
		return storage.AuthSession{}, false, fmt.Errorf("get auth session: %w", err)
	}

	var createdErr, lastUsedErr, expiresErr error
	session.CreatedAt, createdErr = parseIdentityTime(createdAt)
	session.LastUsedAt, lastUsedErr = parseIdentityTime(lastUsedAt)
	session.ExpiresAt, expiresErr = parseIdentityTime(expiresAt)
	if err := errors.Join(createdErr, lastUsedErr, expiresErr); err != nil {
		return storage.AuthSession{}, false, fmt.Errorf("get auth session of principal %q: %w", session.PrincipalID, err)
	}
	return session, true, nil
}

// TouchAuthSession implements [storage.AuthSessionStore].
func (s *Store) TouchAuthSession(ctx context.Context, idHash [sha256.Size]byte, at, unusedSince time.Time) error {
	if at.IsZero() || unusedSince.IsZero() {
		return errors.New("touch auth session: zero time")
	}

	if _, err := s.db.ExecContext(ctx,
		`UPDATE auth_sessions SET last_used_at = ? WHERE id_hash = ? AND last_used_at <= ?`,
		identityTime(at), hex.EncodeToString(idHash[:]), identityTime(unusedSince),
	); err != nil {
		return fmt.Errorf("touch auth session: %w", err)
	}
	return nil
}

// DeleteAuthSession implements [storage.AuthSessionStore].
func (s *Store) DeleteAuthSession(ctx context.Context, idHash [sha256.Size]byte, at time.Time, by storage.Attribution) error {
	if err := checkWrite(at, by); err != nil {
		return fmt.Errorf("delete auth session: %w", err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete auth session: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback on error path; no-op after commit

	var principalID string
	err = tx.QueryRowContext(ctx,
		`DELETE FROM auth_sessions WHERE id_hash = ? RETURNING principal_id`,
		hex.EncodeToString(idHash[:]),
	).Scan(&principalID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("delete auth session: %w", err)
	}

	if err := appendAuditEvent(ctx, tx, storage.AuditEvent{
		At:          at,
		Attribution: by,
		Action:      storage.AuditSignedOut,
		PrincipalID: principalID,
	}); err != nil {
		return fmt.Errorf("delete auth session of principal %q: %w", principalID, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit delete auth session of principal %q: %w", principalID, err)
	}
	return nil
}

func deleteAuthSessionsOf(ctx context.Context, tx *sql.Tx, principalID string) error {
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM auth_sessions WHERE principal_id = ?`, principalID); err != nil {
		return fmt.Errorf("delete auth sessions of principal %q: %w", principalID, err)
	}
	return nil
}
