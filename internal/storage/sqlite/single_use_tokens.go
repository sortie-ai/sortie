package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/sortie-ai/sortie/internal/storage"
)

var _ storage.SingleUseTokenStore = (*Store)(nil)

// ReplaceSingleUseToken implements [storage.SingleUseTokenStore].
func (s *Store) ReplaceSingleUseToken(ctx context.Context, token storage.SingleUseToken, at time.Time, by storage.Attribution) error {
	setup := token.Purpose == storage.PurposeSetup
	owner, expiresAt := token.PrincipalID, token.ExpiresAt
	if setup {
		owner = ""
	}

	if at.IsZero() {
		return fmt.Errorf("replace single-use token for principal %q: zero time", owner)
	}
	if by.Actor == "" && !setup {
		return fmt.Errorf("replace single-use token for principal %q: empty actor", owner)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin replace single-use token for principal %q: %w", owner, err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback on error path; no-op after commit

	if err := checkTokenOwner(ctx, tx, token.Purpose, owner); err != nil {
		return fmt.Errorf("replace single-use token for principal %q: %w", owner, err)
	}

	hash := hex.EncodeToString(token.Hash[:])
	var unchanged bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM single_use_tokens
		WHERE token_hash = ? AND purpose = ? AND principal_id = ? AND expires_at = ? AND used_at = '')`,
		hash, token.Purpose, owner, identityTime(expiresAt),
	).Scan(&unchanged); err != nil {
		return fmt.Errorf("read single-use token for principal %q: %w", owner, err)
	}
	if unchanged {
		return nil
	}

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM single_use_tokens WHERE principal_id = ? AND used_at = ''`, owner); err != nil {
		return fmt.Errorf("delete unused single-use token for principal %q: %w", owner, err)
	}

	var spent bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM single_use_tokens WHERE token_hash = ?)`, hash,
	).Scan(&spent); err != nil {
		return fmt.Errorf("read single-use token for principal %q: %w", owner, err)
	}
	if spent {
		return fmt.Errorf("replace single-use token for principal %q: %w", owner, storage.ErrTokenSpent)
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO single_use_tokens (token_hash, purpose, principal_id, expires_at, used_at)
		VALUES (?, ?, ?, ?, '')`,
		hash, token.Purpose, owner, identityTime(expiresAt),
	); err != nil {
		return fmt.Errorf("insert single-use token for principal %q: %w", owner, err)
	}

	if by.Actor != "" {
		if err := appendAuditEvent(ctx, tx, storage.AuditEvent{
			At:          at,
			Attribution: by,
			Action:      storage.AuditSingleUseTokenIssued,
			PrincipalID: owner,
			Detail:      token.Purpose,
		}); err != nil {
			return fmt.Errorf("replace single-use token for principal %q: %w", owner, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit replace single-use token for principal %q: %w", owner, err)
	}
	return nil
}

// ExchangeSetupToken implements [storage.SingleUseTokenStore].
func (s *Store) ExchangeSetupToken(ctx context.Context, hash [sha256.Size]byte, admin storage.Principal, passwordHash string, at time.Time) error {
	if err := checkExchange(passwordHash, at); err != nil {
		return fmt.Errorf("exchange setup token for principal %q: %w", admin.ID, err)
	}
	nameKey, err := storage.PrincipalNameKey(admin.Name)
	if err != nil {
		return fmt.Errorf("exchange setup token for principal %q: %w", admin.ID, err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin exchange setup token for principal %q: %w", admin.ID, err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback on error path; no-op after commit

	administrators, err := otherAdministrators(ctx, tx, "")
	if err != nil {
		return fmt.Errorf("exchange setup token for principal %q: %w", admin.ID, err)
	}
	if administrators > 0 {
		return fmt.Errorf("exchange setup token for principal %q: %w", admin.ID, storage.ErrTokenSpent)
	}

	var expiresAt string
	err = tx.QueryRowContext(ctx,
		`UPDATE single_use_tokens SET used_at = ?
		WHERE token_hash = ? AND purpose = ? AND used_at = '' AND (expires_at = '' OR expires_at > ?)
		RETURNING expires_at`,
		identityTime(at), hex.EncodeToString(hash[:]), storage.PurposeSetup, identityTime(at),
	).Scan(&expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("exchange setup token for principal %q: %w", admin.ID, storage.ErrTokenSpent)
	}
	if err != nil {
		return fmt.Errorf("spend setup token for principal %q: %w", admin.ID, err)
	}
	// The expiry condition compares text, which damaged text sorting after the
	// given time would pass.
	if _, err := parseIdentityTime(expiresAt); err != nil {
		return fmt.Errorf("exchange setup token for principal %q: %w", admin.ID, err)
	}

	taken, err := principalNameTaken(ctx, tx, storage.PrincipalUser, nameKey)
	if err != nil {
		return fmt.Errorf("exchange setup token for principal %q: %w", admin.ID, err)
	}
	if taken {
		return fmt.Errorf("exchange setup token for principal %q: %w", admin.ID, storage.ErrNameTaken)
	}

	user := storage.Principal{ID: admin.ID, Kind: storage.PrincipalUser, Name: admin.Name}
	if err := insertPrincipal(ctx, tx, user, nameKey); err != nil {
		return fmt.Errorf("exchange setup token for principal %q: %w", admin.ID, err)
	}
	if err := upsertPassword(ctx, tx, admin.ID, passwordHash); err != nil {
		return fmt.Errorf("exchange setup token for principal %q: %w", admin.ID, err)
	}
	binding := storage.RoleBinding{PrincipalID: admin.ID, ScopeID: storage.RootScopeID, Role: storage.RoleAdmin}
	if err := upsertRoleBinding(ctx, tx, binding); err != nil {
		return fmt.Errorf("exchange setup token for principal %q: %w", admin.ID, err)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE auth_state SET mode = ? WHERE id = 1`, storage.AuthModeOn); err != nil {
		return fmt.Errorf("turn authentication on for principal %q: %w", admin.ID, err)
	}

	if err := appendAuditEvent(ctx, tx, storage.AuditEvent{
		At:          at,
		Attribution: storage.Attribution{Actor: admin.ID},
		Action:      storage.AuditSingleUseTokenExchanged,
		PrincipalID: admin.ID,
		Detail:      storage.PurposeSetup,
	}); err != nil {
		return fmt.Errorf("exchange setup token for principal %q: %w", admin.ID, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit exchange setup token for principal %q: %w", admin.ID, err)
	}
	return nil
}

// GetSingleUseToken implements [storage.SingleUseTokenStore].
func (s *Store) GetSingleUseToken(ctx context.Context, hash [sha256.Size]byte, now time.Time) (storage.SingleUseToken, bool, error) {
	if now.IsZero() {
		return storage.SingleUseToken{}, false, errors.New("get single-use token: zero time")
	}

	token := storage.SingleUseToken{Hash: hash}
	var expiresAt string
	err := s.db.QueryRowContext(ctx,
		`SELECT purpose, principal_id, expires_at
		FROM single_use_tokens
		WHERE token_hash = ? AND used_at = '' AND (
			(purpose = ? AND (expires_at = '' OR expires_at > ?) AND NOT `+administratorExists+`)
			OR (purpose IN (?, ?) AND expires_at > ?
				AND EXISTS (SELECT 1 FROM principals
					WHERE principals.id = single_use_tokens.principal_id AND principals.disabled_at = '')))`,
		hex.EncodeToString(hash[:]),
		storage.PurposeSetup, identityTime(now), storage.RootScopeID, storage.RoleAdmin,
		storage.PurposeInvite, storage.PurposeReset, identityTime(now),
	).Scan(&token.Purpose, &token.PrincipalID, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.SingleUseToken{}, false, nil
	}
	if err != nil {
		return storage.SingleUseToken{}, false, fmt.Errorf("get single-use token: %w", err)
	}

	token.ExpiresAt, err = parseIdentityTime(expiresAt)
	if err != nil {
		return storage.SingleUseToken{}, false, fmt.Errorf("get single-use token of principal %q: %w", token.PrincipalID, err)
	}
	return token, true, nil
}

// ExchangeInvite implements [storage.SingleUseTokenStore].
func (s *Store) ExchangeInvite(ctx context.Context, hash [sha256.Size]byte, passwordHash string, at time.Time) (string, error) {
	if err := checkExchange(passwordHash, at); err != nil {
		return "", fmt.Errorf("exchange invite: %w", err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("begin exchange invite: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback on error path; no-op after commit

	var principalID, purpose, expiresAt string
	err = tx.QueryRowContext(ctx,
		`UPDATE single_use_tokens SET used_at = ?
		WHERE token_hash = ? AND purpose IN (?, ?) AND used_at = '' AND expires_at > ?
			AND EXISTS (SELECT 1 FROM principals
				WHERE principals.id = single_use_tokens.principal_id AND principals.disabled_at = '')
		RETURNING principal_id, purpose, expires_at`,
		identityTime(at), hex.EncodeToString(hash[:]), storage.PurposeInvite, storage.PurposeReset, identityTime(at),
	).Scan(&principalID, &purpose, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("exchange invite: %w", storage.ErrTokenSpent)
	}
	if err != nil {
		return "", fmt.Errorf("spend invite: %w", err)
	}
	// The expiry condition compares text, which damaged text sorting after the
	// given time would pass.
	if _, err := parseIdentityTime(expiresAt); err != nil {
		return "", fmt.Errorf("exchange invite of principal %q: %w", principalID, err)
	}

	var replacesPassword bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM passwords WHERE principal_id = ?)`, principalID,
	).Scan(&replacesPassword); err != nil {
		return "", fmt.Errorf("exchange invite of principal %q: %w", principalID, err)
	}
	if err := upsertPassword(ctx, tx, principalID, passwordHash); err != nil {
		return "", fmt.Errorf("exchange invite of principal %q: %w", principalID, err)
	}
	if err := deleteAuthSessionsOf(ctx, tx, principalID); err != nil {
		return "", fmt.Errorf("exchange invite of principal %q: %w", principalID, err)
	}

	if err := appendAuditEvent(ctx, tx, storage.AuditEvent{
		At:          at,
		Attribution: storage.Attribution{Actor: principalID},
		Action:      storage.AuditSingleUseTokenExchanged,
		PrincipalID: principalID,
		Detail:      purpose,
	}); err != nil {
		return "", fmt.Errorf("exchange invite of principal %q: %w", principalID, err)
	}

	// Whoever knew the replaced password may have created a token.
	if replacesPassword {
		tokenIDs, err := revokeAPITokensOf(ctx, tx, principalID, at)
		if err != nil {
			return "", fmt.Errorf("exchange invite of principal %q: %w", principalID, err)
		}
		for _, tokenID := range tokenIDs {
			if err := appendAuditEvent(ctx, tx, storage.AuditEvent{
				At:          at,
				Attribution: storage.Attribution{Actor: principalID},
				Action:      storage.AuditAPITokenRevoked,
				PrincipalID: principalID,
				ObjectID:    tokenID,
			}); err != nil {
				return "", fmt.Errorf("exchange invite of principal %q: %w", principalID, err)
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("commit exchange invite of principal %q: %w", principalID, err)
	}
	return principalID, nil
}

// checkExchange refuses a password hash that is not argon2id, the only
// secret-derived value that reaches the store as a string.
func checkExchange(passwordHash string, at time.Time) error {
	if at.IsZero() {
		return errors.New("zero time")
	}
	if !strings.HasPrefix(passwordHash, "$argon2id$") {
		return errors.New("password hash is not argon2id")
	}
	return nil
}

func checkTokenOwner(ctx context.Context, tx *sql.Tx, purpose, owner string) error {
	if purpose == storage.PurposeSetup {
		administrators, err := otherAdministrators(ctx, tx, "")
		if err != nil {
			return err
		}
		if administrators > 0 {
			return storage.ErrSetupComplete
		}
		return nil
	}

	kind, found, err := enabledPrincipalKind(ctx, tx, owner)
	if err != nil {
		return err
	}
	if !found || kind != storage.PrincipalUser {
		return storage.ErrUnknownPrincipal
	}
	return nil
}
