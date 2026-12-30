//go:build windows

package hostaccess

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestSetupFileIsPrivateUnderAReadableParent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	letEveryoneRead(t, dir)
	databaseFile := databaseIn(t, dir)
	if !everyoneHasAccess(t, databaseFile) {
		t.Fatal("a file beside the database does not inherit access for everyone, so the test proves nothing")
	}

	owned, err := Own(t.Context(), databaseFile, nil, 0, nil)
	if err != nil {
		t.Fatalf("Own = %v, want nil", err)
	}
	t.Cleanup(owned.Release)
	hostDir := DirFor(databaseFile)
	for _, token := range []string{"replaced", "token"} {
		if err := hostDir.WriteSetupFile(token); err != nil {
			t.Fatalf("WriteSetupFile(%q) = %v, want nil", token, err)
		}
	}

	if everyoneHasAccess(t, hostDir.SetupFilePath()) {
		t.Error("everyone has access to the setup file")
	}
	if !everyoneHasAccess(t, LockPath(databaseFile)) {
		t.Error("the lock file lost the access of its parent, so another account cannot take the lock")
	}
	content, err := os.ReadFile(hostDir.SetupFilePath())
	if err != nil || string(content) != "token\n" {
		t.Errorf("setup file read by its owner = %q, %v, want the token", content, err)
	}
}

func letEveryoneRead(t *testing.T, dir string) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("GetTokenUser: %v", err)
	}
	open, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FR;;;WD)(A;OICI;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		t.Fatalf("SecurityDescriptorFromString: %v", err)
	}
	dacl, _, err := open.DACL()
	if err != nil {
		t.Fatalf("DACL: %v", err)
	}
	if err := windows.SetNamedSecurityInfo(filepath.Clean(dir), windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatalf("SetNamedSecurityInfo(%q): %v", dir, err)
	}
}

func everyoneHasAccess(t *testing.T, path string) bool {
	t.Helper()
	security, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo(%q): %v", path, err)
	}
	return strings.Contains(security.String(), ";;;WD)")
}
