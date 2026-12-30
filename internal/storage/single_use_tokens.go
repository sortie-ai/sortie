package storage

import (
	"context"
	"crypto/sha256"
	"time"
)

const (
	PurposeSetup  = "setup"
	PurposeInvite = "invite"
	PurposeReset  = "reset"
)

// SingleUseToken is the stored form of a token that a person exchanges once.
type SingleUseToken struct {
	Hash        [sha256.Size]byte
	Purpose     string
	PrincipalID string    // user who sets a password with it; ignored for PurposeSetup
	ExpiresAt   time.Time // ignored for PurposeSetup; on another purpose zero means expired
}

// SingleUseTokenStore records the setup token and the invites and resets of
// users. It follows the administrator, overlap, and audit rules of
// IdentityStore.
type SingleUseTokenStore interface {
	// ReplaceSingleUseToken stores t in place of the unused token of the same
	// user, or of the unused setup token. It returns ErrSetupComplete for a
	// setup token while an administrator exists, ErrUnknownPrincipal without
	// an enabled user, and ErrTokenSpent for a token exchanged before. Only the
	// setup token that the coordinator generates at start comes without an
	// Actor. No caller asked for it, so it leaves no audit event.
	ReplaceSingleUseToken(ctx context.Context, t SingleUseToken, at time.Time, by Attribution) error
	// ExchangeSetupToken spends the setup token, stores admin as a user with
	// that password and RoleAdmin on RootScopeID, and turns mode on, all or
	// nothing. It returns ErrTokenSpent, ErrPrincipalName, or ErrNameTaken.
	ExchangeSetupToken(ctx context.Context, hash [sha256.Size]byte, admin Principal, passwordHash string, at time.Time) error
	// GetSingleUseToken returns the invite or reset that ExchangeInvite would
	// accept at now. It never returns a setup token.
	GetSingleUseToken(ctx context.Context, hash [sha256.Size]byte, now time.Time) (SingleUseToken, bool, error)
	// ExchangeInvite spends an invite or a reset, sets the user's password,
	// and ends the user's sessions, all or nothing. It returns the user's ID,
	// or ErrTokenSpent.
	ExchangeInvite(ctx context.Context, hash [sha256.Size]byte, passwordHash string, at time.Time) (string, error)
}
