//go:build windows

package hostaccess

import (
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// restrictDir cuts off the access list of the parent, because outside a user
// profile it lets every local account read, and whoever reads the setup token
// can become the administrator. The owner of the database keeps access, because
// a service may run under another account than the one that runs a command.
func restrictDir(_ *os.Root, databaseFile string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	database, err := windows.GetNamedSecurityInfo(databaseFile, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := database.Owner()
	if err != nil {
		return err
	}

	const system, administrators = "SY", "BA"
	var accessList strings.Builder
	accessList.WriteString("D:P")
	for _, account := range []string{system, administrators, user.User.Sid.String(), owner.String()} {
		accessList.WriteString("(A;OICI;FA;;;" + account + ")")
	}
	private, err := windows.SecurityDescriptorFromString(accessList.String())
	if err != nil {
		return err
	}
	dacl, _, err := private.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(sortieDirPath(databaseFile), windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

func giveToDatabaseOwner(*os.File, string) error {
	return nil
}

func checkDatabaseOwner(*os.File, string) error {
	return nil
}
