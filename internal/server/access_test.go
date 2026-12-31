package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/sortie-ai/sortie/internal/auth"
	"github.com/sortie-ai/sortie/internal/orchestrator"
	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/waittest"
)

const (
	loopbackPeer = "127.0.0.1:50000"
	remotePeer   = "192.0.2.1:50000"
	loopbackHost = "127.0.0.1"
	foreignHost  = "sortie.example.com"
	unknownRoute = "GET /no/such/path"
)

// Stated here and not read from Server.access, so that a route registered with
// too weak an access fails these tests.
var anyoneRoutes = []string{"GET /{$}", "GET /ui/", "GET /favicon.ico", "GET /livez", "GET /readyz"}

var pathWildcard = regexp.MustCompile(`\{\w+\}`)

func gateServer(states auth.IdentityReader, settings auth.Settings) *Server {
	return New(Params{
		Auth:            auth.NewChain(states, &stubStates{}, settings, slog.New(slog.DiscardHandler)),
		SnapshotFn:      fixedSnapshot(orchestrator.RuntimeSnapshotResult{}),
		RefreshFn:       acceptingRefresh(),
		Logger:          slog.New(slog.DiscardHandler),
		MetricsRegistry: prometheus.NewRegistry(),
	})
}

func freshStates() *stubStates {
	return &stubStates{state: storage.AuthState{Mode: storage.AuthModeOff}}
}

func legacyStates() *stubStates {
	return &stubStates{state: storage.AuthState{Mode: storage.AuthModeOff, LegacyTrust: true}}
}

func gateRoutes(srv *Server) []string {
	return append(slices.Sorted(maps.Keys(srv.access)), unknownRoute)
}

func routeRequest(t *testing.T, srv *Server, route, host, peer string) *http.Request {
	t.Helper()
	method, path, ok := strings.Cut(route, " ")
	if !ok {
		method, path = http.MethodGet, route
		if srv.access[route] >= auth.RequireOperator {
			method = http.MethodPost
		}
	}
	path = pathWildcard.ReplaceAllString(strings.TrimSuffix(path, "{$}"), "x")
	r := httptest.NewRequestWithContext(t.Context(), method, path, nil)
	r.Host, r.RemoteAddr = host, peer
	if _, pattern := srv.mux.Handler(r); srv.access[route] != 0 && pattern != route {
		t.Fatalf("request for route %q matches %q", route, pattern)
	}
	return r
}

func serveRequest(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func assertRefused(t *testing.T, h http.Handler, r *http.Request, status int, code string) {
	t.Helper()
	rec := serveRequest(h, r)
	var body errorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != status || body.Error.Code != code {
		t.Errorf("%s %s Host %q from %s = %d %q, want %d %q", r.Method, r.URL.Path, r.Host, r.RemoteAddr, rec.Code, rec.Body, status, code)
	}
	challenge := ""
	if status == http.StatusUnauthorized {
		challenge = `Bearer realm="sortie"`
	}
	if got := rec.Header().Get("WWW-Authenticate"); got != challenge {
		t.Errorf("%s %s WWW-Authenticate = %q, want %q", r.Method, r.URL.Path, got, challenge)
	}
}

func assertGate(t *testing.T, srv *Server, host, peer string, served []string, status int, code string) {
	t.Helper()
	for _, route := range gateRoutes(srv) {
		r := routeRequest(t, srv, route, host, peer)
		if !slices.Contains(served, route) {
			assertRefused(t, srv.Handler(), r, status, code)
		} else if got := serveRequest(srv.Handler(), r).Code; got >= http.StatusBadRequest {
			t.Errorf("%s %s Host %q from %s = %d, want it served", r.Method, r.URL.Path, host, peer, got)
		}
	}
}

func TestGateFreshStoreRefusesEveryRoute(t *testing.T) {
	t.Parallel()

	srv := gateServer(freshStates(), auth.Settings{})

	for _, peer := range []string{loopbackPeer, remotePeer} {
		assertGate(t, srv, loopbackHost, peer, slices.Concat(anyoneRoutes, []string{"GET /metrics"}), http.StatusUnauthorized, "authentication_required")
	}
	body := serveRequest(srv.Handler(), routeRequest(t, srv, "/api/v1/state", loopbackHost, loopbackPeer)).Body.String()
	for _, remedy := range []string{"Complete setup", "sortie admin setup-link", "server.trust_network: true"} {
		if !strings.Contains(body, remedy) {
			t.Errorf("GET /api/v1/state = %q, want the remedy %q", body, remedy)
		}
	}

	administered := gateServer(&stubStates{state: storage.AuthState{Mode: storage.AuthModeOff, HasAdministrator: true}}, auth.Settings{})
	rec := serveRequest(administered.Handler(), routeRequest(t, administered, "/api/v1/state", loopbackHost, loopbackPeer))
	if got := rec.Body.String(); rec.Code != http.StatusUnauthorized || strings.Contains(strings.ToLower(got), "setup") {
		t.Errorf("GET /api/v1/state with an administrator = %d %q, want 401 that does not mention setup", rec.Code, got)
	}

	proxied := gateServer(freshStates(), auth.Settings{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")}})
	for _, route := range gateRoutes(proxied) {
		if slices.Contains(anyoneRoutes, route) || route == "GET /metrics" {
			continue
		}
		r := routeRequest(t, proxied, route, loopbackHost, remotePeer)
		r.Header.Set("X-Forwarded-Proto", "https")
		assertRefused(t, proxied.Handler(), r, http.StatusUnauthorized, "authentication_required")
	}
}

func TestGateOnlyHostListenerServesHost(t *testing.T) {
	t.Parallel()

	srv := gateServer(freshStates(), auth.Settings{})
	srv.handle("/host-only", auth.RequireHost, func(http.ResponseWriter, *http.Request) {})
	var serving sync.WaitGroup
	t.Cleanup(serving.Wait)
	t.Cleanup(func() { _ = srv.httpServer.Close() })

	for _, tt := range []struct {
		name  string
		serve func(net.Listener) error
		want  int
	}{
		{"ServeHost", srv.ServeHost, http.StatusOK},
		{"Serve", srv.Serve, http.StatusUnauthorized},
	} {
		ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("Listen: %v", err)
		}
		serving.Go(func() { _ = tt.serve(ln) })
		r, err := http.NewRequestWithContext(waittest.Context(t), http.MethodGet, "http://"+ln.Addr().String()+"/host-only", nil)
		if err != nil {
			t.Fatalf("NewRequestWithContext: %v", err)
		}
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatalf("GET /host-only over %s: %v", tt.name, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != tt.want {
			t.Errorf("GET /host-only over %s = %d, want %d", tt.name, resp.StatusCode, tt.want)
		}
	}
}

type handshakeLines chan string

func (h handshakeLines) Write(line []byte) (int, error) {
	if strings.Contains(string(line), "http: TLS handshake error") {
		select {
		case h <- string(line):
		default:
		}
	}
	return len(line), nil
}

func TestServeTLSBesideHostListener(t *testing.T) {
	t.Parallel()

	certPEM, keyPEM := newKeyPair(t, 1)
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("X509KeyPair: %v", err)
	}
	states := freshStates()
	states.token = storage.APIToken{ID: "token"}
	states.bindings = []storage.RoleBinding{{ScopeID: storage.RootScopeID, Role: "viewer"}}
	handshakes := make(handshakeLines, 1)
	srv := New(Params{
		Auth:           auth.NewChain(states, states, auth.Settings{}, slog.New(slog.DiscardHandler)),
		SnapshotFn:     fixedSnapshot(orchestrator.RuntimeSnapshotResult{}),
		RefreshFn:      acceptingRefresh(),
		Logger:         slog.New(slog.NewTextHandler(handshakes, &slog.HandlerOptions{Level: slog.LevelDebug})),
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &pair, nil },
	})
	var serving sync.WaitGroup
	t.Cleanup(serving.Wait)
	t.Cleanup(func() { _ = srv.httpServer.Close() })
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(certPEM)
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: foreignHost}, ForceAttemptHTTP2: true}
	listen := func(serve func(net.Listener) error) string {
		ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("Listen: %v", err)
		}
		serving.Go(func() { _ = serve(ln) })
		return ln.Addr().String()
	}
	get := func(url, host, authorization string) (int, string) {
		r, err := http.NewRequestWithContext(waittest.Context(t), http.MethodGet, url, nil)
		if err != nil {
			t.Fatalf("NewRequestWithContext: %v", err)
		}
		r.Host = host
		r.Header.Set("Authorization", authorization)
		resp, err := (&http.Client{Transport: transport}).Do(r)
		if err != nil {
			t.Fatalf("GET %s: %v", url, err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode, resp.Proto
	}
	if status, _ := get("http://"+listen(srv.ServeHost)+"/api/v1/state", loopbackHost, ""); status != http.StatusOK {
		t.Fatalf("GET /api/v1/state on the host listener = %d, want %d", status, http.StatusOK)
	}
	addr := listen(srv.Serve)

	status, proto := get("https://"+addr+"/api/v1/state", foreignHost, "Bearer sortie_sa_0123456789abcdef0123456789abcdef01234567dce7f282")
	if status != http.StatusOK || proto != "HTTP/2.0" {
		t.Errorf("GET /api/v1/state over TLS = %d %s, want %d HTTP/2.0", status, proto, http.StatusOK)
	}
	if status, _ := get("http://"+addr+"/livez", foreignHost, ""); status != http.StatusBadRequest {
		t.Errorf("GET /livez in plain HTTP on the TLS listener = %d, want %d", status, http.StatusBadRequest)
	}
	if line := waittest.Receive(t, handshakes, "the handshake record"); !strings.Contains(line, "level=DEBUG") {
		t.Errorf("handshake record = %q, want level DEBUG", line)
	}
	transport.CloseIdleConnections()
	if err := srv.Shutdown(waittest.Context(t)); err != nil {
		t.Errorf("Shutdown() = %v, want nil", err)
	}
}

func TestGateLegacyStoreAnswersAsBareMux(t *testing.T) {
	t.Parallel()

	srv := gateServer(legacyStates(), auth.Settings{})
	srv.changes.close()

	for _, route := range append(gateRoutes(srv), "POST /livez", "DELETE /api/v1/state") {
		for _, peer := range []string{loopbackPeer, remotePeer} {
			request := func() *http.Request {
				r := routeRequest(t, srv, route, foreignHost, peer)
				r.Header.Set("X-Forwarded-For", "203.0.113.7")
				r.Header.Set("Authorization", "Basic dXNlcjpwYXNz")
				r.Header.Add("Authorization", "Bearer some-proxy-jwt")
				return r
			}
			got, want := serveRequest(srv.Handler(), request()).Code, serveRequest(srv.mux, request()).Code
			if got != want {
				t.Errorf("%q from %s = %d, want %d as the mux alone answers", route, peer, got, want)
			}
		}
	}
}

func TestGateNetworkCannotReachAdminRoute(t *testing.T) {
	t.Parallel()

	srv := gateServer(legacyStates(), auth.Settings{})
	ran := false
	srv.handle("/admin-only", auth.RequireAdmin, func(http.ResponseWriter, *http.Request) { ran = true })

	assertRefused(t, srv.Handler(), routeRequest(t, srv, "/admin-only", loopbackHost, loopbackPeer), http.StatusForbidden, "insufficient_role")

	if ran {
		t.Error("handler of an admin route ran for the network principal")
	}
}

func TestGateHandsCallerToOperatorActions(t *testing.T) {
	t.Parallel()

	got := map[string]orchestrator.Caller{}
	srv := New(Params{
		Auth:       legacyChain(),
		SnapshotFn: fixedSnapshot(orchestrator.RuntimeSnapshotResult{}),
		RefreshFn:  acceptingRefresh(),
		RetryNowFn: func(_ context.Context, _ string, by orchestrator.Caller) orchestrator.RetryNowResult {
			got["retry"] = by
			return orchestrator.RetryNowResult{}
		},
		CheckNowFn: func(_ context.Context, _, _ string, by orchestrator.Caller) orchestrator.CheckNowResult {
			got["check"] = by
			return orchestrator.CheckNowResult{}
		},
		AcknowledgeFn: func(_ context.Context, _ string, by orchestrator.Caller) orchestrator.AcknowledgeResult {
			got["acknowledge"] = by
			return orchestrator.AcknowledgeResult{}
		},
		Logger: slog.New(slog.DiscardHandler),
	})

	for _, route := range []string{
		"/api/v1/retries/{identifier}/run",
		"/api/v1/reactions/{identifier}/{kind}/check",
		"/api/v1/attention/{id}/acknowledge",
	} {
		serveRequest(srv.Handler(), routeRequest(t, srv, route, loopbackHost, remotePeer))
	}

	network := orchestrator.Caller{PrincipalID: storage.NetworkPrincipalID, AuthMethod: "network_trust"}
	want := map[string]orchestrator.Caller{"retry": network, "check": network, "acknowledge": network}
	if !maps.Equal(got, want) {
		t.Errorf("callers of the operator actions = %+v, want %+v", got, want)
	}
}

func TestGateTrustNetworkRefusesUnlistedHost(t *testing.T) {
	t.Parallel()

	states := freshStates()
	states.token = storage.APIToken{ID: "token"}
	states.bindings = []storage.RoleBinding{{ScopeID: storage.RootScopeID, Role: "viewer"}}
	trusting := gateServer(states, auth.Settings{TrustNetwork: true})
	assertGate(t, trusting, foreignHost, loopbackPeer, anyoneRoutes, http.StatusForbidden, "host_not_allowed")
	withToken := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+foreignHost+"/api/v1/state", nil)
	withToken.RemoteAddr = loopbackPeer
	withToken.Header.Set("Authorization", "Bearer sortie_sa_0123456789abcdef0123456789abcdef01234567dce7f282")
	if got := serveRequest(trusting.Handler(), withToken).Code; got != http.StatusOK {
		t.Errorf("GET /api/v1/state Host %q with an API token = %d, want %d", foreignHost, got, http.StatusOK)
	}

	// Without trust_network the metrics are served by another authenticator,
	// which has to apply the rule too.
	fresh := gateServer(freshStates(), auth.Settings{})
	assertRefused(t, fresh.Handler(), routeRequest(t, fresh, "GET /metrics", foreignHost, loopbackPeer), http.StatusForbidden, "host_not_allowed")
}

func TestGateMetricsAnonymous(t *testing.T) {
	t.Parallel()

	const listed, unlisted = "sortie.example.com", "other.example.com"
	const token = "Bearer sortie_sa_0123456789abcdef0123456789abcdef01234567dce7f282"
	on := storage.AuthState{Mode: storage.AuthModeOn, LegacyTrust: true}
	settings := auth.Settings{Hosts: []string{listed}, PublicURL: "https://" + listed, MetricsAnonymous: true}
	states, logs := &stubStates{}, &identityLog{}
	srv := gateServer(states, settings)
	srv.chain = auth.NewChain(states, states, settings, slog.New(slog.NewTextHandler(logs, nil)))
	request := func(host, authorization string) *http.Request {
		r := routeRequest(t, srv, "GET /metrics", host, remotePeer)
		r.Header.Set("Authorization", authorization)
		return r
	}
	assertServed := func(r *http.Request) {
		t.Helper()
		rec := serveRequest(srv.Handler(), r)
		if rec.Code != http.StatusOK || rec.Header().Get("Set-Cookie") != "" {
			t.Errorf("GET %s Host %q = %d, Set-Cookie %q, want %d without a cookie", r.URL.Path, r.Host, rec.Code, rec.Header().Get("Set-Cookie"), http.StatusOK)
		}
	}

	for _, tt := range []struct {
		host    string
		readErr error
	}{{host: listed}, {host: ""}, {host: listed, readErr: errors.New("disk I/O error")}} {
		states.set(on, tt.readErr)
		r := request(tt.host, token)
		r.AddCookie(&http.Cookie{Name: "__Host-sortie_session_443", Value: "ended"})
		assertServed(r)
	}
	srv.chain.Close()
	if got := states.calls.Load(); got != 0 {
		t.Errorf("store calls of the opt-out = %d, want 0", got)
	}
	if got := logs.String(); strings.Contains(got, "credential refused over insecure transport") {
		t.Errorf("log of the opt-out = %q, want no refused credential", got)
	}

	states.set(on, nil)
	states.token = storage.APIToken{ID: "token"}
	states.bindings = []storage.RoleBinding{{ScopeID: storage.RootScopeID, Role: "viewer"}}
	assertRefused(t, srv.Handler(), request(unlisted, ""), http.StatusForbidden, "host_not_allowed")
	overTLS := request(unlisted, token)
	overTLS.TLS = &tls.ConnectionState{}
	assertServed(overTLS)
	assertRefused(t, srv.Handler(), request(unlisted, token), http.StatusForbidden, "insecure_transport")
	assertServed(routeRequest(t, srv, "GET /livez", unlisted, remotePeer))

	states.set(storage.AuthState{Mode: storage.AuthModeOff, LegacyTrust: true}, nil)
	assertServed(request(unlisted, ""))

	settings.MetricsAnonymous = false
	keyless := gateServer(&stubStates{state: on}, settings)
	assertRefused(t, keyless.Handler(), routeRequest(t, keyless, "GET /metrics", listed, remotePeer), http.StatusUnauthorized, "authentication_required")
}

func TestHandlePanicsOnZeroAccess(t *testing.T) {
	t.Parallel()

	srv := gateServer(freshStates(), auth.Settings{})
	defer func() {
		if recover() == nil {
			t.Error("handle(\"/stateless\", 0) returned, want a panic")
		}
	}()

	srv.handle("/stateless", 0, handleRoot)
}

func TestGateStateChanges(t *testing.T) {
	t.Parallel()

	states := legacyStates()
	srv := gateServer(states, auth.Settings{})
	for _, route := range []string{"/api/v1/state", "GET /metrics"} {
		if got := serveRequest(srv.Handler(), routeRequest(t, srv, route, loopbackHost, loopbackPeer)).Code; got != http.StatusOK {
			t.Fatalf("%q in mode off = %d, want %d", route, got, http.StatusOK)
		}
	}

	states.set(storage.AuthState{Mode: storage.AuthModeOn, LegacyTrust: true}, nil)
	assertGate(t, srv, loopbackHost, loopbackPeer, anyoneRoutes, http.StatusUnauthorized, "authentication_required")

	states.set(storage.AuthState{}, errors.New("disk I/O error"))
	assertGate(t, srv, loopbackHost, loopbackPeer, anyoneRoutes, http.StatusServiceUnavailable, "authentication_unavailable")
	reads := states.readCount()
	for _, route := range anyoneRoutes {
		serveRequest(srv.Handler(), routeRequest(t, srv, route, loopbackHost, loopbackPeer))
	}
	if got := states.readCount() - reads; got != 0 {
		t.Errorf("state reads for %q = %d, want 0", anyoneRoutes, got)
	}

	untouched := freshStates()
	fresh := gateServer(untouched, auth.Settings{})
	for _, route := range gateRoutes(fresh) {
		r := routeRequest(t, fresh, route, loopbackHost, remotePeer)
		r.Method = http.MethodPost
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		assertRefused(t, fresh.Handler(), r, http.StatusForbidden, "cross_origin_request_rejected")
	}
	if got := untouched.readCount(); got != 0 {
		t.Errorf("state reads for cross-origin requests = %d, want 0", got)
	}
}

func accessTrustNetwork(parts *identityParts) {
	parts.settings.TrustNetwork = true
}

func TestAccessSetupMemberOfUnauthorized(t *testing.T) {
	t.Parallel()

	fresh := storage.AuthState{Mode: storage.AuthModeOff}
	on := storage.AuthState{Mode: storage.AuthModeOn, HasAdministrator: true}
	administered := storage.AuthState{Mode: storage.AuthModeOff, HasAdministrator: true}
	legacy := storage.AuthState{Mode: storage.AuthModeOff, LegacyTrust: true}
	const unknownToken = "sortie_sa_0123456789abcdef0123456789abcdef01234567dce7f282"

	tests := []struct {
		name        string
		state       storage.AuthState
		hostSocket  bool
		staleCookie bool
		token       string
		wantSetup   string
	}{
		{name: "setup needed with a host socket", state: fresh, hostSocket: true, wantSetup: "command"},
		{name: "setup needed with a host socket and a stale cookie", state: fresh, hostSocket: true, staleCookie: true, wantSetup: "command"},
		{name: "setup needed without a host socket", state: fresh, wantSetup: "file"},
		{name: "setup needed without a host socket and a stale cookie", state: fresh, staleCookie: true, wantSetup: "file"},
		{name: "mode on", state: on, hostSocket: true},
		{name: "mode on with a stale cookie", state: on, hostSocket: true, staleCookie: true},
		{name: "mode off with an administrator", state: administered, hostSocket: true},
		{name: "mode off with an administrator and a stale cookie", state: administered, hostSocket: true, staleCookie: true},
		{name: "legacy marker and a stale cookie", state: legacy, hostSocket: true, staleCookie: true},
		{name: "token that is not valid on a store that needs setup", state: fresh, hostSocket: true, token: unknownToken},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := gateServer(&stubStates{state: tt.state}, auth.Settings{})
			srv.accounts = auth.NewAccounts(srv.chain, nil, nil, auth.AccountSettings{HostSocket: tt.hostSocket})
			wantMembers := []string{"code", "message"}
			if tt.wantSetup != "" {
				wantMembers = append(wantMembers, "setup")
				assertRefused(t, srv.Handler(), routeRequest(t, srv, "GET /metrics", foreignHost, loopbackPeer), http.StatusForbidden, "host_not_allowed")
			}
			var cookies []*http.Cookie
			if tt.staleCookie {
				cookies = append(cookies, &http.Cookie{Name: identityCookieKey, Value: "gone"})
			}
			r := identityRequest(t, "GET /api/v1/state", "", cookies...)
			if tt.token != "" {
				r.Header.Set("Authorization", "Bearer "+tt.token)
			}

			rec := serveRequest(srv.Handler(), r)

			var body map[string]map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("GET /api/v1/state = %q, decode: %v", rec.Body, err)
			}
			if got := body["error"]["code"]; rec.Code != http.StatusUnauthorized || got != "authentication_required" {
				t.Errorf("GET /api/v1/state = %d %q, want %d authentication_required", rec.Code, rec.Body, http.StatusUnauthorized)
			}
			if got := slices.Sorted(maps.Keys(body["error"])); len(body) != 1 || !slices.Equal(got, wantMembers) {
				t.Errorf("GET /api/v1/state = %q, want only an error with the members %q", rec.Body, wantMembers)
			}
			if got, _ := body["error"]["setup"].(string); got != tt.wantSetup {
				t.Errorf("GET /api/v1/state setup = %q, want %q", got, tt.wantSetup)
			}
			if tt.staleCookie {
				identityAssertCookie(t, identityCookie(t, rec), identityCookieKey, false, true)
			}
		})
	}
}

func TestAccessCallerOnState(t *testing.T) {
	t.Parallel()

	const unbound = "nemo.unbound"
	f := identitySeeded(t, slog.New(slog.DiscardHandler))
	admin := f.session(t, "admin", identityAdminID, "password", time.Now())
	f.user(t, "olga")
	viewer := f.session(t, "viewer", "id-olga", "password", time.Now())
	identityMust(t, f.store.CreatePrincipal(t.Context(), storage.Principal{ID: "id-unbound", Kind: storage.PrincipalUser, Name: unbound}, "", nil, time.Now(), storage.Attribution{Actor: identityAdminID}))
	withoutRole := f.session(t, "unbound", "id-unbound", "password", time.Now())
	rec := f.call(t, "POST /api/v1/service-accounts", identityBody("name", "ci-bot", "role", "admin"), http.StatusCreated, "", admin)
	var account serviceAccountResponse
	identityMust(t, json.Unmarshal(rec.Body.Bytes(), &account))
	rec = f.call(t, "POST "+identityTokens(account.ID), identityBody("name", "ci", "role", "operator"), http.StatusCreated, "", admin)
	var capped issuedAPITokenResponse
	identityMust(t, json.Unmarshal(rec.Body.Bytes(), &capped))
	trusting := identityNewStore(t, slog.New(slog.DiscardHandler), accessTrustNetwork)

	tests := []struct {
		name    string
		handler http.Handler
		request *http.Request
		want    map[string]any
	}{
		{"administrator", f.handler, identityRequest(t, "GET /api/v1/state", "", admin), map[string]any{"user_name": identityAdminName, "role": "admin"}},
		{"viewer", f.handler, identityRequest(t, "GET /api/v1/state", "", viewer), map[string]any{"user_name": "olga", "role": "viewer"}},
		{"capped service account token", f.handler, identityBearerRequest(t, "GET /api/v1/state", capped.Token), map[string]any{"user_name": nil, "role": "operator"}},
		{"network", trusting.handler, identityRequest(t, "GET /api/v1/state", ""), map[string]any{"user_name": nil, "role": "operator"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rec := serveRequest(tt.handler, tt.request)

			var body struct {
				Caller map[string]any `json:"caller"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
				t.Fatalf("GET /api/v1/state = %d %q (decode: %v), want %d", rec.Code, rec.Body, err, http.StatusOK)
			}
			if !maps.Equal(body.Caller, tt.want) {
				t.Errorf("GET /api/v1/state caller = %v, want %v", body.Caller, tt.want)
			}
		})
	}

	t.Run("user without a role binding", func(t *testing.T) {
		t.Parallel()

		rec := f.call(t, "GET /api/v1/state", "", http.StatusForbidden, "insufficient_role", withoutRole)

		if got := rec.Body.String(); strings.Contains(got, unbound) {
			t.Errorf("GET /api/v1/state without a role = %q, want no %q", got, unbound)
		}
	})
}

func TestAccessStateServedToNetworkWhileStoreReadsFail(t *testing.T) {
	t.Parallel()

	f := identitySeeded(t, slog.New(slog.DiscardHandler), accessTrustNetwork)
	identityMust(t, f.store.SetAuthMode(t.Context(), storage.AuthModeOff, time.Now(), storage.Attribution{Actor: identityAdminID}))
	identityMust(t, f.chain.KeepStartState(t.Context()))
	identityMust(t, f.reads.Close())
	if _, err := f.reads.GetAuthState(t.Context()); err == nil {
		t.Fatal("GetAuthState on the closed store = nil error, want a failed read")
	}
	if _, _, err := f.reads.GetPrincipal(t.Context(), identityAdminID); err == nil {
		t.Fatal("GetPrincipal on the closed store = nil error, want a failed read")
	}

	rec := f.call(t, "GET /api/v1/state", "", http.StatusOK, "")

	var body stateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("GET /api/v1/state = %q, decode: %v", rec.Body, err)
	}
	if got := body.SignInRemedy; got == nil || *got != "stopped_auth_on" {
		t.Errorf("GET /api/v1/state = %q, want sign_in_remedy %q", rec.Body, "stopped_auth_on")
	}
}
