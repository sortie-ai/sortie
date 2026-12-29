package storage

import (
	"context"
	"crypto/sha256"
	"time"
)

// APIToken is the stored form of a bearer token.
type APIToken struct {
	ID          string // public identifier, not derived from the token
	PrincipalID string // owner
	Name        string
	Prefix      string            // type prefix of the token
	Hash        [sha256.Size]byte // of the whole token
	RoleCap     string            // empty for no cap
	ExpiresAt   time.Time         // zero when the token does not expire
	LastUsedAt  time.Time         // zero until the first use
	Declared    bool
}

// APITokenStore records the API tokens of users and service accounts. It
// follows the overlap and audit rules of IdentityStore.
type APITokenStore interface {
	// CreateAPIToken returns ErrUnknownPrincipal without an enabled owner.
	CreateAPIToken(ctx context.Context, t APIToken, at time.Time, by Attribution) error
	// GetAPIToken returns the token unless it is revoked, has expired by now,
	// or belongs to a disabled principal.
	GetAPIToken(ctx context.Context, hash [sha256.Size]byte, now time.Time) (APIToken, bool, error)
	// RevokeAPIToken leaves a token of another owner, an unknown token, and a
	// revoked token as they are.
	RevokeAPIToken(ctx context.Context, principalID, id string, at time.Time, by Attribution) error
}
