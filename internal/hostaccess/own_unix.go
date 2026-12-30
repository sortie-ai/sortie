//go:build unix

package hostaccess

import (
	"errors"
	"os"
	"syscall"
)

func restrictDir(root *os.Root, databaseFile string) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close() //nolint:errcheck // the handle is not needed once the directory is restricted

	if err := dir.Chmod(0o700); err != nil {
		return err
	}
	return giveToDatabaseOwner(dir, databaseFile)
}

// Without this, a command run as root would leave behind files that the service
// account cannot open.
func giveToDatabaseOwner(f *os.File, databaseFile string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	info, err := os.Stat(databaseFile)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("file status carries no owner")
	}
	if stat.Uid == 0 {
		return nil
	}
	return f.Chown(int(stat.Uid), int(stat.Gid))
}
