// Package hostaccess holds what only the host that runs a coordinator can
// reach beside its database: the lock that gives one process the store, the
// setup file, and the socket over which the host administers a running
// coordinator. [Own] takes the lock and [DirFor] names the rest.
package hostaccess

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/sortie-ai/sortie/internal/workspacekit"
)

const (
	lockSuffix      = ".lock"
	setupFileSuffix = ".setup-token"
	socketSuffix    = ".sock"
	gitignoreName   = ".gitignore"
)

// ErrNoSocket reports that no process listens on the host socket.
var ErrNoSocket = errors.New("no process listens on the host socket")

// Dir names the files of one database that only the host uses. Construct it
// with [DirFor].
type Dir struct {
	databaseFile string
}

// DirFor returns the [Dir] of databaseFile, which must have its links
// resolved. It touches nothing.
func DirFor(databaseFile string) Dir {
	return Dir{databaseFile: databaseFile}
}

// LockPath returns the path of the file whose lock [Own] takes.
func LockPath(databaseFile string) string {
	return sortieFilePath(databaseFile, lockSuffix)
}

// SetupFilePath returns the path of the setup file.
func (d Dir) SetupFilePath() string {
	return sortieFilePath(d.databaseFile, setupFileSuffix)
}

// SocketPath returns the path of the host socket.
func (d Dir) SocketPath() string {
	return sortieFilePath(d.databaseFile, socketSuffix)
}

// WriteSetupFile replaces the setup file with token and a newline, readable by
// its owner alone.
func (d Dir) WriteSetupFile(token string) error {
	root, err := openSortieDir(d.databaseFile)
	if err != nil {
		return err
	}
	defer root.Close() //nolint:errcheck // the handle is not needed once the file is written

	if err := prepare(root, d.databaseFile); err != nil {
		return err
	}
	return workspacekit.ReplaceFile(root, filepath.Base(d.SetupFilePath()), []byte(token+"\n"))
}

// RemoveSetupFile removes the setup file. It returns nil when there is none,
// and creates nothing.
func (d Dir) RemoveSetupFile() error {
	root, err := workspacekit.OpenSortieDir(filepath.Dir(d.databaseFile), false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close() //nolint:errcheck // the handle is not needed once the file is removed

	err = workspacekit.RemoveFile(root, filepath.Base(d.SetupFilePath()))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func sortieDirPath(databaseFile string) string {
	return filepath.Join(filepath.Dir(databaseFile), workspacekit.SortieDir)
}

func sortieFilePath(databaseFile, suffix string) string {
	return filepath.Join(sortieDirPath(databaseFile), filepath.Base(databaseFile)+suffix)
}

func openSortieDir(databaseFile string) (*os.Root, error) {
	return workspacekit.OpenSortieDir(filepath.Dir(databaseFile), true)
}

// prepare must run before anything secret is created in root.
func prepare(root *os.Root, databaseFile string) error {
	if err := restrictDir(root, databaseFile); err != nil {
		return fmt.Errorf("restrict directory: %w", err)
	}
	if err := workspacekit.ReplaceFile(root, gitignoreName, []byte("*\n")); err != nil {
		return fmt.Errorf("write %s: %w", gitignoreName, err)
	}
	gitignore, err := workspacekit.OpenPlainFile(root, gitignoreName, os.O_RDONLY)
	if err != nil {
		return fmt.Errorf("open %s: %w", gitignoreName, err)
	}
	defer gitignore.Close() //nolint:errcheck // only its owner is changed
	return giveToDatabaseOwner(gitignore, databaseFile)
}
