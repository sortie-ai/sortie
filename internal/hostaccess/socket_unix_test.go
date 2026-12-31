//go:build unix

package hostaccess

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/sortie-ai/sortie/internal/waittest"
)

func mustListen(t *testing.T, dir Dir) net.Listener {
	t.Helper()
	listener, err := dir.Listen(nil)
	if err != nil {
		t.Fatalf("Listen() = %v, want nil", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return listener
}

func socketPathInNewSortieDir(t *testing.T, databaseFile string) string {
	t.Helper()
	path := DirFor(databaseFile).SocketPath()
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	return path
}

func TestListen(t *testing.T) {
	t.Parallel()

	t.Run("replaces a leftover socket", func(t *testing.T) {
		t.Parallel()
		databaseFile := databaseIn(t, shortDir(t))
		path := socketPathInNewSortieDir(t, databaseFile)
		leftover, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatalf("ListenUnix(%q): %v", path, err)
		}
		leftover.SetUnlinkOnClose(false)
		if err := leftover.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		mustListen(t, DirFor(databaseFile))
	})

	t.Run("leaves a regular file at its path", func(t *testing.T) {
		t.Parallel()
		databaseFile := databaseIn(t, shortDir(t))
		path := socketPathInNewSortieDir(t, databaseFile)
		if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}

		listener, err := DirFor(databaseFile).Listen(nil)

		if err == nil {
			_ = listener.Close()
			t.Error("Listen(regular file at the path) = nil error, want refusal")
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != "keep" {
			t.Errorf("file at the socket path = %q, %v, want %q", got, err, "keep")
		}
	})

	t.Run("names the limit for a longer path", func(t *testing.T) {
		t.Parallel()
		limit := 107
		if runtime.GOOS == "darwin" {
			limit = 103
		}
		dir := shortDir(t)
		short := len(DirFor(filepath.Join(dir, "d")).SocketPath())
		databaseFile := filepath.Join(dir, strings.Repeat("d", limit+2-short))

		listener, err := DirFor(databaseFile).Listen(nil)

		if err == nil {
			_ = listener.Close()
			t.Fatalf("Listen(path of %d bytes) = nil error, want refusal", limit+1)
		}
		for _, number := range []int{limit + 1, limit} {
			if !strings.Contains(err.Error(), strconv.Itoa(number)) {
				t.Errorf("Listen(path of %d bytes) = %q, want it to name %d", limit+1, err, number)
			}
		}
	})
}

func TestAdmitsPeer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		peer uint32
		want bool
	}{
		{"own user", 1000, true},
		{"root", 0, true},
		{"another user", 1001, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := admitsPeer(tt.peer, 1000); got != tt.want {
				t.Errorf("admitsPeer(%d, 1000) = %t, want %t", tt.peer, got, tt.want)
			}
		})
	}
}

func testConnectionFromThisProcessArrives(t *testing.T) {
	t.Helper()
	dir := DirFor(databaseIn(t, shortDir(t)))
	listener := mustListen(t, dir)
	accepted := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			err = conn.Close()
		}
		accepted <- err
	}()

	conn, err := dir.Dial(t.Context())
	if err != nil {
		t.Fatalf("Dial() = %v, want nil", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	if err := waittest.Receive(t, accepted, "Accept returns the connection"); err != nil {
		t.Errorf("Accept() = %v, want the connection of this process", err)
	}
}

func TestListenAcceptsThisProcess(t *testing.T) {
	t.Parallel()

	testConnectionFromThisProcessArrives(t)
}
