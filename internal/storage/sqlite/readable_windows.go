//go:build windows

package sqlite

import "os"

// unreadableFile leaves the journal files alone, because Windows also denies
// access to one that waits for its deletion.
func unreadableFile(database string) (file string, err error) {
	f, err := os.Open(database) //nolint:gosec // the operator names the database path
	if err != nil {
		return database, err
	}
	_ = f.Close()
	return "", nil
}
