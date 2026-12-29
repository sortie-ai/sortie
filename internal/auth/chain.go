package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sync"

	"github.com/sortie-ai/sortie/internal/storage"
)

const (
	methodNetworkTrust = "network_trust"
	methodAnonymous    = "anonymous"
)

// maxLoggedHosts bounds the memory of the chain, because the caller chooses
// Host.
const maxLoggedHosts = 100

// StateReader reads the stored authentication state. [storage.IdentityStore]
// satisfies it.
type StateReader interface {
	GetAuthState(ctx context.Context) (storage.AuthState, error)
}

// Settings is what the configuration contributes to a [Chain].
type Settings struct {
	TrustNetwork    bool
	Hosts           []string // names of the allowed hosts and of the public URL, addresses and localhost left out
	AllowedHostsSet bool
}

// Errors of [Chain.Resolve].
var (
	ErrHostNotAllowed     = errors.New("request host is outside the allowlist")
	ErrSetupIncomplete    = errors.New("setup is incomplete")
	ErrCredentialRequired = errors.New("request needs a valid credential")
)

// An authenticator that does not own the request reports mine false and no
// error. One that owns an invalid credential returns ErrCredentialRequired. An
// authenticator that serves a caller without a credential has to apply the Host
// rule itself, so that a valid credential never meets it.
type authenticator func(r *http.Request, access Access, state storage.AuthState) (p Principal, mine bool, err error)

// Chain resolves callers and is safe for concurrent use.
type Chain struct {
	states         StateReader
	settings       Settings
	logger         *slog.Logger
	authenticators []authenticator

	mu          sync.Mutex
	loggedHosts map[string]struct{}
}

// NewChain returns a chain that reads the state from states on every request
// that needs it. A nil logger means [slog.Default].
func NewChain(states StateReader, settings Settings, logger *slog.Logger) *Chain {
	if logger == nil {
		logger = slog.Default()
	}
	c := &Chain{
		states:      states,
		settings:    settings,
		logger:      logger,
		loggedHosts: make(map[string]struct{}),
	}
	c.authenticators = []authenticator{c.network, c.anonymous}
	return c
}

// Resolve returns the caller of r on a route of the given access. It returns
// ErrHostNotAllowed, ErrSetupIncomplete, ErrCredentialRequired, or a wrapped
// read error. The result does not say that access admits the principal; check
// that with [Access.Admits].
func (c *Chain) Resolve(r *http.Request, access Access) (Principal, error) {
	var state storage.AuthState
	// The probes are AllowAnyone and must answer without I/O.
	if access != AllowAnyone {
		var err error
		state, err = c.readState(r.Context())
		if err != nil {
			return Principal{}, err
		}
	}

	for _, authenticate := range c.authenticators {
		p, mine, err := authenticate(r, access, state)
		if err != nil {
			return Principal{}, err
		}
		if mine {
			return p, nil
		}
	}

	if state.Mode == storage.AuthModeOff {
		return Principal{}, ErrSetupIncomplete
	}
	return Principal{}, ErrCredentialRequired
}

// WarnAtStart logs the exposure warning when it is due. It reads the state
// whether or not the warning can be due, so an error means that the chain
// cannot serve.
func (c *Chain) WarnAtStart(ctx context.Context, listener net.Addr) error {
	state, err := c.readState(ctx)
	if err != nil {
		return err
	}

	servesNetwork := state.Mode == storage.AuthModeOff && (state.LegacyTrust || c.settings.TrustNetwork)
	// A configured name shows a proxy in front of a loopback listener.
	beyondLoopback := !isLoopback(listener) || len(c.settings.Hosts) > 0
	if servesNetwork && beyondLoopback {
		c.logger.WarnContext(ctx, "http server serves callers beyond loopback without a credential; complete setup to require one",
			slog.Bool("legacy_trust", state.LegacyTrust),
			slog.Bool("trust_network", c.settings.TrustNetwork))
	}
	return nil
}

func (c *Chain) readState(ctx context.Context) (storage.AuthState, error) {
	state, err := c.states.GetAuthState(ctx)
	if err != nil {
		return storage.AuthState{}, fmt.Errorf("read authentication state: %w", err)
	}
	return state, nil
}

func (c *Chain) network(r *http.Request, access Access, state storage.AuthState) (Principal, bool, error) {
	trusted := c.settings.TrustNetwork || state.LegacyTrust
	if access == AllowAnyone || state.Mode != storage.AuthModeOff || !trusted {
		return Principal{}, false, nil
	}
	p := Principal{ID: storage.NetworkPrincipalID, Role: RoleOperator, Method: methodNetworkTrust}
	return c.serveWithoutCredential(r, state, p)
}

func (c *Chain) anonymous(r *http.Request, access Access, state storage.AuthState) (Principal, bool, error) {
	switch {
	case access == AllowAnyone:
		return Principal{Method: methodAnonymous}, true, nil
	case access == AllowAnyoneWhileOff && state.Mode == storage.AuthModeOff:
		return c.serveWithoutCredential(r, state, Principal{Role: RoleViewer, Method: methodAnonymous})
	default:
		return Principal{}, false, nil
	}
}

// serveWithoutCredential applies the Host rule, which closes DNS rebinding, to
// a caller that presented nothing. Only call it in mode off.
func (c *Chain) serveWithoutCredential(r *http.Request, state storage.AuthState, p Principal) (Principal, bool, error) {
	// Every browser sends a Host, so a request without one is not rebinding.
	if r.Host == "" {
		return p, true, nil
	}
	name, ok := ParseHost(r.Host)
	if ok && (name == "" || name == "localhost" || slices.Contains(c.settings.Hosts, name)) {
		return p, true, nil
	}

	// A store of an earlier release keeps serving any Host until the operator
	// states the allowed ones.
	served := state.LegacyTrust && !c.settings.AllowedHostsSet
	c.logUnlistedHost(r.Context(), name, served)
	if !served {
		return Principal{}, true, ErrHostNotAllowed
	}
	return p, true, nil
}

// logUnlistedHost logs each name once. A Host that does not parse has the
// empty name.
func (c *Chain) logUnlistedHost(ctx context.Context, name string, served bool) {
	if !c.firstSightOfHost(name) {
		return
	}
	attrs := []slog.Attr{slog.String("host", name), slog.Bool("served", served)}
	if name != "" {
		attrs = append(attrs, slog.String("remedy", "server.allowed_hosts: ["+name+"]"))
	}
	c.logger.LogAttrs(ctx, slog.LevelWarn, "request host is outside the allowlist", attrs...)
}

func (c *Chain) firstSightOfHost(name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	if _, seen := c.loggedHosts[name]; seen || len(c.loggedHosts) >= maxLoggedHosts {
		return false
	}
	c.loggedHosts[name] = struct{}{}
	return true
}

// isLoopback reports false for an address it cannot parse, so that doubt
// draws the warning.
func isLoopback(listener net.Addr) bool {
	addrPort, err := netip.ParseAddrPort(listener.String())
	return err == nil && addrPort.Addr().IsLoopback()
}
