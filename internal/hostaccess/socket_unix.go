//go:build unix

package hostaccess

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

// Listen creates the host socket, replacing one left behind, so the caller must
// own the store. Accept returns only connections of the user that runs this
// process and of root. Closing the listener removes the socket, and a nil
// logger selects [slog.Default].
func (d Dir) Listen(logger *slog.Logger) (net.Listener, error) {
	if logger == nil {
		logger = slog.Default()
	}

	path := d.SocketPath()
	if len(path) > maxSocketPathBytes {
		return nil, fmt.Errorf("socket path is %d bytes long, and the limit is %d", len(path), maxSocketPathBytes)
	}

	root, err := openSortieDir(d.databaseFile)
	if err != nil {
		return nil, fmt.Errorf("open socket directory: %w", err)
	}
	defer root.Close() //nolint:errcheck // the handle is not needed once the socket is bound

	if err := prepare(root, d.databaseFile); err != nil {
		return nil, err
	}

	name := filepath.Base(path)
	if err := removeLeftoverSocket(root, name); err != nil {
		return nil, fmt.Errorf("remove the socket left behind: %w", err)
	}

	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := root.Chmod(name, 0o600); err != nil {
		_ = listener.Close() //nolint:errcheck // the listener is not handed out
		return nil, fmt.Errorf("restrict the socket: %w", err)
	}
	return &hostListener{UnixListener: listener, logger: logger}, nil
}

// Dial connects to the host socket. It returns an error wrapping [ErrNoSocket]
// when no process can be listening there.
func (d Dir) Dial(ctx context.Context) (net.Conn, error) {
	path := d.SocketPath()
	if len(path) > maxSocketPathBytes {
		return nil, ErrNoSocket
	}

	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", path)
	switch {
	case err == nil:
		return conn, nil
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR), errors.Is(err, syscall.ECONNREFUSED):
		return nil, ErrNoSocket
	default:
		return nil, fmt.Errorf("connect to the host socket: %w", err)
	}
}

// removeLeftoverSocket goes through root itself, because
// [workspacekit.RemoveFile] refuses a socket.
func removeLeftoverSocket(root *os.Root, name string) error {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("%s is not a socket", name)
	}
	return root.Remove(name)
}

type hostListener struct {
	*net.UnixListener
	logger *slog.Logger
}

func (l *hostListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.AcceptUnix()
		if err != nil {
			return nil, err
		}

		uid, err := peerUID(conn)
		switch {
		case err != nil:
			l.logger.Warn("host socket refused a caller", slog.Any("error", err))
		case !admitsPeer(uid, uint32(os.Geteuid())): //nolint:gosec // G115: a Unix user ID fits 32 bits
			l.logger.Warn("host socket refused a caller", slog.Uint64("uid", uint64(uid)))
		default:
			return conn, nil
		}
		_ = conn.Close() //nolint:errcheck // a refused caller is owed nothing
	}
}

// Root can change the store anyway, and refusing it would break sudo.
func admitsPeer(peer, own uint32) bool {
	return peer == own || peer == 0
}
