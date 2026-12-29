package sqlite

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/sortie-ai/sortie/internal/storage"
)

// RecordRequest implements [storage.RequestedActionStore].
func (s *Store) RecordRequest(ctx context.Context, e storage.AuditEvent) error {
	if err := s.commitWithAuditEvent(ctx, e, func(*sql.Tx) error { return nil }); err != nil {
		return fmt.Errorf("record %s request: %w", e.Action, err)
	}
	return nil
}

// commitWithAuditEvent runs change and appends e in one transaction. It refuses
// an e without a time or an actor before change runs.
func (s *Store) commitWithAuditEvent(ctx context.Context, e storage.AuditEvent, change func(*sql.Tx) error) error {
	if err := checkWrite(e.At, e.Attribution); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback on error path; no-op after commit

	if err := change(tx); err != nil {
		return err
	}
	if err := appendAuditEvent(ctx, tx, e); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}

// appendAuditEvent records e in tx, which also holds the stored change e
// describes when there is one, so neither commits without the other.
func appendAuditEvent(ctx context.Context, tx *sql.Tx, e storage.AuditEvent) error {
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO audit_events (at, actor, on_behalf_of, action, principal_id, object_id, detail)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		identityTime(e.At), nullIfEmpty(e.Actor), nullIfEmpty(e.OnBehalfOf), e.Action,
		e.PrincipalID, e.ObjectID, e.Detail,
	); err != nil {
		return fmt.Errorf("append %s audit event: %w", e.Action, err)
	}
	return nil
}
