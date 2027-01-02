package storage

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"
)

// ErrUnknownToken reports that a principal has no token with the given ID.
var ErrUnknownToken = errors.New("unknown API token")

// APIToken is the stored form of a bearer token.
type APIToken struct {
	ID          string // public identifier, not derived from the token
	PrincipalID string // owner
	Name        string
	Prefix      string            // type prefix of the token
	Hash        [sha256.Size]byte // of the whole token
	RoleCap     string            // empty for no cap
	CreatedAt   time.Time         // zero when it is not known; a write ignores it
	ExpiresAt   time.Time         // zero when the token does not expire
	LastUsedAt  time.Time         // zero until the first use
	RevokedAt   time.Time         // zero while the token is not revoked
	Declared    bool
}

// APITokenStore records the API tokens of users and service accounts. It
// follows the overlap and audit rules of IdentityStore.
type APITokenStore interface {
	// CreateAPIToken returns ErrUnknownPrincipal without an enabled owner. session
	// is the hash of the session in which the owner asks for the token. When it is
	// not zero and names no stored session of the owner, the result is
	// ErrSessionEnded. It is zero when another principal asks. at is the creation
	// time of the token.
	CreateAPIToken(ctx context.Context, t APIToken, session [sha256.Size]byte, at time.Time, by Attribution) error
	// GetAPIToken returns the token unless it is revoked, has expired by now,
	// or belongs to a disabled principal.
	GetAPIToken(ctx context.Context, hash [sha256.Size]byte, now time.Time) (APIToken, bool, error)
	// ListAPITokens returns every token of the principal, revoked and expired
	// ones included, by name without regard to letter case, then by ID. The
	// result carries no hash. An unknown principal has no tokens.
	ListAPITokens(ctx context.Context, principalID string) ([]APIToken, error)
	// TouchAPIToken stores at as the last use of the token with that ID unless
	// a use after unusedSince is stored, so of several uses at once the first
	// writes. It never creates a token.
	TouchAPIToken(ctx context.Context, id string, at, unusedSince time.Time) error
	// RevokeAPIToken returns ErrUnknownToken when the principal has no token
	// with that ID. A revoked token stays as it is and leaves no event.
	RevokeAPIToken(ctx context.Context, principalID, id string, at time.Time, by Attribution) error
}
