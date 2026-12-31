package storage

import (
	"context"
	"time"
)

// Password is the password credential of a user.
type Password struct {
	PrincipalID   string
	Hash          string    // argon2id in its encoded form
	Failures      int       // sign-ins counted as failed since the last success
	LastFailureAt time.Time // zero when Failures is 0
}

// PasswordStore records the passwords of users. The exchanges of
// SingleUseTokenStore write them. Its own writes leave no audit event.
type PasswordStore interface {
	// GetPassword returns the password of the enabled user with that name. A
	// name that breaks the name rule matches nobody.
	GetPassword(ctx context.Context, userName string) (Password, bool, error)
	// CountFailedSignIn counts a failure if Failures still equals seen, and
	// reports whether it did. The caller counts before it checks the password
	// and clears after a match, so guesses sent at once cannot share a count.
	CountFailedSignIn(ctx context.Context, principalID string, seen int, at time.Time) (bool, error)
	ClearFailedSignIns(ctx context.Context, principalID string) error
}
