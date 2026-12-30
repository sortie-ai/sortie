//go:build unix

package hostaccess

import (
	"errors"
	"os"
	"syscall"

	"github.com/sortie-ai/sortie/internal/workspacekit"
)

func replacePrivateFile(dir *os.Root, name string, data []byte, _ string) error {
	return workspacekit.ReplaceFile(dir, name, data)
}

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
// account cannot open. Root must give away only a file or directory it created
// or verified itself.
func giveToDatabaseOwner(f *os.File, databaseFile string) error {
	owner, err := accountToServe(databaseFile)
	if err != nil || owner == nil {
		return err
	}
	return f.Chown(int(owner.Uid), int(owner.Gid))
}

// checkDatabaseOwner keeps root from emptying a file of somebody else that the
// owner of the directory linked into it.
func checkDatabaseOwner(f *os.File, databaseFile string) error {
	owner, err := accountToServe(databaseFile)
	if err != nil || owner == nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); !ok || stat.Uid != owner.Uid {
		return errors.New("the file does not belong to the owner of the database")
	}
	return nil
}

// accountToServe returns the owner of databaseFile when this process is root
// and the owner is not, and nil otherwise.
func accountToServe(databaseFile string) (*syscall.Stat_t, error) {
	if os.Geteuid() != 0 {
		return nil, nil //nolint:nilnil // no account is the answer, not a failure
	}
	info, err := os.Stat(databaseFile)
	if err != nil {
		return nil, err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, errors.New("file status carries no owner")
	}
	if owner.Uid == 0 {
		return nil, nil //nolint:nilnil // no account is the answer, not a failure
	}
	return owner, nil
}
