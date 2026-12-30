package hostaccess

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/sortie-ai/sortie/internal/workspacekit"
)

const (
	lockRetryInterval = 100 * time.Millisecond
	maxHolderBytes    = 64 * 1024
)

// Holder says which coordinator owns a store.
type Holder struct {
	TrackerKind  string `json:"tracker_kind"`
	Project      string `json:"project"`
	WorkflowPath string `json:"workflow_path"`
	PID          int    `json:"pid"`
	Host         string `json:"host"`
}

// HeldError reports that another process owns the store.
type HeldError struct {
	Holder *Holder // nil when the lock file names nobody
}

// Error returns a message that says the store is owned.
func (e *HeldError) Error() string {
	return "another process holds the lock"
}

// Ownership is the lock on a store. It lasts until [Ownership.Release] or the
// end of the process.
type Ownership struct {
	lock *os.File
}

// Own takes the lock on databaseFile, which must have its links resolved, and
// records holder in the lock file. A nil holder records nobody, and a nil
// logger selects [slog.Default].
//
// While another process holds the lock, Own tries again for up to wait and then
// returns a [*HeldError]. A canceled ctx ends the wait with its error. Every
// other error means that the lock cannot be taken. A failure to write the
// record or to prepare the directory is logged, and the store is still owned.
func Own(ctx context.Context, databaseFile string, holder *Holder, wait time.Duration, logger *slog.Logger) (*Ownership, error) {
	if logger == nil {
		logger = slog.Default()
	}

	root, err := openSortieDir(databaseFile)
	if err != nil {
		return nil, fmt.Errorf("open lock directory: %w", err)
	}
	defer root.Close() //nolint:errcheck // the handle is not needed once the lock is taken

	lockPath := LockPath(databaseFile)
	lock, err := openLockFile(root, filepath.Base(lockPath), databaseFile)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	if err := waitForLock(ctx, lock, wait); err != nil {
		_ = lock.Close() //nolint:errcheck // the lock was never taken
		return nil, err
	}

	// The record is emptied first, so that the line of a process that ended
	// without releasing never names a holder.
	err = errors.Join(
		writeHolder(lock, holder),
		prepare(root, databaseFile),
	)
	if err != nil {
		logger.Warn("failed to prepare the lock file",
			slog.String("lock_file", lockPath),
			slog.Any("error", err))
	}
	return &Ownership{lock: lock}, nil
}

// Release gives up the lock. Call it only after the store is closed. The lock
// file stays, because a second process would lock a new file of the same name.
func (o *Ownership) Release() {
	workspacekit.Unlock(o.lock)
	_ = o.lock.Close() //nolint:errcheck // closing drops the lock; a failure changes nothing
}

func openLockFile(root *os.Root, name, databaseFile string) (*os.File, error) {
	f, createErr := root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if createErr == nil {
		if err := giveToDatabaseOwner(f, databaseFile); err != nil {
			_ = f.Close() //nolint:errcheck // the file is not handed out
			return nil, err
		}
		return f, nil
	}
	// Windows reports an exclusive create over a directory as EISDIR rather
	// than ErrExist, so the open decides what sits at name.
	f, err := workspacekit.OpenPlainFile(root, name, os.O_RDWR)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, createErr
	}
	if err != nil {
		return nil, err
	}
	if err := checkDatabaseOwner(f, databaseFile); err != nil {
		_ = f.Close() //nolint:errcheck // the file is not handed out
		return nil, err
	}
	return f, nil
}

func waitForLock(ctx context.Context, lock *os.File, wait time.Duration) error {
	for start := time.Now(); ; {
		locked, err := workspacekit.TryLock(lock)
		if err != nil {
			return fmt.Errorf("lock file: %w", err)
		}
		if locked {
			return nil
		}
		if time.Since(start) >= wait {
			return &HeldError{Holder: readHolder(lock)}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(lockRetryInterval):
		}
	}
}

func writeHolder(lock *os.File, holder *Holder) error {
	if err := lock.Truncate(0); err != nil {
		return err
	}
	if holder == nil {
		return nil
	}
	line, err := json.Marshal(holder)
	if err != nil {
		return err
	}
	_, err = lock.WriteAt(append(line, '\n'), 0)
	return err
}

// readHolder returns nil when the lock file cannot be read or names nobody,
// because the owner may not have written its line yet.
func readHolder(lock *os.File) *Holder {
	var holder Holder
	if err := json.NewDecoder(io.NewSectionReader(lock, 0, maxHolderBytes)).Decode(&holder); err != nil || holder == (Holder{}) {
		return nil
	}
	return &holder
}
