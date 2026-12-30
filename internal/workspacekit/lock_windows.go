//go:build windows

package workspacekit

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// Windows hides a locked byte from every other reader, so the locked byte lies
// far past any content a lock file holds.
const lockOffsetHigh = 0x3FFFFFFF

// TryLock takes an exclusive lock on f without waiting and reports whether it
// got it. A lock belongs to the handle, so callers exclude each other only when
// each opens the file itself.
func TryLock(f *os.File) (locked bool, err error) {
	err = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{OffsetHigh: lockOffsetHigh})
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, windows.ERROR_LOCK_VIOLATION):
		return false, nil
	default:
		return false, err
	}
}

// Unlock drops the lock that [TryLock] took on f. Call it before closing f,
// because Windows releases the lock of a file closed without it only after a
// delay it does not bound.
func Unlock(f *os.File) {
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &windows.Overlapped{OffsetHigh: lockOffsetHigh}) //nolint:errcheck // closing the file releases the lock regardless
}
