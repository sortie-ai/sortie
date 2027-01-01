// Package auth decides who sent an HTTP request and what that caller may do.
package auth

import (
	"context"

	"github.com/sortie-ai/sortie/internal/storage"
)

// Role is a principal's role on the root scope. It holds every lower role, and
// the zero Role holds nothing.
type Role uint8

// Roles, from the lowest to the highest.
const (
	RoleViewer Role = iota + 1
	RoleOperator
	RoleAdmin
)

// ParseRole returns the role of the given stored name, whose letter case
// matters, and whether there is one.
func ParseRole(name string) (Role, bool) {
	switch name {
	case storage.RoleViewer:
		return RoleViewer, true
	case storage.RoleOperator:
		return RoleOperator, true
	case storage.RoleAdmin:
		return RoleAdmin, true
	default:
		return 0, false
	}
}

// String returns the stored name of r, and an empty string for the zero Role.
func (r Role) String() string {
	switch r {
	case RoleViewer:
		return storage.RoleViewer
	case RoleOperator:
		return storage.RoleOperator
	case RoleAdmin:
		return storage.RoleAdmin
	default:
		return ""
	}
}

// Principal is the caller of one request.
type Principal struct {
	ID     string // as the audit trail and the log name the caller; empty for an anonymous one
	Role   Role
	Method string // "host", "api_token", "password", "network_trust", or "anonymous"
}

type principalKey struct{}

type hostPeerKey struct{}

// WithHostPeer returns a copy of ctx that a [Chain] resolves to the host
// principal without a credential. Only a server that has established that its
// caller controls the host may mark a request with it.
func WithHostPeer(ctx context.Context) context.Context {
	return context.WithValue(ctx, hostPeerKey{}, true)
}

// WithPrincipal returns a copy of ctx that carries p.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom returns the principal that ctx carries, and whether it carries
// one.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

// Access is what a route requires of its caller. The zero Access states nothing
// and admits nobody.
type Access uint8

// The accesses a route can state.
const (
	AllowAnyone         Access = iota + 1 // in every mode, under any Host
	AllowAnyoneWhileOff                   // RequireViewer once authentication is on, unless Settings.MetricsAnonymous serves the request
	RequireCredential                     // any principal that presented one, with or without a role
	RequireSession                        // a person who signed in, with or without a role, and no token, host, or network caller
	RequireViewer
	RequireOperator
	RequireAdmin
	RequireHost // the host principal alone, whatever role another holds
)

// Admits reports whether p may use a route of this access.
func (a Access) Admits(p Principal) bool {
	switch a {
	case AllowAnyone:
		return true
	case RequireCredential:
		return p.ID != ""
	case RequireSession:
		return isSessionMethod(p.Method)
	case AllowAnyoneWhileOff, RequireViewer:
		return p.Role >= RoleViewer
	case RequireOperator:
		return p.Role >= RoleOperator
	case RequireAdmin:
		return p.Role >= RoleAdmin
	case RequireHost:
		return p.ID == storage.HostPrincipalID
	default:
		return false
	}
}
