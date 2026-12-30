package hostaccess

import (
	"os"
	"path/filepath"
	"testing"
)

// The directory is short because a socket path has a low limit, which
// t.TempDir exceeds on macOS.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ha")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("RemoveAll(%q): %v", dir, err)
		}
	})
	return dir
}

const databaseName = "s.db"

func databaseIn(t *testing.T, dir string) string {
	t.Helper()
	databaseFile := filepath.Join(dir, databaseName)
	if err := os.WriteFile(databaseFile, nil, 0o600); err != nil {
		t.Fatalf("WriteFile(%q): %v", databaseFile, err)
	}
	return databaseFile
}

func TestLinkedSortieDirRefused(t *testing.T) {
	t.Parallel()
	dir, target := shortDir(t), t.TempDir()
	databaseFile := databaseIn(t, dir)
	if err := os.Symlink(target, filepath.Join(dir, ".sortie")); err != nil {
		t.Skip("symlinks not supported:", err)
	}

	_, ownErr := Own(t.Context(), databaseFile, nil, 0, nil)
	_, listenErr := DirFor(databaseFile).Listen(nil)
	writeErr := DirFor(databaseFile).WriteSetupFile("token")

	if ownErr == nil || listenErr == nil || writeErr == nil {
		t.Errorf("Own, Listen, WriteSetupFile over a linked .sortie = %v, %v, %v, want three refusals", ownErr, listenErr, writeErr)
	}
	if behind, err := os.ReadDir(target); err != nil || len(behind) != 0 {
		t.Errorf("directory behind the link holds %v, %v, want nothing", behind, err)
	}
}
