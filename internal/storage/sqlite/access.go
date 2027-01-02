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

var _ storage.AccessStore = (*Store)(nil)

// ReconcileAccess implements [storage.AccessStore]. The store has one
// connection, so decide must not call s, or neither call returns.
func (s *Store) ReconcileAccess(ctx context.Context, now time.Time, decide func(storage.AccessState) (storage.AccessChanges, error)) (storage.AuthState, error) {
	fail := func(err error) (storage.AuthState, error) {
		return storage.AuthState{}, fmt.Errorf("reconcile access: %w", err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback on error path; no-op after commit

	state, err := readAccessState(ctx, tx, now)
	if err != nil {
		return fail(err)
	}
	changes, err := decide(state)
	if err != nil {
		return storage.AuthState{}, err
	}
	if len(changes.Events) == 0 {
		return state.AuthState, nil
	}

	if err := writeAccessChanges(ctx, tx, changes); err != nil {
		return fail(err)
	}
	after, err := readAuthState(ctx, tx)
	if err != nil {
		return fail(err)
	}
	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	return after, nil
}

func readAccessState(ctx context.Context, tx *sql.Tx, now time.Time) (storage.AccessState, error) {
	var state storage.AccessState
	var err error
	if state.AuthState, err = readAuthState(ctx, tx); err != nil {
		return storage.AccessState{}, err
	}
	if state.Accounts, err = listServiceAccounts(ctx, tx, now); err != nil {
		return storage.AccessState{}, err
	}
	if state.Tokens, err = listServiceAccountTokens(ctx, tx); err != nil {
		return storage.AccessState{}, err
	}
	return state, nil
}

// listServiceAccountTokens returns revoked and expired tokens too, each with its hash.
func listServiceAccountTokens(ctx context.Context, tx *sql.Tx) ([]storage.APIToken, error) {
	fail := func(err error) ([]storage.APIToken, error) {
		return nil, fmt.Errorf("list service account tokens: %w", err)
	}

	rows, err := tx.QueryContext(ctx,
		`SELECT t.id, t.principal_id, t.name, t.prefix, t.token_hash, t.role_cap, t.created_at, t.expires_at, t.last_used_at, t.revoked_at, t.declared
		FROM api_tokens t
		JOIN principals p ON p.id = t.principal_id
		WHERE p.kind = ?
		ORDER BY p.name_key ASC, t.name COLLATE NOCASE ASC, t.id ASC`, storage.PrincipalService)
	if err != nil {
		return fail(err)
	}
	defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable

	tokens := []storage.APIToken{}
	for rows.Next() {
		var token storage.APIToken
		var hash, createdAt, expiresAt, lastUsedAt, revokedAt string
		if err := rows.Scan(&token.ID, &token.PrincipalID, &token.Name, &token.Prefix, &hash, &token.RoleCap,
			&createdAt, &expiresAt, &lastUsedAt, &revokedAt, &token.Declared); err != nil {
			return fail(err)
		}
		raw, err := hex.DecodeString(hash)
		if err != nil || len(raw) != sha256.Size {
			return fail(fmt.Errorf("token %q: stored hash is malformed", token.ID))
		}
		copy(token.Hash[:], raw)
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

func writeAccessChanges(ctx context.Context, tx *sql.Tx, changes storage.AccessChanges) error {
	for _, event := range changes.Events {
		if err := checkWrite(event.At, event.Attribution); err != nil {
			return fmt.Errorf("event %q: %w", event.Action, err)
		}
	}

	for _, p := range changes.Principals {
		if err := savePrincipal(ctx, tx, p); err != nil {
			return fmt.Errorf("save principal %q: %w", p.ID, err)
		}
	}
	for _, b := range changes.Bindings {
		if err := upsertRoleBinding(ctx, tx, b); err != nil {
			return fmt.Errorf("save role binding for principal %q: %w", b.PrincipalID, err)
		}
	}
	for _, token := range changes.Tokens {
		if err := saveAPIToken(ctx, tx, token, changes.Events[0].At); err != nil {
			return fmt.Errorf("save api token %q: %w", token.ID, err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE auth_state SET mode = ?, access_revision = ? WHERE id = 1`,
		changes.Mode, changes.Revision,
	); err != nil {
		return fmt.Errorf("save auth state: %w", err)
	}
	// An unused setup token would work again once no administrator remains.
	if _, err := tx.ExecContext(ctx,
		`UPDATE single_use_tokens SET used_at = ? WHERE purpose = ? AND used_at = '' AND `+administratorExists,
		identityTime(changes.Events[0].At), storage.PurposeSetup, storage.RootScopeID, storage.RoleAdmin,
	); err != nil {
		return fmt.Errorf("end setup token: %w", err)
	}
	for _, event := range changes.Events {
		if err := appendAuditEvent(ctx, tx, event); err != nil {
			return err
		}
	}
	return nil
}

func savePrincipal(ctx context.Context, tx *sql.Tx, p storage.Principal) error {
	found, err := updatedRow(tx.ExecContext(ctx,
		`UPDATE principals SET disabled_at = ?, declared = ? WHERE id = ?`,
		identityTime(p.DisabledAt), p.Declared, p.ID))
	if err != nil || found {
		return err
	}
	nameKey, err := storage.PrincipalNameKey(p.Name)
	if err != nil {
		return err
	}
	return insertPrincipal(ctx, tx, p, nameKey)
}

func saveAPIToken(ctx context.Context, tx *sql.Tx, token storage.APIToken, at time.Time) error {
	found, err := updatedRow(tx.ExecContext(ctx,
		`UPDATE api_tokens SET principal_id = ?, name = ?, prefix = ?, role_cap = ?, expires_at = ?, revoked_at = ?, declared = ?
		WHERE id = ?`,
		token.PrincipalID, token.Name, token.Prefix, token.RoleCap,
		identityTime(token.ExpiresAt), identityTime(token.RevokedAt), token.Declared, token.ID))
	if err != nil || found {
		return err
	}
	return insertAPIToken(ctx, tx, token, at)
}

func updatedRow(result sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows > 0, err
}
