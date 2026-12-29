//go:build unix

package sqlite

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestOpenCreatesDatabaseForOwnerOnly(t *testing.T) {
	previous := syscall.Umask(0o022)
	defer syscall.Umask(previous)

	tests := []struct {
		name        string
		leftoverShm bool
		linked      bool
	}{
		{name: "new path"},
		{name: "beside a leftover shm file", leftoverShm: true},
		{name: "link to a missing file", linked: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "sortie.db")
			file := path
			if tt.linked {
				file = filepath.Join(dir, "target.db")
				if err := os.Symlink(file, path); err != nil {
					t.Fatalf("Symlink(%q, %q) = %v, want nil", file, path, err)
				}
			}
			if tt.leftoverShm {
				// SQLite itself resets the mode of an empty -shm file.
				if err := os.WriteFile(file+"-shm", make([]byte, 32<<10), 0o644); err != nil { //nolint:gosec // the mode under test
					t.Fatalf("WriteFile(%q) = %v, want nil", file+"-shm", err)
				}
			}

			s := mustOpenFileStore(t, path)
			defer closeStore(t, s)

			for _, name := range []string{file, file + "-wal", file + "-shm"} {
				info, err := os.Stat(name)
				if err != nil {
					t.Fatalf("Stat(%q) = %v, want nil", name, err)
				}
				if got := info.Mode().Perm(); got != 0o600 {
					t.Errorf("mode of %q = %v, want %v", filepath.Base(name), got, os.FileMode(0o600))
				}
			}
		})
	}
}
