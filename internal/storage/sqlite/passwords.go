package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/sortie-ai/sortie/internal/storage"
)

var _ storage.PasswordStore = (*Store)(nil)

// GetPassword implements [storage.PasswordStore].
func (s *Store) GetPassword(ctx context.Context, userName string) (storage.Password, bool, error) {
	nameKey, err := storage.PrincipalNameKey(userName)
	if err != nil {
		return storage.Password{}, false, nil
	}

	var password storage.Password
	var lastFailureAt string
	err = s.db.QueryRowContext(ctx,
		`SELECT passwords.principal_id, passwords.hash, passwords.failures, passwords.last_failure_at
		FROM passwords
		JOIN principals ON principals.id = passwords.principal_id
		WHERE principals.kind = ? AND principals.name_key = ? AND principals.disabled_at = ''`,
		storage.PrincipalUser, nameKey,
	).Scan(&password.PrincipalID, &password.Hash, &password.Failures, &lastFailureAt)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.Password{}, false, nil
	}
	if err != nil {
		return storage.Password{}, false, fmt.Errorf("get password: %w", err)
	}

	password.LastFailureAt, err = parseIdentityTime(lastFailureAt)
	if err != nil {
		return storage.Password{}, false, fmt.Errorf("get password of principal %q: %w", password.PrincipalID, err)
	}
	return password, true, nil
}

// CountFailedSignIn implements [storage.PasswordStore].
func (s *Store) CountFailedSignIn(ctx context.Context, principalID string, seen int, at time.Time) (bool, error) {
	if at.IsZero() {
		return false, fmt.Errorf("count failed sign-in of principal %q: zero time", principalID)
	}

	update, err := s.db.ExecContext(ctx,
		`UPDATE passwords SET failures = failures + 1, last_failure_at = ?
		WHERE principal_id = ? AND failures = ?`,
		identityTime(at), principalID, seen)
	if err != nil {
		return false, fmt.Errorf("count failed sign-in of principal %q: %w", principalID, err)
	}
	counted, err := update.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("count failed sign-in of principal %q: %w", principalID, err)
	}
	return counted > 0, nil
}

// ClearFailedSignIns implements [storage.PasswordStore].
func (s *Store) ClearFailedSignIns(ctx context.Context, principalID string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE passwords SET failures = 0, last_failure_at = '' WHERE principal_id = ?`, principalID)
	if err != nil {
		return fmt.Errorf("clear failed sign-ins of principal %q: %w", principalID, err)
	}
	return nil
}

func upsertPassword(ctx context.Context, tx *sql.Tx, principalID, hash string) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO passwords (principal_id, hash, failures, last_failure_at)
		VALUES (?, ?, 0, '')
		ON CONFLICT (principal_id) DO UPDATE SET
			hash            = excluded.hash,
			failures        = excluded.failures,
			last_failure_at = excluded.last_failure_at`,
		principalID, hash)
	if err != nil {
		return fmt.Errorf("save password of principal %q: %w", principalID, err)
	}
	return nil
}
