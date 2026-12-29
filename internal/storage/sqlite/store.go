// Package sqlite implements the [storage] contracts on an embedded SQLite
// database through the pure-Go modernc.org/sqlite driver. It owns the
// connection setup, the SQL dialect, and the schema migrations: [Open] opens a
// database for writing and [Store.Migrate] applies the pending migrations,
// while [OpenReadOnly] opens an existing database for reading only.
package sqlite

import (
	"context"
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite" // Register the "sqlite" database/sql driver.

	"github.com/sortie-ai/sortie/internal/storage"
)

var _ storage.Pinger = (*Store)(nil)

// Store provides single-writer access to the SQLite database. All write
// operations must be serialized through a single Store instance. Concurrent
// reads are safe in WAL mode.
type Store struct {
	db *sql.DB
}

// Open creates or opens a SQLite database at the given path and enables WAL
// journal mode. The path ":memory:" produces an in-memory database suitable
// for testing. The caller must call [Store.Close] when the store is no longer
// needed.
func Open(ctx context.Context, path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %q: %w", path, err)
	}

	// SQLite requires a single connection to enforce single-writer
	// semantics and to keep :memory: databases consistent.
	db.SetMaxOpenConns(1)

	// Verify the connection is usable.
	if err := db.PingContext(ctx); err != nil {
		db.Close() //nolint:errcheck,gosec // best-effort cleanup on open failure
		return nil, fmt.Errorf("ping sqlite %q: %w", path, err)
	}

	// Enable WAL mode for concurrent reads with single-writer semantics.
	// QueryRow is required because PRAGMA journal_mode returns the actual
	// mode set, which may differ from the requested mode without error.
	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode); err != nil {
		db.Close() //nolint:errcheck,gosec // best-effort cleanup on open failure
		return nil, fmt.Errorf("enable WAL mode: %w", err)
	}
	// :memory: databases report "memory"; file-backed databases report "wal".
	if mode != "wal" && mode != "memory" {
		db.Close() //nolint:errcheck,gosec // best-effort cleanup on open failure
		return nil, fmt.Errorf("expected journal_mode wal or memory, got %q", mode)
	}

	// Use NORMAL synchronous mode, which is the SQLite-recommended
	// setting for WAL. FULL (the default) adds an extra fsync after
	// every transaction commit; NORMAL skips that sync while remaining
	// safe from corruption. Only power-loss durability is reduced,
	// which is acceptable for retry queues, run history, metrics, and
	// identity records, although a disable or a revoke committed just
	// before a power loss then has to be repeated.
	if _, err := db.ExecContext(ctx, "PRAGMA synchronous=NORMAL"); err != nil {
		db.Close() //nolint:errcheck,gosec // best-effort cleanup on open failure
		return nil, fmt.Errorf("set synchronous=NORMAL: %w", err)
	}

	return &Store{db: db}, nil
}

// OpenReadOnly opens an existing SQLite database at the given path in
// read-only mode by appending ?mode=ro to the DSN. It does not set WAL
// journal mode or run migrations; the database is assumed to be already
// initialized by the orchestrator's [Open] + [Store.Migrate] sequence.
// Write operations on the returned [Store] will fail at the driver level
// with an SQLITE_READONLY error.
//
// The caller must call [Store.Close] when the store is no longer needed.
func OpenReadOnly(ctx context.Context, path string) (*Store, error) {
	dsn := "file:" + path + "?mode=ro"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite read-only %q: %w", path, err)
	}

	db.SetMaxOpenConns(1)

	if err := db.PingContext(ctx); err != nil {
		db.Close() //nolint:errcheck,gosec // best-effort cleanup on open failure
		return nil, fmt.Errorf("ping sqlite read-only %q: %w", path, err)
	}

	return &Store{db: db}, nil
}

// Close closes the underlying database connection.
func (s *Store) Close() error {
	return s.db.Close()
}

// Ping verifies the database connection is alive.
func (s *Store) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}
