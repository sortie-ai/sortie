package storage

import (
	"context"
	"time"
)

// SystemPrincipalID is Sortie itself as an actor. No principal has it.
const SystemPrincipalID = "system"

// AccessState is what an access declaration is reconciled against.
type AccessState struct {
	AuthState
	Accounts []ServiceAccount // every one, disabled ones included
	Tokens   []APIToken       // every token of these accounts with its hash, ended ones included
}

// AccessChanges is stored all or nothing, and not at all without an event.
type AccessChanges struct {
	Mode       string        // to store, also when it stays as it is
	Revision   int64         // likewise
	Principals []Principal   // inserted, or updated in DisabledAt and Declared
	Bindings   []RoleBinding // as SaveRoleBinding stores one
	Tokens     []APIToken    // inserted, or updated in everything but Hash, LastUsedAt, and CreatedAt
	Events     []AuditEvent
}

// AccessStore applies an access declaration to the stored identities.
type AccessStore interface {
	// ReconcileAccess calls decide once and stores its changes in the
	// transaction that read the state, with its accounts read at now. A zero now
	// is an error. An error of decide comes back as it is and stores nothing.
	// The result is the authentication state afterward.
	ReconcileAccess(ctx context.Context, now time.Time, decide func(AccessState) (AccessChanges, error)) (AuthState, error)
}
