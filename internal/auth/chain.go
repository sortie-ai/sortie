package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sortie-ai/sortie/internal/storage"
)

const (
	methodHost         = "host"
	methodAPIToken     = "api_token"
	methodPassword     = "password"
	methodNetworkTrust = "network_trust"
	methodAnonymous    = "anonymous"
)

// maxLoggedHosts bounds the memory of the chain, because the caller chooses
// Host.
const maxLoggedHosts = 100

// decisionTimeout covers all store calls of one decision together, because a
// session needs several and separate limits would add up.
const decisionTimeout = time.Second

// IdentityReader reads what a [Chain] needs to resolve a caller, with the
// contracts of [storage.IdentityStore], [storage.AuthSessionStore], and
// [storage.APITokenStore].
type IdentityReader interface {
	GetAuthState(ctx context.Context) (storage.AuthState, error)
	GetAPIToken(ctx context.Context, hash [sha256.Size]byte, now time.Time) (storage.APIToken, bool, error)
	GetAuthSession(ctx context.Context, idHash [sha256.Size]byte, now time.Time) (storage.AuthSession, bool, error)
	ListRoleBindings(ctx context.Context, principalID string) ([]storage.RoleBinding, error)
}

// UseRecorder records the use of a session or an API token, with the contracts
// of [storage.AuthSessionStore] and [storage.APITokenStore].
type UseRecorder interface {
	TouchAuthSession(ctx context.Context, idHash [sha256.Size]byte, at, unusedSince time.Time) error
	TouchAPIToken(ctx context.Context, id string, at, unusedSince time.Time) error
}

// Settings is what the configuration contributes to a [Chain].
type Settings struct {
	TrustNetwork    bool
	Hosts           []string // names of the allowed hosts and of the public URL, addresses and localhost left out
	AllowedHostsSet bool
	PublicURL       string // scheme and host of the public URL, port included; empty when none is set

	TrustedProxies         []netip.Prefix // peers whose report of the scheme is believed
	AllowInsecureTransport bool           // accepts a credential over every transport

	MetricsAnonymous bool // serves /metrics to a listed Host without a credential, in both modes
}

// Errors of [Chain.Resolve].
var (
	ErrHostNotAllowed     = errors.New("request host is outside the allowlist")
	ErrSetupIncomplete    = errors.New("setup is incomplete")
	ErrNetworkNotTrusted  = errors.New("a caller without a credential is not trusted")
	ErrCredentialRequired = errors.New("request needs a valid credential")
	ErrTokenNotValid      = errors.New("API token is not valid")
	ErrOriginRequired     = errors.New("state-changing request of a session names no origin")
)

// Exposure says how callers without a credential reach the deployment.
type Exposure struct {
	ServedHosts []string // unlisted names served without a credential, ascending
}

// Remedy says how the host turns sign-in on.
type Remedy string

// The remedies, each for what the host socket and the store allow.
const (
	RemedySetupLink        Remedy = "setup_link"
	RemedyAuthOn           Remedy = "auth_on"
	RemedySetupFile        Remedy = "setup_file"
	RemedyStoppedSetupLink Remedy = "stopped_setup_link"
	RemedyStoppedAuthOn    Remedy = "stopped_auth_on"
)

// Openness is what the state route tells an admitted caller about the mode.
type Openness struct {
	Remedy   Remedy    // empty while the mode is on
	Exposure *Exposure // nil when no banner is due
}

// An authenticator that does not own the request reports mine false and no
// error. One that owns an invalid credential returns ErrCredentialRequired, or
// errStaleSession for a cookie that an anonymous path ignores. An
// authenticator that serves a caller without a credential has to apply the Host
// rule itself, so that a valid credential never meets it. extends says that the
// request is a use of the session.
type authenticator func(r *http.Request, access Access, state storage.AuthState, extends bool) (p Principal, mine bool, err error)

// Chain resolves callers and is safe for concurrent use.
type Chain struct {
	reads          IdentityReader
	uses           UseRecorder
	settings       Settings
	logger         *slog.Logger
	authenticators []authenticator
	now            func() time.Time

	startState      atomic.Pointer[storage.AuthState]
	stateUnreadable atomic.Bool // the failed read is logged and none has succeeded since

	// Written by WarnAtStart before the chain serves.
	beyondLoopback bool

	mu          sync.Mutex
	loggedHosts map[string]bool // whether the name was served without a credential
	lastRefusal refusalRecord
	closed      bool

	lookups       sync.WaitGroup
	lookupContext context.Context // ends with Close, not with any request
	endLookups    context.CancelFunc
}

// NewChain returns a chain that reads from reads on every request that needs
// it and records the use of a session or an API token through uses, which may
// wait for a writer. A nil logger means [slog.Default].
func NewChain(reads IdentityReader, uses UseRecorder, settings Settings, logger *slog.Logger) *Chain {
	if logger == nil {
		logger = slog.Default()
	}
	c := &Chain{
		reads:       reads,
		uses:        uses,
		settings:    settings,
		logger:      logger,
		now:         time.Now,
		loggedHosts: make(map[string]bool),
	}
	c.lookupContext, c.endLookups = context.WithCancel(context.Background())
	c.authenticators = []authenticator{c.session, c.network, c.anonymous}
	return c
}

// Close ends what LogRefusedCredential left running and waits for it. A closed
// chain records no refusal.
func (c *Chain) Close() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()

	c.endLookups()
	c.lookups.Wait()
}

// Resolve returns the caller of r on a route of the given access. An automatic
// request extends no session, though it is a use of an API token. staleCookie
// says that r carries a session cookie that is no longer good, so the response
// should clear it, whether or not r is served. It returns ErrHostNotAllowed,
// ErrSetupIncomplete, ErrNetworkNotTrusted, ErrCredentialRequired,
// ErrTokenNotValid, ErrOriginRequired, or a wrapped read error. The result
// does not say that access admits the principal; check that with [Access.Admits].
func (c *Chain) Resolve(r *http.Request, access Access, isAutomatic bool) (p Principal, staleCookie bool, err error) {
	// Neither the host, the opt-out of /metrics, nor a token depends on the
	// mode, so all are decided before the state is read.
	if p, decided := c.resolveWithoutStore(r, access); decided {
		return p, false, nil
	}

	client := r.Context()
	ctx, cancel := context.WithTimeout(client, decisionTimeout)
	defer cancel()
	r = r.WithContext(ctx)

	if p, mine, err := c.apiToken(r, access); mine {
		return p, false, err
	}

	var state storage.AuthState
	// The probes are AllowAnyone and, without a session cookie, must answer
	// without I/O.
	if access != AllowAnyone {
		state, err = c.authenticationState(r, client)
		if err != nil {
			return Principal{}, false, err
		}
	}
	anonymousPath := access == AllowAnyone || access == AllowAnyoneWhileOff && state.Mode == storage.AuthModeOff
	// An anonymous path has to answer without waiting for a writer.
	extends := !isAutomatic && !anonymousPath

	for _, authenticate := range c.authenticators {
		p, mine, err := authenticate(r, access, state, extends)
		if errors.Is(err, errStaleSession) {
			staleCookie = true
			if anonymousPath {
				continue
			}
			if c.needsSetup(state) {
				return Principal{}, staleCookie, ErrSetupIncomplete
			}
			return Principal{}, staleCookie, ErrCredentialRequired
		}
		if err != nil {
			return Principal{}, staleCookie, err
		}
		if mine {
			return p, staleCookie, nil
		}
	}

	switch {
	case c.needsSetup(state):
		return Principal{}, staleCookie, ErrSetupIncomplete
	case state.Mode == storage.AuthModeOff && !c.trustsNetwork(state):
		return Principal{}, staleCookie, ErrNetworkNotTrusted
	default:
		return Principal{}, staleCookie, ErrCredentialRequired
	}
}

func (c *Chain) trustsNetwork(state storage.AuthState) bool {
	return c.settings.TrustNetwork || state.LegacyTrust
}

// needsSetup is false where trust would serve the caller elsewhere, which then
// needs a credential, and once an administrator exists, which refuses a setup
// link.
func (c *Chain) needsSetup(state storage.AuthState) bool {
	return state.Mode == storage.AuthModeOff && !c.trustsNetwork(state) && !state.HasAdministrator
}

// KeepStartState reads the authentication state and, while it says off, keeps
// it to decide a request whose own read of the state fails. Call it once,
// before the chain serves, and only for a store that no other process changes.
// A new write that can turn authentication on has to forget the start state
// first.
func (c *Chain) KeepStartState(ctx context.Context) error {
	state, err := c.readState(ctx)
	if err != nil {
		return err
	}
	if state.Mode == storage.AuthModeOff {
		c.startState.Store(&state)
	}
	return nil
}

// WarnAtStart logs the exposure warning when it is due. It reads the state
// whether or not the warning can be due, so an error means that the chain
// cannot serve. Call it before the chain serves, because [Chain.Openness] uses
// what it learns about listener.
func (c *Chain) WarnAtStart(ctx context.Context, listener net.Addr) error {
	state, err := c.readState(ctx)
	if err != nil {
		return err
	}

	c.beyondLoopback = !isLoopback(listener)
	if c.bannerDue(state, nil) {
		c.logger.WarnContext(ctx, "http server serves callers beyond loopback without a credential; complete setup to require one",
			slog.Bool("legacy_trust", state.LegacyTrust),
			slog.Bool("trust_network", c.settings.TrustNetwork))
	}
	return nil
}

// Openness returns the remedy and the exposure that the state route reports to
// an admitted caller. byCommand says that sortie admin reaches this process. An
// error means that neither the store nor the start state answered.
func (c *Chain) Openness(r *http.Request, byCommand bool) (Openness, error) {
	client := r.Context()
	ctx, cancel := context.WithTimeout(client, decisionTimeout)
	defer cancel()

	state, err := c.authenticationState(r.WithContext(ctx), client)
	if err != nil || state.Mode != storage.AuthModeOff {
		return Openness{}, err
	}
	openness := Openness{Remedy: signInRemedy(state, byCommand)}
	if served := c.servedHosts(); c.bannerDue(state, served) {
		openness.Exposure = &Exposure{ServedHosts: served}
	}
	return openness, nil
}

func (c *Chain) bannerDue(state storage.AuthState, servedHosts []string) bool {
	if state.Mode != storage.AuthModeOff || !c.trustsNetwork(state) {
		return false
	}
	// A configured name shows a proxy in front of a loopback listener.
	return c.beyondLoopback || len(c.settings.Hosts) > 0 || len(servedHosts) > 0
}

func signInRemedy(state storage.AuthState, byCommand bool) Remedy {
	switch {
	case byCommand && state.HasAdministrator:
		return RemedyAuthOn
	case byCommand:
		return RemedySetupLink
	case state.HasAdministrator:
		return RemedyStoppedAuthOn
	case state.LegacyTrust:
		return RemedyStoppedSetupLink
	default:
		return RemedySetupFile
	}
}

// servedHosts leaves out a Host that did not parse, which no configuration
// could name.
func (c *Chain) servedHosts() []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	var names []string
	for name, served := range c.loggedHosts {
		if served && name != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func (c *Chain) readState(ctx context.Context) (storage.AuthState, error) {
	state, err := c.reads.GetAuthState(ctx)
	if err != nil {
		return storage.AuthState{}, fmt.Errorf("read authentication state: %w", err)
	}
	return state, nil
}

// authenticationState reads the state and, when that fails, answers with the
// start state if there is one. client is the context of r without the deadline
// of the decision.
func (c *Chain) authenticationState(r *http.Request, client context.Context) (storage.AuthState, error) {
	state, err := c.readState(r.Context())
	if err == nil {
		c.stateUnreadable.Store(false)
		return state, nil
	}

	// Loaded only now: a copy taken before the read could be outdated by a
	// write that turned authentication on while the read was failing.
	kept := c.startState.Load()
	if kept == nil {
		return storage.AuthState{}, err
	}
	// The read of a client that left fails whatever the state of the store.
	if client.Err() == nil && c.stateUnreadable.CompareAndSwap(false, true) {
		c.logger.ErrorContext(r.Context(), "failed to read authentication state",
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Any("error", err))
	}
	return *kept, nil
}

// resolveWithoutStore decides the requests for which neither the store nor a
// credential is read.
func (c *Chain) resolveWithoutStore(r *http.Request, access Access) (Principal, bool) {
	if p, mine := c.host(r); mine {
		return p, true
	}
	if !c.settings.MetricsAnonymous || access != AllowAnyoneWhileOff {
		return Principal{}, false
	}
	if _, listed := c.listedHost(r.Host); !listed {
		return Principal{}, false
	}
	return Principal{Role: RoleViewer, Method: methodAnonymous}, true
}

// forgetStartState drops the start state. It is safe for concurrent use.
func (c *Chain) forgetStartState() {
	c.startState.Store(nil)
}

// host reads and clears no cookie, so that whatever else the request carries
// cannot change who the host is.
func (c *Chain) host(r *http.Request) (Principal, bool) {
	if marked, _ := r.Context().Value(hostPeerKey{}).(bool); !marked {
		return Principal{}, false
	}
	return Principal{ID: storage.HostPrincipalID, Role: RoleAdmin, Method: methodHost}, true
}

func (c *Chain) network(r *http.Request, access Access, state storage.AuthState, _ bool) (Principal, bool, error) {
	// RequireCredential and RequireSession routes act on the session or tokens
	// of their caller, and network has neither.
	if access == AllowAnyone || access == RequireCredential || access == RequireSession || state.Mode != storage.AuthModeOff || !c.trustsNetwork(state) {
		return Principal{}, false, nil
	}
	p := Principal{ID: storage.NetworkPrincipalID, Role: RoleOperator, Method: methodNetworkTrust}
	return c.serveWithoutCredential(r, state, p)
}

func (c *Chain) anonymous(r *http.Request, access Access, state storage.AuthState, _ bool) (Principal, bool, error) {
	switch {
	case access == AllowAnyone:
		return Principal{Method: methodAnonymous}, true, nil
	case access == AllowAnyoneWhileOff && (state.Mode == storage.AuthModeOff || c.settings.MetricsAnonymous):
		return c.serveWithoutCredential(r, state, Principal{Role: RoleViewer, Method: methodAnonymous})
	default:
		return Principal{}, false, nil
	}
}

// serveWithoutCredential applies the Host rule, which closes DNS rebinding, to
// a caller that presented nothing.
func (c *Chain) serveWithoutCredential(r *http.Request, state storage.AuthState, p Principal) (Principal, bool, error) {
	name, listed := c.listedHost(r.Host)
	if listed {
		return p, true, nil
	}

	// A store of an earlier release keeps serving any Host until the operator
	// states the allowed ones, but only while authentication is off.
	served := state.Mode == storage.AuthModeOff && state.LegacyTrust && !c.settings.AllowedHostsSet
	c.logUnlistedHost(r.Context(), name, served)
	if !served {
		return Principal{}, true, ErrHostNotAllowed
	}
	return p, true, nil
}

// listedHost reports whether the Host rule admits host as it is, and the name
// in it, which is empty when host does not parse.
func (c *Chain) listedHost(host string) (name string, listed bool) {
	// Every browser sends a Host, so a request without one is not rebinding.
	if host == "" {
		return "", true
	}
	name, ok := ParseHost(host)
	return name, ok && (name == "" || name == "localhost" || slices.Contains(c.settings.Hosts, name))
}

// logUnlistedHost logs each name once. A Host that does not parse has the
// empty name.
func (c *Chain) logUnlistedHost(ctx context.Context, name string, served bool) {
	if !c.recordHost(name, served) {
		return
	}
	attrs := []slog.Attr{slog.String("host", name), slog.Bool("served", served)}
	if name != "" {
		attrs = append(attrs, slog.String("remedy", "server.allowed_hosts: ["+name+"]"))
	}
	c.logger.LogAttrs(ctx, slog.LevelWarn, "request host is outside the allowlist", attrs...)
}

// recordHost reports whether name is new, and keeps that it was served once
// any request under it was.
func (c *Chain) recordHost(name string, served bool) (isNew bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	wasServed, seen := c.loggedHosts[name]
	if !seen && len(c.loggedHosts) >= maxLoggedHosts {
		return false
	}
	c.loggedHosts[name] = wasServed || served
	return !seen
}

// isLoopback reports false for an address it cannot parse, so that doubt
// draws the warning.
func isLoopback(listener net.Addr) bool {
	addrPort, err := netip.ParseAddrPort(listener.String())
	return err == nil && addrPort.Addr().IsLoopback()
}
