package main

import (
	"os"

	"golang.org/x/sys/unix"
)

// os.ModeCharDevice does not tell a terminal from /dev/null, so only the
// terminal request answers.
func isTerminalFile(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TIOCGETA)
	return err == nil
}
