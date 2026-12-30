//go:build windows

package hostaccess

import (
	"context"
	"errors"
	"log/slog"
	"net"
)

// Listen returns [errors.ErrUnsupported], because Windows has no host socket.
func (d Dir) Listen(*slog.Logger) (net.Listener, error) {
	return nil, errors.ErrUnsupported
}

// Dial returns [errors.ErrUnsupported], because Windows has no host socket.
func (d Dir) Dial(context.Context) (net.Conn, error) {
	return nil, errors.ErrUnsupported
}
