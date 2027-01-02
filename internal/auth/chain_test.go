package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/storage/sqlite"
	"github.com/sortie-ai/sortie/internal/waittest"
)

const (
	unknownToken         = "sortie_sa_0123456789abcdef0123456789abcdef01234567dce7f282"
	unknownPersonalToken = "sortie_pat_0123456789abcdef0123456789abcdef01234567ce061f0f"
)

type stubStates struct {
	state storage.AuthState
	err   error
}

func (s stubStates) GetAuthState(context.Context) (storage.AuthState, error) {
	return s.state, s.err
}

func (stubStates) GetAuthSession(context.Context, [sha256.Size]byte, time.Time) (storage.AuthSession, bool, error) {
	return storage.AuthSession{}, false, nil
}

func (stubStates) ListRoleBindings(context.Context, string) ([]storage.RoleBinding, error) {
	return nil, nil
}

func (stubStates) GetAPIToken(context.Context, [sha256.Size]byte, time.Time) (storage.APIToken, bool, error) {
	return storage.APIToken{}, false, nil
}

func (stubStates) TouchAPIToken(context.Context, string, time.Time, time.Time) error {
	return nil
}

func (stubStates) TouchAuthSession(context.Context, [sha256.Size]byte, time.Time, time.Time) error {
	return nil
}

type countingStates struct {
	stubStates
	reads int
}

func (s *countingStates) GetAuthState(ctx context.Context) (storage.AuthState, error) {
	s.reads++
	return s.stubStates.GetAuthState(ctx)
}

func (s *countingStates) GetAuthSession(ctx context.Context, idHash [sha256.Size]byte, now time.Time) (storage.AuthSession, bool, error) {
	s.reads++
	return s.stubStates.GetAuthSession(ctx, idHash, now)
}

func (s *countingStates) ListRoleBindings(ctx context.Context, principalID string) ([]storage.RoleBinding, error) {
	s.reads++
	return s.stubStates.ListRoleBindings(ctx, principalID)
}

func (s *countingStates) GetAPIToken(ctx context.Context, hash [sha256.Size]byte, now time.Time) (storage.APIToken, bool, error) {
	s.reads++
	return s.stubStates.GetAPIToken(ctx, hash, now)
}

func requestFor(host string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/api/v1/state", nil)
	r.RemoteAddr = "127.0.0.1:50000"
	r.Host = host
	return r
}

func bearerRequest(host string, tokens ...string) *http.Request {
	r := requestFor(host)
	for _, token := range tokens {
		r.Header.Add("Authorization", "Bearer "+token)
	}
	return r
}

func newServiceToken(t *testing.T, store *sqlite.Store, role, roleCap string) string {
	t.Helper()
	ctx := waittest.Context(t)
	by := storage.Attribution{Actor: "ada-id"}
	account := storage.Principal{ID: "bot-id", Kind: storage.PrincipalService, Name: "bot"}
	if err := store.CreatePrincipal(ctx, account, role, nil, accountsEpoch, by); err != nil {
		t.Fatalf("CreatePrincipal(bot, %q) = %v, want nil", role, err)
	}
	value := newAPIToken(APITokenPrefix)
	token := storage.APIToken{ID: "token-id", PrincipalID: "bot-id", Name: "ci", Prefix: APITokenPrefix, Hash: sha256.Sum256([]byte(value)), RoleCap: roleCap}
	if err := store.CreateAPIToken(ctx, token, [sha256.Size]byte{}, accountsEpoch, by); err != nil {
		t.Fatalf("CreateAPIToken(cap %q) = %v, want nil", roleCap, err)
	}
	return value
}

type failingTokenUses struct{ *sqlite.Store }

func (failingTokenUses) TouchAPIToken(context.Context, string, time.Time, time.Time) error {
	return errors.New("database is locked")
}

func TestAccessAdmits(t *testing.T) {
	t.Parallel()

	tests := []struct {
		access Access
		role   Role
		want   bool
	}{
		{AllowAnyone, 0, true},
		{AllowAnyoneWhileOff, 0, false},
		{AllowAnyoneWhileOff, RoleViewer, true},
		{RequireViewer, 0, false},
		{RequireViewer, RoleViewer, true},
		{RequireOperator, RoleViewer, false},
		{RequireOperator, RoleOperator, true},
		{RequireAdmin, RoleOperator, false},
		{RequireAdmin, RoleAdmin, true},
		{0, RoleAdmin, false},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprintf("access %d role %d", tt.access, tt.role), func(t *testing.T) {
			t.Parallel()

			if got := tt.access.Admits(Principal{Role: tt.role}); got != tt.want {
				t.Errorf("Access(%d).Admits(role %d) = %t, want %t", tt.access, tt.role, got, tt.want)
			}
		})
	}
}

func TestChainResolve(t *testing.T) {
	t.Parallel()

	type outcome struct {
		principal Principal
		err       error
	}
	type byHost struct{ allowed, unlisted outcome }
	var (
		network    = outcome{principal: Principal{ID: "network", Role: RoleOperator, Method: "network_trust"}}
		scraper    = outcome{principal: Principal{Role: RoleViewer, Method: "anonymous"}}
		anyone     = outcome{principal: Principal{Method: "anonymous"}}
		badHost    = outcome{err: ErrHostNotAllowed}
		setup      = outcome{err: ErrSetupIncomplete}
		untrusted  = outcome{err: ErrNetworkNotTrusted}
		credential = outcome{err: ErrCredentialRequired}
	)
	off := storage.AuthState{Mode: storage.AuthModeOff}
	legacy := storage.AuthState{Mode: storage.AuthModeOff, LegacyTrust: true}
	turnedOn := storage.AuthState{Mode: storage.AuthModeOn, LegacyTrust: true}
	turnedOff := storage.AuthState{Mode: storage.AuthModeOff, HasAdministrator: true}

	configs := []struct {
		name     string
		state    storage.AuthState
		settings Settings
		whileOff byHost
		required byHost
	}{
		{"fresh store", off, Settings{}, byHost{scraper, badHost}, byHost{setup, setup}},
		{"administrator with mode off", turnedOff, Settings{}, byHost{scraper, badHost}, byHost{untrusted, untrusted}},
		{"trust_network", off, Settings{TrustNetwork: true}, byHost{network, badHost}, byHost{network, badHost}},
		{"legacy marker", legacy, Settings{}, byHost{network, network}, byHost{network, network}},
		{"legacy marker with allowed_hosts", legacy, Settings{AllowedHostsSet: true}, byHost{network, badHost}, byHost{network, badHost}},
		{"mode on", turnedOn, Settings{TrustNetwork: true}, byHost{credential, credential}, byHost{credential, credential}},
		{"unrecognized mode", storage.AuthState{Mode: "unrecognized"}, Settings{TrustNetwork: true}, byHost{credential, credential}, byHost{credential, credential}},
	}
	accesses := []Access{0, AllowAnyone, AllowAnyoneWhileOff, RequireViewer, RequireOperator, RequireAdmin}
	hosts := []struct {
		host     string
		peer     string
		unlisted bool
	}{
		{host: "Sortie.Example.com.:7678"},
		{host: "127.0.0.1"},
		{host: "localhost:7678"},
		{host: "[::1]:7678", peer: "[::1]:50000"},
		{host: ""},
		{host: "attacker.example", unlisted: true},
		{host: "attacker.example:x", unlisted: true},
	}

	for _, cfg := range configs {
		for _, access := range accesses {
			for _, h := range hosts {
				t.Run(fmt.Sprintf("%s/access %d/host %q", cfg.name, access, h.host), func(t *testing.T) {
					t.Parallel()

					settings := cfg.settings
					settings.Hosts = []string{"sortie.example.com"}
					states := stubStates{state: cfg.state}
					chain := NewChain(states, states, settings, slog.New(slog.DiscardHandler))
					byAccess := cfg.required
					if access == AllowAnyoneWhileOff {
						byAccess = cfg.whileOff
					}
					want := byAccess.allowed
					if h.unlisted {
						want = byAccess.unlisted
					}
					if access == AllowAnyone {
						want = anyone
					}

					r := requestFor(h.host)
					if h.peer != "" {
						r.RemoteAddr = h.peer
					}

					got, _, err := chain.Resolve(r, access, false)

					if got != want.principal || !errors.Is(err, want.err) {
						t.Errorf("Resolve(Host %q, access %d) = %+v, %v, want %+v, %v", h.host, access, got, err, want.principal, want.err)
					}
				})
			}
		}
	}
}

func TestChainResolveHostPeer(t *testing.T) {
	t.Parallel()

	states := &countingStates{}
	chain := NewChain(states, states, Settings{}, slog.New(slog.DiscardHandler))
	r := requestFor("localhost:7678")
	r.AddCookie(&http.Cookie{Name: "sortie_session_7678", Value: "session-id"})

	got, staleCookie, err := chain.Resolve(r.WithContext(WithHostPeer(r.Context())), AllowAnyone, false)

	want := Principal{ID: "host", Role: RoleAdmin, Method: "host"}
	if got != want || staleCookie || err != nil || states.reads != 0 {
		t.Errorf("Resolve(host peer with a cookie) = %+v, stale %t, %v with %d store reads, want %+v, stale false, nil with 0", got, staleCookie, err, states.reads, want)
	}
	for _, tt := range []struct {
		principal Principal
		want      bool
	}{
		{got, true},
		{Principal{ID: "network", Role: RoleOperator, Method: "network_trust"}, false},
		{Principal{ID: "ada-id", Role: RoleAdmin, Method: "password"}, false},
	} {
		if admitted := RequireHost.Admits(tt.principal); admitted != tt.want {
			t.Errorf("RequireHost.Admits(%+v) = %t, want %t", tt.principal, admitted, tt.want)
		}
	}
}

func TestChainResolveCredentialAuthenticator(t *testing.T) {
	t.Parallel()

	store := newAdminStore(t)
	valid := newServiceToken(t, store, storage.RoleViewer, "")
	if err := store.SetAuthMode(waittest.Context(t), storage.AuthModeOff, accountsEpoch, storage.Attribution{Actor: storage.HostPrincipalID}); err != nil {
		t.Fatalf("SetAuthMode(off) = %v, want nil", err)
	}
	chain := NewChain(store, store, Settings{}, slog.New(slog.DiscardHandler))

	tests := []struct {
		name    string
		access  Access
		host    string
		token   string
		want    Principal
		wantErr error
	}{
		{"valid token under an unlisted Host", RequireViewer, "attacker.example", valid, Principal{ID: "bot-id", Role: RoleViewer, Method: "api_token"}, nil},
		{"unknown token where anonymous would serve", AllowAnyoneWhileOff, "localhost", unknownToken, Principal{}, ErrTokenNotValid},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, _, err := chain.Resolve(bearerRequest(tt.host, tt.token), tt.access, false)

			if got != tt.want || !errors.Is(err, tt.wantErr) {
				t.Errorf("Resolve(Host %q, access %d) = %+v, %v, want %+v, %v", tt.host, tt.access, got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestChainAPITokenRoleCap(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		role        string
		roleCap     string
		adminCookie bool
		demoted     bool
		want        Role
	}{
		{name: "cap below the role", role: storage.RoleOperator, roleCap: storage.RoleViewer, want: RoleViewer},
		{name: "cap above the role", role: storage.RoleViewer, roleCap: storage.RoleAdmin, want: RoleViewer},
		{name: "no cap, then a demotion", role: storage.RoleOperator, demoted: true, want: RoleOperator},
		{name: "administrator cookie beside the token", role: storage.RoleViewer, adminCookie: true, want: RoleViewer},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx := waittest.Context(t)
			store := newAdminStore(t)
			r := bearerRequest("localhost:7678", newServiceToken(t, store, tt.role, tt.roleCap))
			if tt.adminCookie {
				session := storage.AuthSession{IDHash: sha256.Sum256([]byte("session-id")), PrincipalID: "ada-id", Method: "password", CreatedAt: accountsEpoch, LastUsedAt: accountsEpoch, ExpiresAt: accountsEpoch.Add(time.Hour)}
				if err := store.CreateAuthSession(ctx, session, libargon2Hash, [sha256.Size]byte{}); err != nil {
					t.Fatalf("CreateAuthSession(ada) = %v, want nil", err)
				}
				r.AddCookie(&http.Cookie{Name: "sortie_session_7678", Value: "session-id"})
			}
			chain := NewChain(store, store, Settings{}, slog.New(slog.DiscardHandler))
			chain.now = func() time.Time { return accountsEpoch }
			assertRole := func(want Role) {
				t.Helper()
				got, _, err := chain.Resolve(r, RequireViewer, false)
				if wantPrincipal := (Principal{ID: "bot-id", Role: want, Method: "api_token"}); got != wantPrincipal || err != nil {
					t.Errorf("Resolve(role %q, cap %q) = %+v, %v, want %+v, nil", tt.role, tt.roleCap, got, err, wantPrincipal)
				}
			}

			assertRole(tt.want)

			if tt.demoted {
				binding := storage.RoleBinding{PrincipalID: "bot-id", ScopeID: storage.RootScopeID, Role: storage.RoleViewer}
				if err := store.SaveRoleBinding(ctx, binding, accountsEpoch, storage.Attribution{Actor: "ada-id"}); err != nil {
					t.Fatalf("SaveRoleBinding(bot, viewer) = %v, want nil", err)
				}
				assertRole(RoleViewer)
			}
		})
	}
}

func TestChainAPITokenForm(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		tokens []string
		reads  int
	}{
		{"wrong checksum", []string{unknownToken[:len(unknownToken)-1] + "3"}, 0},
		{"missing character", []string{unknownToken[:len(unknownToken)-1]}, 0},
		{"two tokens", []string{unknownToken, unknownToken}, 0},
		{"well-formed unknown token", []string{unknownToken}, 1},
		{"well-formed unknown personal token", []string{unknownPersonalToken}, 1},
		{"personal token with a wrong checksum", []string{unknownPersonalToken[:len(unknownPersonalToken)-1] + "3"}, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			for _, route := range []struct {
				access  Access
				wantErr error
				reads   int
			}{
				{RequireViewer, ErrTokenNotValid, tt.reads},
				{AllowAnyone, nil, 0},
			} {
				states := &countingStates{}
				chain := NewChain(states, states, Settings{}, slog.New(slog.DiscardHandler))

				_, _, err := chain.Resolve(bearerRequest("localhost:7678", tt.tokens...), route.access, false)

				if !errors.Is(err, route.wantErr) || states.reads != route.reads {
					t.Errorf("Resolve(%q, access %d) = %v with %d store reads, want %v with %d", tt.tokens, route.access, err, states.reads, route.wantErr, route.reads)
				}
			}
		})
	}
}

func TestChainAPITokenLastUse(t *testing.T) {
	t.Parallel()

	ctx := waittest.Context(t)
	store := newAdminStore(t)
	r := bearerRequest("localhost:7678", newServiceToken(t, store, storage.RoleViewer, ""))
	chain := NewChain(store, store, Settings{}, slog.New(slog.DiscardHandler))
	assertUse := func(chain *Chain, access Access, since, wantStored time.Duration) {
		t.Helper()
		chain.now = func() time.Time { return accountsEpoch.Add(since) }
		if _, _, err := chain.Resolve(r, access, false); err != nil {
			t.Fatalf("Resolve(access %d) at %v = %v, want nil", access, since, err)
		}
		tokens, err := store.ListAPITokens(ctx, "bot-id")
		if err != nil || len(tokens) != 1 {
			t.Fatalf("ListAPITokens(bot) = %d tokens, %v, want 1, nil", len(tokens), err)
		}
		if want := accountsEpoch.Add(wantStored); !tokens[0].LastUsedAt.Equal(want) {
			t.Errorf("last use after Resolve(access %d) at %v = %v, want %v", access, since, tokens[0].LastUsedAt, want)
		}
	}

	assertUse(chain, RequireViewer, 0, 0)
	assertUse(chain, RequireViewer, 59*time.Second, 0)
	assertUse(chain, RequireViewer, time.Minute, time.Minute)

	if err := store.SetAuthMode(ctx, storage.AuthModeOff, accountsEpoch, storage.Attribution{Actor: storage.HostPrincipalID}); err != nil {
		t.Fatalf("SetAuthMode(off) = %v, want nil", err)
	}
	assertUse(chain, AllowAnyoneWhileOff, 2*time.Minute, 2*time.Minute)

	failing := NewChain(store, failingTokenUses{store}, Settings{}, slog.New(slog.DiscardHandler))
	assertUse(failing, RequireViewer, 3*time.Minute, 2*time.Minute)

	if err := store.RevokeAPIToken(ctx, "bot-id", "token-id", accountsEpoch.Add(4*time.Minute), storage.Attribution{Actor: "ada-id"}); err != nil {
		t.Fatalf("RevokeAPIToken(bot) = %v, want nil", err)
	}
	accounts, err := store.ListServiceAccounts(ctx, accountsEpoch)
	if want := accountsEpoch.Add(2 * time.Minute); err != nil || len(accounts) != 1 || !accounts[0].LastUsedAt.Equal(want) {
		t.Errorf("ListServiceAccounts() after the revocation = %+v, %v, want one account last used at %v", accounts, err, want)
	}
}

func TestChainWarnAtStart(t *testing.T) {
	t.Parallel()

	off := storage.AuthState{Mode: storage.AuthModeOff}
	legacy := storage.AuthState{Mode: storage.AuthModeOff, LegacyTrust: true}
	turnedOn := storage.AuthState{Mode: storage.AuthModeOn, LegacyTrust: true}
	trusting := Settings{TrustNetwork: true}
	proxied := Settings{Hosts: []string{"sortie.example.com"}}
	unreadable := errors.New("database is locked")

	tests := []struct {
		name      string
		states    stubStates
		settings  Settings
		listener  string
		wantWarns int
	}{
		{"marker on every interface", stubStates{state: legacy}, Settings{}, "0.0.0.0", 1},
		{"trust_network on a network address", stubStates{state: off}, trusting, "192.0.2.1", 1},
		{"marker on loopback behind a named proxy", stubStates{state: legacy}, proxied, "127.0.0.1", 1},
		{"marker on loopback alone", stubStates{state: legacy}, Settings{}, "127.0.0.1", 0},
		{"marker on IPv6 loopback alone", stubStates{state: legacy}, Settings{}, "::1", 0},
		{"marker on every IPv6 interface", stubStates{state: legacy}, Settings{}, "::", 1},
		{"fresh store on every interface", stubStates{state: off}, proxied, "0.0.0.0", 0},
		{"mode on", stubStates{state: turnedOn}, trusting, "0.0.0.0", 0},
		{"unreadable state where no warning could be due", stubStates{err: unreadable}, Settings{}, "127.0.0.1", 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var logs bytes.Buffer
			chain := NewChain(tt.states, tt.states, tt.settings, slog.New(slog.NewTextHandler(&logs, nil)))

			err := chain.WarnAtStart(t.Context(), &net.TCPAddr{IP: net.ParseIP(tt.listener), Port: 7678})

			if !errors.Is(err, tt.states.err) {
				t.Errorf("WarnAtStart(%s) = %v, want %v", tt.listener, err, tt.states.err)
			}
			if got := strings.Count(logs.String(), "level=WARN"); got != tt.wantWarns {
				t.Errorf("WarnAtStart(%s) logged %d Warn records, want %d", tt.listener, got, tt.wantWarns)
			}
		})
	}
}

func TestSessionIdleTimeout(t *testing.T) {
	t.Parallel()

	served := Principal{ID: "ada-id", Role: RoleAdmin, Method: "password"}
	tests := []struct {
		name      string
		automatic bool
		later     time.Duration
		want      Principal
		wantErr   error
	}{
		{"only automatic requests", true, 12 * time.Hour, Principal{}, ErrCredentialRequired},
		{"another request", false, 13 * time.Hour, served, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			store := newAdminStore(t)
			session := storage.AuthSession{
				IDHash:      sha256.Sum256([]byte("session-id")),
				PrincipalID: "ada-id",
				Method:      "password",
				CreatedAt:   accountsEpoch,
				LastUsedAt:  accountsEpoch,
				ExpiresAt:   accountsEpoch.Add(7 * 24 * time.Hour),
			}
			if err := store.CreateAuthSession(waittest.Context(t), session, libargon2Hash, [sha256.Size]byte{}); err != nil {
				t.Fatalf("CreateAuthSession(ada) = %v, want nil", err)
			}
			chain := NewChain(store, store, Settings{}, slog.New(slog.DiscardHandler))
			r := requestFor("localhost:7678")
			r.AddCookie(&http.Cookie{Name: "sortie_session_7678", Value: "session-id"})

			chain.now = func() time.Time { return accountsEpoch.Add(11 * time.Hour) }
			first, _, firstErr := chain.Resolve(r, RequireViewer, tt.automatic)
			chain.now = func() time.Time { return accountsEpoch.Add(tt.later) }
			got, _, err := chain.Resolve(r, RequireViewer, tt.automatic)

			if first != served || firstErr != nil {
				t.Errorf("Resolve(automatic %t) at 11h = %+v, %v, want %+v, nil", tt.automatic, first, firstErr, served)
			}
			if got != tt.want || !errors.Is(err, tt.wantErr) {
				t.Errorf("Resolve(automatic %t) at %v = %+v, %v, want %+v, %v", tt.automatic, tt.later, got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestSessionUnreadWithoutCookie(t *testing.T) {
	t.Parallel()

	states := &countingStates{}
	chain := NewChain(states, states, Settings{}, slog.New(slog.DiscardHandler))

	_, _, err := chain.Resolve(requestFor("localhost:7678"), AllowAnyone, false)

	if err != nil || states.reads != 0 {
		t.Errorf("Resolve(no cookie, AllowAnyone) = %v with %d store reads, want nil with 0", err, states.reads)
	}
}

func TestChainOpennessExposure(t *testing.T) {
	t.Parallel()

	off := storage.AuthState{Mode: storage.AuthModeOff}
	legacy := storage.AuthState{Mode: storage.AuthModeOff, LegacyTrust: true}
	turnedOn := storage.AuthState{Mode: storage.AuthModeOn, LegacyTrust: true}

	tests := []struct {
		name       string
		state      storage.AuthState
		settings   Settings
		listener   string
		servedHost string
		laterState storage.AuthState
		wantDue    bool
		wantHosts  []string
	}{
		{name: "listener beyond loopback", state: off, settings: Settings{TrustNetwork: true}, listener: "0.0.0.0", laterState: off, wantDue: true},
		{name: "configured name", state: legacy, settings: Settings{Hosts: []string{"sortie.example.com"}}, listener: "127.0.0.1", laterState: legacy, wantDue: true},
		{name: "unlisted name served on loopback", state: legacy, listener: "127.0.0.1", servedHost: "sortie.internal", laterState: legacy, wantDue: true, wantHosts: []string{"sortie.internal"}},
		{name: "mode on after a name was served", state: legacy, listener: "0.0.0.0", servedHost: "sortie.internal", laterState: turnedOn},
		{name: "loopback without evidence", state: legacy, listener: "127.0.0.1", laterState: legacy},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			states := &stubStates{state: tt.state}
			chain := NewChain(states, states, tt.settings, slog.New(slog.DiscardHandler))
			if err := chain.WarnAtStart(t.Context(), &net.TCPAddr{IP: net.ParseIP(tt.listener), Port: 7678}); err != nil {
				t.Fatalf("WarnAtStart(%s) = %v, want nil", tt.listener, err)
			}
			if tt.servedHost != "" {
				if _, _, err := chain.Resolve(requestFor(tt.servedHost), RequireViewer, false); err != nil {
					t.Fatalf("Resolve(Host %q) = %v, want nil", tt.servedHost, err)
				}
			}
			states.state = tt.laterState

			got, err := chain.Openness(requestFor("localhost:7678"), true)
			if err != nil {
				t.Fatalf("Openness() = %v, want nil", err)
			}

			if (got.Exposure != nil) != tt.wantDue {
				t.Fatalf("Openness(listener %s).Exposure = %+v, want due %t", tt.listener, got.Exposure, tt.wantDue)
			}
			if got.Exposure != nil && !slices.Equal(got.Exposure.ServedHosts, tt.wantHosts) {
				t.Errorf("Openness(listener %s).Exposure.ServedHosts = %q, want %q", tt.listener, got.Exposure.ServedHosts, tt.wantHosts)
			}
		})
	}
}

func TestChainOpennessServedHosts(t *testing.T) {
	t.Parallel()

	states := &stubStates{state: storage.AuthState{Mode: storage.AuthModeOn, LegacyTrust: true}}
	chain := NewChain(states, states, Settings{MetricsAnonymous: true}, slog.New(slog.DiscardHandler))
	resolve := func(host string, wantErr error) {
		t.Helper()
		if _, _, err := chain.Resolve(requestFor(host), AllowAnyoneWhileOff, false); !errors.Is(err, wantErr) {
			t.Fatalf("Resolve(Host %q) = %v, want %v", host, err, wantErr)
		}
	}
	resolve("refused.example", ErrHostNotAllowed)
	resolve("later.example", ErrHostNotAllowed)
	states.state.Mode = storage.AuthModeOff
	// Descending, so that an unsorted answer is unlikely to come out ascending.
	for _, host := range []string{"zulu.example", "later.example", "delta.example", "alpha.example", "unparseable.example:x"} {
		resolve(host, nil)
	}

	got, err := chain.Openness(requestFor("localhost:7678"), true)
	if err != nil {
		t.Fatalf("Openness() = %v, want nil", err)
	}

	want := []string{"alpha.example", "delta.example", "later.example", "zulu.example"}
	if got.Exposure == nil || !slices.Equal(got.Exposure.ServedHosts, want) {
		t.Errorf("Openness().Exposure = %+v, want ServedHosts %q", got.Exposure, want)
	}
}

func TestChainOpennessRemedy(t *testing.T) {
	t.Parallel()

	tests := []struct {
		mode      string
		byCommand bool
		hasAdmin  bool
		legacy    bool
		want      Remedy
		wantDue   bool
	}{
		{mode: storage.AuthModeOff, byCommand: true, want: RemedySetupLink},
		{mode: storage.AuthModeOff, byCommand: true, legacy: true, want: RemedySetupLink, wantDue: true},
		{mode: storage.AuthModeOff, byCommand: true, hasAdmin: true, want: RemedyAuthOn},
		{mode: storage.AuthModeOff, byCommand: true, hasAdmin: true, legacy: true, want: RemedyAuthOn, wantDue: true},
		{mode: storage.AuthModeOff, want: RemedySetupFile},
		{mode: storage.AuthModeOff, legacy: true, want: RemedyStoppedSetupLink, wantDue: true},
		{mode: storage.AuthModeOff, hasAdmin: true, want: RemedyStoppedAuthOn},
		{mode: storage.AuthModeOff, hasAdmin: true, legacy: true, want: RemedyStoppedAuthOn, wantDue: true},
		{mode: storage.AuthModeOn, byCommand: true, hasAdmin: true, legacy: true},
		{mode: storage.AuthModeOn, hasAdmin: true},
	}

	for _, tt := range tests {
		name := fmt.Sprintf("mode %s command %t administrator %t legacy %t", tt.mode, tt.byCommand, tt.hasAdmin, tt.legacy)
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			states := stubStates{state: storage.AuthState{Mode: tt.mode, HasAdministrator: tt.hasAdmin, LegacyTrust: tt.legacy}}
			chain := NewChain(states, states, Settings{}, slog.New(slog.DiscardHandler))
			if err := chain.WarnAtStart(t.Context(), &net.TCPAddr{IP: net.IPv4zero, Port: 7678}); err != nil {
				t.Fatalf("WarnAtStart(0.0.0.0) = %v, want nil", err)
			}

			got, err := chain.Openness(requestFor("localhost:7678"), tt.byCommand)
			if err != nil {
				t.Fatalf("Openness(byCommand %t) = %v, want nil", tt.byCommand, err)
			}

			if got.Remedy != tt.want || (got.Exposure != nil) != tt.wantDue {
				t.Errorf("Openness(byCommand %t) = remedy %q, exposure %+v, want remedy %q, due %t", tt.byCommand, got.Remedy, got.Exposure, tt.want, tt.wantDue)
			}
		})
	}
}

func TestChainResolveStaleCookie(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		state    storage.AuthState
		settings Settings
		wantErr  error
	}{
		{"store that needs setup", storage.AuthState{Mode: storage.AuthModeOff}, Settings{}, ErrSetupIncomplete},
		{"administrator with mode off", storage.AuthState{Mode: storage.AuthModeOff, HasAdministrator: true}, Settings{}, ErrCredentialRequired},
		{"legacy marker", storage.AuthState{Mode: storage.AuthModeOff, LegacyTrust: true}, Settings{}, ErrCredentialRequired},
		{"trust_network", storage.AuthState{Mode: storage.AuthModeOff}, Settings{TrustNetwork: true}, ErrCredentialRequired},
		{"mode on", storage.AuthState{Mode: storage.AuthModeOn, HasAdministrator: true}, Settings{}, ErrCredentialRequired},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			states := stubStates{state: tt.state}
			chain := NewChain(states, states, tt.settings, slog.New(slog.DiscardHandler))
			r := requestFor("localhost:7678")
			r.AddCookie(&http.Cookie{Name: "sortie_session_7678", Value: "session-id"})

			got, staleCookie, err := chain.Resolve(r, RequireViewer, false)

			if got != (Principal{}) || !staleCookie || !errors.Is(err, tt.wantErr) {
				t.Errorf("Resolve(stale cookie) = %+v, stale %t, %v, want no principal, stale true, %v", got, staleCookie, err, tt.wantErr)
			}
		})
	}
}
