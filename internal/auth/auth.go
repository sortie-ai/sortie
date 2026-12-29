// Package auth decides who sent an HTTP request and what that caller may do.
package auth

import "context"

// Role is a principal's role on the root scope. It holds every lower role, and
// the zero Role holds nothing.
type Role uint8

// Roles, from the lowest to the highest.
const (
	RoleViewer Role = iota + 1
	RoleOperator
	RoleAdmin
)

// Principal is the caller of one request.
type Principal struct {
	ID     string // as the audit trail and the log name the caller; empty for an anonymous one
	Role   Role
	Method string // "network_trust" or "anonymous"
}

type principalKey struct{}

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
	AllowAnyoneWhileOff                   // RequireViewer once authentication is on
	RequireViewer
	RequireOperator
	RequireAdmin
)

// Admits reports whether p may use a route of this access.
func (a Access) Admits(p Principal) bool {
	switch a {
	case AllowAnyone:
		return true
	case AllowAnyoneWhileOff, RequireViewer:
		return p.Role >= RoleViewer
	case RequireOperator:
		return p.Role >= RoleOperator
	case RequireAdmin:
		return p.Role >= RoleAdmin
	default:
		return false
	}
}
