package storage

import (
	"context"
	"crypto/sha256"
	"time"
)

// AuthSession is the stored form of an operator's sign-in, not of an agent
// session.
type AuthSession struct {
	IDHash      [sha256.Size]byte
	PrincipalID string
	Method      string
	CreatedAt   time.Time
	LastUsedAt  time.Time // the caller applies the idle timeout to it
	ExpiresAt   time.Time // absolute
}

// AuthSessionStore records the sessions of signed-in operators. It follows the
// overlap and audit rules of IdentityStore.
type AuthSessionStore interface {
	// CreateAuthSession stores s for an enabled principal, or returns
	// ErrUnknownPrincipal. passwordHash is the hash that the sign-in verified
	// or its token exchange stored. If it is no longer the stored one, the
	// result is ErrPasswordChanged, because the reset that replaced it has
	// already ended the other sessions. An empty passwordHash skips this check
	// and is only for a sign-in through an ExternalIdentity. It also deletes
	// the session that replaced names and every session whose ExpiresAt is not
	// after s.CreatedAt, with no audit event of their own. An existing session
	// that it does not delete is an error.
	CreateAuthSession(ctx context.Context, s AuthSession, passwordHash string, replaced [sha256.Size]byte) error
	// TouchAuthSession moves LastUsedAt to at when it is not after unusedSince,
	// so that of several uses at once only the first is written. It never
	// stores a session, and an unknown one is a no-op. It appends no audit
	// event.
	TouchAuthSession(ctx context.Context, idHash [sha256.Size]byte, at, unusedSince time.Time) error
	// GetAuthSession returns the session while ExpiresAt is after now and its
	// principal is enabled.
	GetAuthSession(ctx context.Context, idHash [sha256.Size]byte, now time.Time) (AuthSession, bool, error)
	// DeleteAuthSession of an unknown session is a no-op.
	DeleteAuthSession(ctx context.Context, idHash [sha256.Size]byte, at time.Time, by Attribution) error
}
