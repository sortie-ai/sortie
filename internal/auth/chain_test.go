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
	"strings"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/waittest"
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

func requestFor(host string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/api/v1/state", nil)
	r.RemoteAddr = "127.0.0.1:50000"
	r.Host = host
	return r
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

	holder := Principal{ID: "token-holder", Role: RoleAdmin, Method: "token"}

	tests := []struct {
		name    string
		access  Access
		host    string
		answer  Principal
		failure error
	}{
		{"valid credential under an unlisted Host", RequireViewer, "attacker.example", holder, nil},
		{"invalid credential where anonymous would serve", AllowAnyoneWhileOff, "localhost", Principal{}, ErrCredentialRequired},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			states := stubStates{state: storage.AuthState{Mode: storage.AuthModeOff}}
			chain := NewChain(states, states, Settings{}, slog.New(slog.DiscardHandler))
			standIn := func(*http.Request, Access, storage.AuthState, bool) (Principal, bool, error) {
				return tt.answer, true, tt.failure
			}
			chain.authenticators = append([]authenticator{standIn}, chain.authenticators...)

			got, _, err := chain.Resolve(requestFor(tt.host), tt.access, false)

			if got != tt.answer || !errors.Is(err, tt.failure) {
				t.Errorf("Resolve(Host %q, access %d) = %+v, %v, want %+v, %v", tt.host, tt.access, got, err, tt.answer, tt.failure)
			}
		})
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
