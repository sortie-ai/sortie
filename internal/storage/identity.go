package storage

import (
	"context"
	"errors"
	"strings"
	"time"
)

// RootScopeID is the ID of the deployment scope, the root of the scope tree.
const RootScopeID = "root"

const (
	AuthModeOff = "off"
	AuthModeOn  = "on"
)

// Roles. Each holds the one before it.
const (
	RoleViewer   = "viewer"
	RoleOperator = "operator"
	RoleAdmin    = "admin"
)

const (
	PrincipalUser    = "user"
	PrincipalService = "service"
)

// IDs of the principals that have no row.
const (
	HostPrincipalID    = "host"
	NetworkPrincipalID = "network"
)

var (
	ErrPrincipalName     = errors.New("principal name breaks the name rule")
	ErrNameTaken         = errors.New("principal name is taken")
	ErrIdentityLinked    = errors.New("external identity is already linked")
	ErrUnknownPrincipal  = errors.New("unknown principal")
	ErrUnknownScope      = errors.New("unknown scope")
	ErrPasswordChanged   = errors.New("password has changed")
	ErrSetupRequired     = errors.New("the first administrator requires setup")
	ErrSetupComplete     = errors.New("setup is complete")
	ErrLastAdministrator = errors.New("no administrator would remain")
	ErrTokenSpent        = errors.New("token is not usable")
	ErrSessionEnded      = errors.New("session has ended")

	ErrLastPasswordAdministrator = errors.New("no administrator with a password would remain")

	ErrDeclaredAdministrator = errors.New("a declaration makes a principal an administrator")
)

// Attribution names the caller of an operation.
type Attribution struct {
	Actor      string // ID of the acting principal; empty when there is none or it is not known
	OnBehalfOf string // ID of the party the actor acts for, in the actor's own terms and never a name; empty when there is none
}

// AuthState is the authentication state of the deployment.
type AuthState struct {
	Mode           string
	LegacyTrust    bool  // an earlier release created the store
	AccessRevision int64 // 0 until an access declaration is applied

	HasAdministrator bool // an enabled principal holds RoleAdmin on RootScopeID
}

// Principal is a user or a service account.
type Principal struct {
	ID         string // random text, never reused
	Kind       string
	Name       string    // as given; unique within Kind by PrincipalNameKey
	DisabledAt time.Time // zero while enabled
	Declared   bool      // an access declaration owns the record
}

// RoleBinding grants a principal one role on one scope.
type RoleBinding struct {
	PrincipalID string
	ScopeID     string
	Role        string
	Declared    bool
}

// User is a user and the role it holds on [RootScopeID], empty for none.
type User struct {
	Principal
	Role        string
	HasPassword bool
}

// ServiceAccount is a service account, the role it holds on [RootScopeID],
// empty for none, and what its tokens say together. A token is active when it
// is not revoked and expires later than the time of the read or not at all.
type ServiceAccount struct {
	Principal
	Role             string
	LastUsedAt       time.Time // zero until the first use
	ActiveTokens     int
	NextTokenExpiry  time.Time // zero when no active token expires
	LastTokenExpired time.Time // zero when no unrevoked token has expired
}

// ExternalIdentity is a subject an identity provider or a trusted proxy
// vouches for. Both parts are required and compared exactly.
type ExternalIdentity struct {
	Issuer  string
	Subject string
}

const maxPrincipalNameLength = 254

// PrincipalNameKey returns the form under which name is unique and looked up,
// or ErrPrincipalName.
func PrincipalNameKey(name string) (string, error) {
	if len(name) == 0 || len(name) > maxPrincipalNameLength {
		return "", ErrPrincipalName
	}
	for i := range len(name) {
		c := name[i]
		letterOrDigit := 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
		if !letterOrDigit && (i == 0 || !strings.ContainsRune("._@+-", rune(c))) {
			return "", ErrPrincipalName
		}
	}

	// Lower-casing comes after the character check because strings.ToLower
	// turns the Kelvin sign into an ASCII k.
	key := strings.ToLower(name)
	if isReservedPrincipalName(key) {
		return "", ErrPrincipalName
	}
	return key, nil
}

func isReservedPrincipalName(key string) bool {
	switch key {
	case HostPrincipalID, NetworkPrincipalID:
		return true
	// Beside an action in the audit trail, these would read as Sortie itself.
	case "sortie", "system":
		return true
	}
	return false
}

// IdentityStore records who may act on the deployment. An administrator is an
// enabled principal with RoleAdmin on RootScopeID, whether or not it can sign
// in yet. A write that would leave no administrator returns
// ErrLastAdministrator. One that would take the role from an administrator with
// a password and leave none that has one returns ErrLastPasswordAdministrator,
// unless its actor is another administrator by a declared binding.
//
// Writes that read or change more than one record beside their audit event,
// here or in SingleUseTokenStore, AuthSessionStore, or APITokenStore, never
// overlap. Two of them cannot both pass a check that only one may pass, and the
// later one gets the error named at its method, not a uniqueness error of the
// database.
//
// A write of these contracts that changes a record appends one AuditEvent in the
// same transaction. An exchange that revokes API tokens also appends one more
// for each. A write that changes nothing or returns an error appends none. The
// caller is by, and its Actor is required. A sign-in and an exchange take no by,
// because the credential they accept says who acts.
type IdentityStore interface {
	GetAuthState(ctx context.Context) (AuthState, error)
	// CreatePrincipal stores p with the identities that resolve to it and with
	// its binding to role on RootScopeID, all or nothing; an empty role stores
	// no binding. It returns ErrPrincipalName, ErrIdentityLinked, ErrNameTaken,
	// or, for RoleAdmin while no administrator exists, ErrSetupRequired, the
	// first that applies in this order, so the later of two simultaneous first
	// sign-ins of one person finds the user by the identity. A kind that is not
	// one of the Principal constants is an error, because an administrator of
	// such a kind would let the last real one be removed. The actor of a first
	// sign-in is p itself.
	CreatePrincipal(ctx context.Context, p Principal, role string, identities []ExternalIdentity, at time.Time, by Attribution) error
	// ListUsers returns every principal of kind PrincipalUser in name order. A
	// disabled user is included with the role it holds and whether it has a
	// password.
	ListUsers(ctx context.Context) ([]User, error)
	// ListServiceAccounts returns every principal of kind PrincipalService in
	// name order. A disabled account is included with the role it holds. Its
	// last use counts revoked and expired tokens too, and its active tokens are
	// those at now. A zero now is an error.
	ListServiceAccounts(ctx context.Context, now time.Time) ([]ServiceAccount, error)
	// GetPrincipal also returns a disabled principal.
	GetPrincipal(ctx context.Context, id string) (Principal, bool, error)
	// GetLinkedPrincipal also returns a disabled principal, so a disabled
	// person is refused and not taken for a first sign-in.
	GetLinkedPrincipal(ctx context.Context, identity ExternalIdentity) (Principal, bool, error)
	// DisablePrincipal ends the principal's sessions, API tokens, and unused
	// single-use tokens for good. Disabling twice keeps the first time. It
	// returns ErrUnknownPrincipal, ErrLastAdministrator, or
	// ErrLastPasswordAdministrator.
	DisablePrincipal(ctx context.Context, id string, at time.Time, by Attribution) error
	// SaveRoleBinding replaces the principal's binding on the scope. It returns
	// ErrUnknownPrincipal, ErrUnknownScope, ErrLastAdministrator,
	// ErrLastPasswordAdministrator, or, when it would create the first
	// administrator, ErrSetupRequired.
	SaveRoleBinding(ctx context.Context, b RoleBinding, at time.Time, by Attribution) error
	// DeleteRoleBinding returns ErrLastAdministrator or
	// ErrLastPasswordAdministrator. An absent binding is a no-op.
	DeleteRoleBinding(ctx context.Context, principalID, scopeID string, at time.Time, by Attribution) error
	// ListRoleBindings returns nothing for a disabled principal.
	ListRoleBindings(ctx context.Context, principalID string) ([]RoleBinding, error)
	// SetAuthMode stores mode, one of the AuthMode constants. The mode that is
	// stored already succeeds and changes nothing, with or without an
	// administrator. It returns ErrSetupRequired for AuthModeOn while no
	// administrator exists, and ErrDeclaredAdministrator for AuthModeOff while
	// a declared binding makes an enabled principal an administrator.
	SetAuthMode(ctx context.Context, mode string, at time.Time, by Attribution) error
}
