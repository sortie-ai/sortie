//go:build unix

package sqlite

import (
	"errors"
	"io/fs"

	"golang.org/x/sys/unix"
)

// unreadableFile asks access(2) and never opens a file, because closing any
// descriptor of a database drops the locks SQLite holds on it in this process.
func unreadableFile(database string) (file string, err error) {
	for _, name := range []string{database, database + "-wal", database + "-shm"} {
		err := unix.Access(name, unix.R_OK)
		if err == nil || (name != database && errors.Is(err, fs.ErrNotExist)) {
			continue
		}
		return name, err
	}
	return "", nil
}
