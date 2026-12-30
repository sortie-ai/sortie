package sqlite

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Migrate applies all pending schema migrations in order. It creates the
// schema_migrations tracking table if it does not exist. A store with no
// applied migration takes all of them in one transaction, and any other store
// runs each pending migration in its own. Already-applied migrations are
// skipped, making Migrate safe to call on every startup. Migrate must be
// called before any other [Store] operations.
func (s *Store) Migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx,
		`CREATE TABLE IF NOT EXISTS schema_migrations (
			version    INTEGER PRIMARY KEY,
			applied_at TEXT    NOT NULL
		)`); err != nil {
		return fmt.Errorf("create schema_migrations table: %w", err)
	}

	versions := make([]int, len(migrations))
	for i, m := range migrations {
		versions[i] = m.Version
	}
	if !slices.IsSorted(versions) {
		return fmt.Errorf("migrations are not sorted by version: %v", versions)
	}

	applied, err := s.appliedVersions(ctx)
	if err != nil {
		return err
	}

	maxRegistered := versions[len(versions)-1]
	for v := range applied {
		if v > maxRegistered {
			return fmt.Errorf("database has migration %d, but this binary only knows up to %d — refusing to run against a newer schema", v, maxRegistered)
		}
	}

	if len(applied) == 0 {
		return s.applyMigrations(ctx, migrations...)
	}
	for _, m := range migrations {
		if _, ok := applied[m.Version]; ok {
			continue
		}
		if err := s.applyMigrations(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

// ErrNewerSchema reports a store with a migration that this binary does not
// know.
var ErrNewerSchema = errors.New("the database was written by a newer release")

// CheckSchema returns nil only when the store has applied exactly the
// migrations this binary carries, and [ErrNewerSchema] when it has others. It
// writes nothing.
func (s *Store) CheckSchema(ctx context.Context) error {
	applied, err := s.appliedVersions(ctx)
	if err != nil {
		return fmt.Errorf("check schema: %w", err)
	}
	missing := 0
	for _, m := range migrations {
		if _, ok := applied[m.Version]; !ok {
			missing = cmp.Or(missing, m.Version)
		}
		delete(applied, m.Version)
	}
	if len(applied) > 0 {
		return fmt.Errorf("check schema: %w", ErrNewerSchema)
	}
	if missing != 0 {
		return fmt.Errorf("check schema: database lacks migration %d", missing)
	}
	return nil
}

func (s *Store) appliedVersions(ctx context.Context) (map[int]struct{}, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT version FROM schema_migrations ORDER BY version")
	if err != nil {
		return nil, fmt.Errorf("query applied migrations: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable

	applied := make(map[int]struct{})
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("scan migration version: %w", err)
		}
		applied[v] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate applied migrations: %w", err)
	}
	return applied, nil
}

// applyMigrations runs the statements of every migration in list and then
// records their versions, all in one transaction. The versions come last
// because the identity migration reads a recorded version as proof that an
// earlier release created the store.
func (s *Store) applyMigrations(ctx context.Context, list ...Migration) error {
	first, last := list[0].Version, list[len(list)-1].Version

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migrations %d to %d: %w", first, last, err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback on error path; no-op after commit

	for _, m := range list {
		if err := execStatements(ctx, tx, m.SQL); err != nil {
			return fmt.Errorf("execute migration %d (%s): %w", m.Version, m.Description, err)
		}
	}

	for _, m := range list {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)",
			m.Version, time.Now().UTC().Format(time.RFC3339),
		); err != nil {
			return fmt.Errorf("record migration %d (%s): %w", m.Version, m.Description, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migrations %d to %d: %w", first, last, err)
	}
	return nil
}

// migrationAppliedAt returns when the migration of the given version was
// applied, in whole seconds. A version that was never applied is an error.
func (s *Store) migrationAppliedAt(ctx context.Context, version int) (time.Time, error) {
	var appliedAt string
	if err := s.db.QueryRowContext(ctx,
		`SELECT applied_at FROM schema_migrations WHERE version = ?`,
		version,
	).Scan(&appliedAt); err != nil {
		return time.Time{}, fmt.Errorf("query applied_at of migration %d: %w", version, err)
	}
	t, err := time.Parse(time.RFC3339, appliedAt)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse applied_at %q of migration %d: %w", appliedAt, version, err)
	}
	return t, nil
}

// execStatements splits a multi-statement SQL string on semicolons and
// executes each non-empty statement individually within the given transaction.
// This is required because database/sql drivers have inconsistent support for
// multi-statement Exec calls.
//
// Limitation: the naive split on ";" does not handle semicolons inside string
// literals. This is safe for DDL statements (CREATE TABLE, CREATE INDEX) but
// would mis-split DML containing literal semicolons.
func execStatements(ctx context.Context, tx *sql.Tx, rawSQL string) error {
	for stmt := range strings.SplitSeq(rawSQL, ";") {
		stmt = strings.TrimSpace(stmt)
		if stmt == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}
