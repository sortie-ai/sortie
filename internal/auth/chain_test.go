package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sortie-ai/sortie/internal/storage"
)

type stubStates struct {
	state storage.AuthState
	err   error
}

func (s stubStates) GetAuthState(context.Context) (storage.AuthState, error) {
	return s.state, s.err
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
		credential = outcome{err: ErrCredentialRequired}
	)
	off := storage.AuthState{Mode: storage.AuthModeOff}
	legacy := storage.AuthState{Mode: storage.AuthModeOff, LegacyTrust: true}
	turnedOn := storage.AuthState{Mode: storage.AuthModeOn, LegacyTrust: true}

	configs := []struct {
		name     string
		state    storage.AuthState
		settings Settings
		whileOff byHost
		required byHost
	}{
		{"fresh store", off, Settings{}, byHost{scraper, badHost}, byHost{setup, setup}},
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
					chain := NewChain(stubStates{state: cfg.state}, settings, slog.New(slog.DiscardHandler))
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

					got, err := chain.Resolve(r, access)

					if got != want.principal || !errors.Is(err, want.err) {
						t.Errorf("Resolve(Host %q, access %d) = %+v, %v, want %+v, %v", h.host, access, got, err, want.principal, want.err)
					}
				})
			}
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

			chain := NewChain(stubStates{state: storage.AuthState{Mode: storage.AuthModeOff}}, Settings{}, slog.New(slog.DiscardHandler))
			standIn := func(*http.Request, Access, storage.AuthState) (Principal, bool, error) {
				return tt.answer, true, tt.failure
			}
			chain.authenticators = append([]authenticator{standIn}, chain.authenticators...)

			got, err := chain.Resolve(requestFor(tt.host), tt.access)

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
			chain := NewChain(tt.states, tt.settings, slog.New(slog.NewTextHandler(&logs, nil)))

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
