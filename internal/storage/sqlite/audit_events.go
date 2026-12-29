package sqlite

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/sortie-ai/sortie/internal/storage"
)

// appendAuditEvent records e in the transaction of the change it describes, so
// neither commits without the other.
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
