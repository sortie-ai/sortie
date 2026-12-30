//go:build windows

package hostaccess

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The directory keeps the access list of its parent, because more than one
// account may have to reach the lock file. Only the setup file is private.
func restrictDir(*os.Root, string) error {
	return nil
}

func giveToDatabaseOwner(*os.File, string) error {
	return nil
}

func checkDatabaseOwner(*os.File, string) error {
	return nil
}

// replacePrivateFile gives the file its access list as it is created. Outside a
// user profile every local account may read what a directory hands down, and a
// file closed to them later can already be open.
func replacePrivateFile(dir *os.Root, name string, data []byte, databaseFile string) error {
	access, err := privateAccess(databaseFile)
	if err != nil {
		return fmt.Errorf("build access list: %w", err)
	}

	tmpName := "tmp-" + rand.Text()
	tmpPath := filepath.Join(sortieDirPath(databaseFile), tmpName)
	path, err := windows.UTF16PtrFromString(tmpPath)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(path, windows.GENERIC_WRITE, 0, access, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return fmt.Errorf("create %q: %w", tmpPath, err)
	}
	f := os.NewFile(uintptr(handle), tmpPath)
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write %q: %w", tmpPath, err)
	}
	if err := dir.Rename(tmpName, name); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("rename %q into place: %w", name, err)
	}
	return nil
}

// privateAccess admits the system, the administrators, this account, and the
// owner of the database, who may run the next start under another account.
func privateAccess(databaseFile string) (*windows.SecurityAttributes, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	database, err := windows.GetNamedSecurityInfo(databaseFile, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return nil, err
	}
	owner, _, err := database.Owner()
	if err != nil {
		return nil, err
	}
	descriptor, err := windows.SecurityDescriptorFromString(fmt.Sprintf(
		"D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;%s)(A;;FA;;;%s)", user.User.Sid, owner))
	if err != nil {
		return nil, err
	}
	access := &windows.SecurityAttributes{SecurityDescriptor: descriptor}
	access.Length = uint32(unsafe.Sizeof(*access))
	return access, nil
}
