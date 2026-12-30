//go:build windows

package hostaccess

import "os"

// The access list that the directory inherits takes the place of a mode.
func restrictDir(*os.Root, string) error {
	return nil
}

func giveToDatabaseOwner(*os.File, string) error {
	return nil
}

func checkDatabaseOwner(*os.File, string) error {
	return nil
}
