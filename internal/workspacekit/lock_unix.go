//go:build unix

package workspacekit

import (
	"errors"
	"os"
	"syscall"
)

// TryLock takes an exclusive lock on f without waiting and reports whether it
// got it. A lock belongs to the open file description, so callers exclude each
// other only when each opens the file itself. An exclusive lock over NFS needs
// f opened for writing.
func TryLock(f *os.File) (locked bool, err error) {
	fd := descriptor(f)
	for {
		err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, syscall.EWOULDBLOCK):
		return false, nil
	default:
		return false, err
	}
}

// Unlock drops the lock that [TryLock] took on f. It reports nothing, because
// closing f drops the lock too.
func Unlock(f *os.File) {
	_ = syscall.Flock(descriptor(f), syscall.LOCK_UN) //nolint:errcheck // closing the file releases the lock regardless
}

func descriptor(f *os.File) int {
	return int(f.Fd()) //nolint:gosec // G115: a Unix file descriptor is a small non-negative int carried as uintptr
}
