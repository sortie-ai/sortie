// Package sqlite implements the [storage] contracts on an embedded SQLite
// database through the pure-Go modernc.org/sqlite driver. It owns the
// connection setup, the SQL dialect, and the schema migrations: [Open] opens a
// database for writing and [Store.Migrate] applies the pending migrations,
// while [OpenReadOnly] opens an existing database for reading only.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	driver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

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
// for testing. A database file that Open creates is readable and writable by
// its owner only, and an existing one keeps its mode. The caller must call
// [Store.Close] when the store is no longer needed.
func Open(ctx context.Context, path string) (*Store, error) {
	if err := createForOwner(path); err != nil {
		return nil, fmt.Errorf("create sqlite %q: %w", path, err)
	}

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

	// NORMAL would let a power loss undo a committed change, and an undone
	// disable, revoke, or switch to authentication gives access back.
	if _, err := db.ExecContext(ctx, "PRAGMA synchronous=FULL"); err != nil {
		db.Close() //nolint:errcheck,gosec // best-effort cleanup on open failure
		return nil, fmt.Errorf("set synchronous=FULL: %w", err)
	}

	return &Store{db: db}, nil
}

// databaseFile returns the file the driver opens for path, which takes
// everything from the first "?" as its parameters.
func databaseFile(path string) string {
	name, _, _ := strings.Cut(path, "?")
	return name
}

// createForOwner creates a database file that does not exist yet, because the
// driver would create it under the process umask. SQLite gives its journal
// files the mode of the database.
func createForOwner(path string) error {
	name := databaseFile(path)
	if name == ":memory:" || strings.HasPrefix(path, "file:") {
		return nil
	}
	// Anything but a confirmed absence leaves the file alone: closing any
	// descriptor of a database drops the locks SQLite holds on it in this
	// process.
	if _, err := os.Stat(name); !errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // the operator names the database path
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}

	resolved, err := filepath.EvalSymlinks(name)
	if err != nil {
		return err
	}
	// SQLite reuses a leftover -shm file together with its old mode.
	if err := os.Chmod(resolved+"-shm", 0o600); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// ResolveFile returns the file the driver opens for path, with links resolved.
// create makes a missing file as [Open] does; without it a missing file is an
// error that wraps [fs.ErrNotExist].
func ResolveFile(path string, create bool) (string, error) {
	if create {
		if err := createForOwner(path); err != nil {
			return "", fmt.Errorf("create sqlite %q: %w", path, err)
		}
	}
	resolved, err := filepath.EvalSymlinks(databaseFile(path))
	if err != nil {
		return "", fmt.Errorf("resolve sqlite %q: %w", path, err)
	}
	return resolved, nil
}

// CheckReadable returns the file of the database at path that this account
// cannot read, with the reason, where that can explain failure, the error SQLite
// gave. A nil error means that it found no reason. Call it only after SQLite has
// failed: on Windows it opens the database file, so the process must hold no
// handle on it.
func CheckReadable(path string, failure error) (file string, err error) {
	// SQLite reports a missing or denied file with this code alone. After any
	// other, a denied journal file is not what stopped it.
	if driverErr, ok := errors.AsType[*driver.Error](failure); ok && driverErr.Code()&0xff != sqlite3.SQLITE_CANTOPEN {
		return "", nil
	}
	resolved, err := ResolveFile(path, false)
	if err != nil {
		return path, err
	}
	return unreadableFile(resolved)
}

// ExposedFiles returns the files of the database at path, its journal files
// included, that every local account may read, with links in path resolved. It
// returns none on Windows, and it never opens a file.
func ExposedFiles(path string) []string {
	if runtime.GOOS == "windows" {
		return nil
	}
	resolved, err := ResolveFile(path, false)
	if err != nil {
		return nil
	}

	var exposed []string
	for _, file := range []string{resolved, resolved + "-wal", resolved + "-shm"} {
		// A group bit is a deliberate grant, so only the bit for others counts.
		if info, err := os.Stat(file); err == nil && info.Mode().Perm()&0o004 != 0 {
			exposed = append(exposed, file)
		}
	}
	return exposed
}

// OpenReadOnly opens the database file that [Open] opens for path, in
// read-only mode. Driver parameters in path have no effect. It does not set WAL
// journal mode or run migrations; the database is assumed to be already
// initialized by the orchestrator's [Open] + [Store.Migrate] sequence.
// Write operations on the returned [Store] will fail at the driver level
// with an SQLITE_READONLY error.
//
// The caller must call [Store.Close] when the store is no longer needed.
func OpenReadOnly(ctx context.Context, path string) (*Store, error) {
	// SQLite reads the DSN as a URI, which would decode an escape, end the
	// path at "#", and take the part after a leading "//" for a host.
	name := strings.ReplaceAll(databaseFile(path), "%", "%25")
	name = strings.ReplaceAll(name, "#", "%23")
	if strings.HasPrefix(name, "/") {
		name = "//" + name
	}
	dsn := "file:" + name + "?mode=ro"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite read-only %q: %w", path, err)
	}

	db.SetMaxOpenConns(1)

	if err := db.PingContext(ctx); err != nil {
		db.Close() //nolint:errcheck,gosec // best-effort cleanup on open failure
		if driverErr, ok := errors.AsType[*driver.Error](err); ok && driverErr.Code() == sqlite3.SQLITE_READONLY_DIRECTORY {
			err = fmt.Errorf("SQLite has to create a file beside the database to read it, and this account may not: %w", err)
		}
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
