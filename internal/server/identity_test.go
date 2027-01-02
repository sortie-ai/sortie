package server

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/sortie-ai/sortie/internal/auth"
	"github.com/sortie-ai/sortie/internal/orchestrator"
	"github.com/sortie-ai/sortie/internal/redact"
	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/storage/sqlite"
)

const (
	identityAdminID   = "id-admin"
	identityAdminName = "ada.lovelace"
	identityHost      = "localhost:8080"
	identityCookieKey = "sortie_session_8080"
	identityPassword  = "correct horse battery staple"
	identityHash      = "$argon2id$v=19$m=19456,t=2,p=1$c2l4dGVlbiBieXRlIHNsdA$k81ovk8fkH1PorA/36zCkEKia28tQyMQYijfaS5RQy4"
)

var identityHostRoutes = []string{
	"POST /host/setup-link", "POST /host/authentication/on", "POST /host/authentication/off",
	"GET /host/users/x/tokens", "POST /host/users/x/tokens", "POST /host/users/x/tokens/y/revoke",
}

const identityPersonalTokens = "/api/v1/auth/tokens"

var identityUserRoutes = []string{
	"GET /api/v1/users", "POST /api/v1/users", "POST /api/v1/users/x/role",
	"POST /api/v1/users/x/invite", "POST /api/v1/users/x/reset", "POST /api/v1/users/x/disable",
	"GET /api/v1/service-accounts", "POST /api/v1/service-accounts", "POST /api/v1/service-accounts/x/role",
	"POST /api/v1/service-accounts/x/disable", "GET /api/v1/service-accounts/x/tokens",
	"POST /api/v1/service-accounts/x/tokens", "POST /api/v1/service-accounts/x/tokens/y/revoke",
}

type identityFixture struct {
	path    string
	store   *sqlite.Store
	server  *Server
	handler http.Handler
	reads   *sqlite.Store
	chain   *auth.Chain
}

type identityParts struct {
	reads    auth.AccountStore
	writes   auth.AccountStore
	settings auth.Settings
}

func identityNewStore(t *testing.T, logger *slog.Logger, adjust ...func(*identityParts)) identityFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sortie.db")
	store, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(t.Context()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	reads, err := sqlite.OpenReadOnly(t.Context(), path)
	if err != nil {
		t.Fatalf("sqlite.OpenReadOnly: %v", err)
	}
	t.Cleanup(func() { _ = reads.Close() })
	parts := identityParts{reads: reads, writes: store}
	for _, change := range adjust {
		change(&parts)
	}
	chain := auth.NewChain(parts.reads, parts.writes, parts.settings, logger)
	t.Cleanup(chain.Close)
	srv := New(Params{
		Auth:            chain,
		Accounts:        auth.NewAccounts(chain, parts.reads, parts.writes, auth.AccountSettings{}),
		SnapshotFn:      fixedSnapshot(orchestrator.RuntimeSnapshotResult{}),
		RefreshFn:       acceptingRefresh(),
		Logger:          logger,
		MetricsRegistry: prometheus.NewRegistry(),
	})
	return identityFixture{path: path, store: store, server: srv, handler: srv.Handler(), reads: reads, chain: chain}
}

func identitySeeded(t *testing.T, logger *slog.Logger, adjust ...func(*identityParts)) identityFixture {
	t.Helper()
	f := identityNewStore(t, logger, adjust...)
	f.token(t, storage.PurposeSetup, "setup", "", time.Time{})
	admin := storage.Principal{ID: identityAdminID, Name: identityAdminName}
	identityMust(t, f.store.ExchangeSetupToken(t.Context(), sha256.Sum256([]byte("setup")), admin, identityHash, time.Now()))
	return f
}

func identityMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("test setup or read-back: %v", err)
	}
}

func (f identityFixture) token(t *testing.T, purpose, value, owner string, expiresAt time.Time) {
	t.Helper()
	by := storage.Attribution{}
	if owner != "" {
		by.Actor = identityAdminID
	}
	stored := storage.SingleUseToken{Hash: sha256.Sum256([]byte(value)), Purpose: purpose, PrincipalID: owner, ExpiresAt: expiresAt}
	identityMust(t, f.store.ReplaceSingleUseToken(t.Context(), stored, time.Now(), by))
}

func (f identityFixture) user(t *testing.T, name string) {
	t.Helper()
	p := storage.Principal{ID: "id-" + name, Kind: storage.PrincipalUser, Name: name}
	identityMust(t, f.store.CreatePrincipal(t.Context(), p, storage.RoleViewer, nil, time.Now(), storage.Attribution{Actor: identityAdminID}))
}

func (f identityFixture) password(t *testing.T, name string) {
	t.Helper()
	f.token(t, storage.PurposeInvite, "seed-"+name, "id-"+name, time.Now().Add(time.Hour))
	_, err := f.store.ExchangeInvite(t.Context(), sha256.Sum256([]byte("seed-"+name)), identityHash, time.Now())
	identityMust(t, err)
}

func (f identityFixture) session(t *testing.T, sessionID, userID, method string, lastUsed time.Time) *http.Cookie {
	t.Helper()
	s := storage.AuthSession{IDHash: sha256.Sum256([]byte(sessionID)), PrincipalID: userID, Method: method,
		CreatedAt: lastUsed, LastUsedAt: lastUsed, ExpiresAt: time.Now().Add(24 * time.Hour)}
	identityMust(t, f.store.CreateAuthSession(t.Context(), s, "", [sha256.Size]byte{}))
	return &http.Cookie{Name: identityCookieKey, Value: sessionID}
}

func identityRequest(t *testing.T, route, body string, cookies ...*http.Cookie) *http.Request {
	t.Helper()
	method, path, _ := strings.Cut(route, " ")
	r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	r.Host, r.RemoteAddr = identityHost, loopbackPeer
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	if len(cookies) > 0 {
		r.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	return r
}

func identityBody(members ...string) string {
	pairs := make([]string, 0, len(members)/2)
	for i := 0; i < len(members); i += 2 {
		pairs = append(pairs, strconv.Quote(members[i])+":"+strconv.Quote(members[i+1]))
	}
	return "{" + strings.Join(pairs, ",") + "}"
}

func (f identityFixture) expect(t *testing.T, r *http.Request, status int, code string) *httptest.ResponseRecorder {
	t.Helper()
	rec := serveRequest(f.handler, r)
	var body errorResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != status || body.Error.Code != code {
		t.Errorf("%s %s Host %q = %d %q, want %d %q", r.Method, r.URL.Path, r.Host, rec.Code, rec.Body, status, code)
	}
	if got := rec.Header().Get("WWW-Authenticate"); status == http.StatusUnauthorized && got != `Bearer realm="sortie"` {
		t.Errorf("%s %s WWW-Authenticate = %q, want the bearer challenge", r.Method, r.URL.Path, got)
	}
	return rec
}

func (f identityFixture) call(t *testing.T, route, body string, status int, code string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	return f.expect(t, identityRequest(t, route, body, cookies...), status, code)
}

func (f identityFixture) exchange(t *testing.T, token, password string, status int, code string) *httptest.ResponseRecorder {
	t.Helper()
	return f.call(t, "POST /api/v1/auth/exchange", identityBody("token", token, "password", password), status, code)
}

func (f identityFixture) refuseHostRoutes(t *testing.T, status int, code string, cookies ...*http.Cookie) {
	t.Helper()
	for _, route := range identityHostRoutes {
		r := identityRequest(t, route, "", cookies...)
		r.RemoteAddr = remotePeer
		r.Header.Set("X-Forwarded-For", "127.0.0.1")
		r.Header.Set("X-Forwarded-Host", "localhost")
		r.Header.Set("Forwarded", "for=127.0.0.1;host=localhost")
		f.expect(t, r, status, code)
	}
}

func identityCookie(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("Set-Cookie = %q, want one cookie", rec.Header().Values("Set-Cookie"))
	}
	return cookies[0]
}

func identityAssertCookie(t *testing.T, c *http.Cookie, name string, secure, cleared bool) {
	t.Helper()
	deletedByBrowser := c.MaxAge < 0
	if c.Name != name || c.Secure != secure || c.Path != "/" || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode ||
		c.Domain != "" || c.RawExpires != "" || (c.Value == "") != cleared || deletedByBrowser != cleared || c.MaxAge > 0 {
		t.Errorf("Set-Cookie = %q, want name %q, Secure %t, cleared %t, Path=/, HttpOnly, SameSite=Strict", c.Raw, name, secure, cleared)
	}
}

func (f identityFixture) signIn(t *testing.T, name, password string, cookies ...*http.Cookie) *http.Cookie {
	t.Helper()
	body := identityBody("name", name, "password", password)
	return identityCookie(t, f.call(t, "POST /api/v1/auth/sign-in", body, http.StatusNoContent, "", cookies...))
}

func (f identityFixture) link(t *testing.T, admin *http.Cookie, userID, kind string) string {
	t.Helper()
	rec := f.call(t, "POST /api/v1/users/"+userID+"/"+kind, "", http.StatusCreated, "", admin)
	var body linkResponse
	identityMust(t, json.Unmarshal(rec.Body.Bytes(), &body))
	token, ok := strings.CutPrefix(body.Link, "/ui/"+kind+"#")
	if !ok || token == "" {
		t.Fatalf("link = %q, want /ui/%s#<token>", body.Link, kind)
	}
	return token
}

func (f identityFixture) createUser(t *testing.T, admin *http.Cookie, name string) string {
	t.Helper()
	rec := f.call(t, "POST /api/v1/users", identityBody("name", name, "role", "viewer"), http.StatusCreated, "", admin)
	var created userResponse
	identityMust(t, json.Unmarshal(rec.Body.Bytes(), &created))
	return created.ID
}

func identityBearerRequest(t *testing.T, route, token string) *http.Request {
	t.Helper()
	r := identityRequest(t, route, "")
	r.Header.Set("Authorization", "Bearer "+token)
	return r
}

func (f identityFixture) bearer(t *testing.T, route, token string, status int, code string) {
	t.Helper()
	f.expect(t, identityBearerRequest(t, route, token), status, code)
}

func (f identityFixture) serviceAccount(t *testing.T, admin *http.Cookie, name string) string {
	t.Helper()
	body := identityBody("name", name, "role", "viewer")
	rec := f.call(t, "POST /api/v1/service-accounts", body, http.StatusCreated, "", admin)
	var created serviceAccountResponse
	identityMust(t, json.Unmarshal(rec.Body.Bytes(), &created))
	return created.ID
}

func identityTokens(accountID string) string {
	return "/api/v1/service-accounts/" + accountID + "/tokens"
}

func (f identityFixture) issueToken(t *testing.T, admin *http.Cookie, accountID string) issuedAPITokenResponse {
	t.Helper()
	return f.createToken(t, admin, identityTokens(accountID))
}

func (f identityFixture) createToken(t *testing.T, session *http.Cookie, path string) issuedAPITokenResponse {
	t.Helper()
	rec := f.call(t, "POST "+path, identityBody("name", "ci"), http.StatusCreated, "", session)
	var issued issuedAPITokenResponse
	identityMust(t, json.Unmarshal(rec.Body.Bytes(), &issued))
	return issued
}

func (f identityFixture) sameCreatedAt(t *testing.T, session *http.Cookie, path string, issued issuedAPITokenResponse) {
	t.Helper()
	rec := f.call(t, "GET "+path, "", http.StatusOK, "", session)
	var listed apiTokensResponse
	identityMust(t, json.Unmarshal(rec.Body.Bytes(), &listed))
	i := slices.IndexFunc(listed.Tokens, func(token apiTokenResponse) bool { return token.ID == issued.ID })
	if i < 0 || issued.CreatedAt == nil || listed.Tokens[i].CreatedAt == nil || !issued.CreatedAt.Equal(*listed.Tokens[i].CreatedAt) {
		t.Errorf("GET %s = %s, want token %q with the non-null created_at of the create answer, %v", path, rec.Body, issued.ID, issued.CreatedAt)
	}
}

func TestIdentitySignIn(t *testing.T) {
	t.Parallel()

	f := identitySeeded(t, slog.New(slog.DiscardHandler))

	for _, tt := range []struct {
		origin, host, cookie string
		secure               bool
	}{
		{"", identityHost, identityCookieKey, false},
		{"", "[::1]:7678", "sortie_session_7678", false},
		{"https://sortie.example.com", "sortie.example.com", "__Host-sortie_session_443", true},
	} {
		r := identityRequest(t, "POST "+tt.origin+"/api/v1/auth/sign-in", identityBody("name", identityAdminName, "password", identityPassword))
		r.Host = tt.host
		cookie := identityCookie(t, f.expect(t, r, http.StatusNoContent, ""))
		identityAssertCookie(t, cookie, tt.cookie, tt.secure, false)
		read := identityRequest(t, "GET "+tt.origin+"/api/v1/state", "", cookie)
		read.Host = tt.host
		f.expect(t, read, http.StatusOK, "")
	}

	first := f.signIn(t, identityAdminName, identityPassword)
	second := f.signIn(t, identityAdminName, identityPassword, first)
	if first.Value == second.Value {
		t.Errorf("second sign-in kept the session identifier %q", second.Value)
	}
	f.call(t, "GET /api/v1/state", "", http.StatusUnauthorized, "authentication_required", first)
	f.call(t, "GET /api/v1/state", "", http.StatusOK, "", second)

	for _, name := range []string{"dora", "nina", "walt"} {
		f.user(t, name)
	}
	f.password(t, "dora")
	f.password(t, "walt")
	identityMust(t, f.store.DisablePrincipal(t.Context(), "id-dora", time.Now(), storage.Attribution{Actor: identityAdminID}))
	for failures := range 12 {
		_, err := f.store.CountFailedSignIn(t.Context(), "id-walt", failures, time.Now())
		identityMust(t, err)
	}
	var want *httptest.ResponseRecorder
	for _, refused := range [][2]string{
		{"not a name", identityPassword}, {"nobody", identityPassword}, {identityAdminName, "a wrong password entirely"},
		{"dora", identityPassword}, {"nina", identityPassword}, {"walt", identityPassword},
	} {
		body := identityBody("name", refused[0], "password", refused[1])
		got := f.call(t, "POST /api/v1/auth/sign-in", body, http.StatusUnauthorized, "sign_in_refused")
		if want == nil {
			want = got
		}
		if got.Body.String() != want.Body.String() || !maps.EqualFunc(got.Header(), want.Header(), slices.Equal) {
			t.Errorf("sign-in of %q = %v %q, want %v %q", refused[0], got.Header(), got.Body, want.Header(), want.Body)
		}
	}

	session := func(id, method string, idle time.Duration) *http.Cookie {
		return f.session(t, id, identityAdminID, method, time.Now().Add(-idle))
	}
	for _, tt := range []struct {
		name    string
		cookies []*http.Cookie
	}{
		{"unknown", []*http.Cookie{{Name: identityCookieKey, Value: "unknown"}}},
		{"idle", []*http.Cookie{session("idle", "password", 13*time.Hour)}},
		{"doubled", []*http.Cookie{session("live", "password", 0), session("other", "password", 0)}},
		{"another method", []*http.Cookie{session("oidc", "oidc", 0)}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			for _, automatic := range []bool{false, true} {
				page := identityRequest(t, "GET /ui/", "", tt.cookies...)
				state := identityRequest(t, "GET /api/v1/state", "", tt.cookies...)
				if automatic {
					page.Header.Set("Sortie-Automatic", "1")
					state.Header.Set("Sortie-Automatic", "1")
				}
				for _, rec := range []*httptest.ResponseRecorder{
					f.expect(t, page, http.StatusOK, ""),
					f.expect(t, state, http.StatusUnauthorized, "authentication_required"),
				} {
					identityAssertCookie(t, identityCookie(t, rec), identityCookieKey, false, true)
				}
			}
		})
	}
}

func TestIdentityBodyRefused(t *testing.T) {
	t.Parallel()

	f := identitySeeded(t, slog.New(slog.DiscardHandler))
	for _, body := range []string{
		`null`,
		`{"name":"ada.lovelace","password":null}`,
		`{"name":"ada.lovelace","password":1}`,
		`{"name":"ada.lovelace","password":"x"} {}`,
		`{"name":"ada.lovelace","password":"x","role":"admin"}`,
	} {
		f.call(t, "POST /api/v1/auth/sign-in", body, http.StatusBadRequest, "invalid_body")
	}
}

func TestIdentityLinks(t *testing.T) {
	t.Parallel()

	f := identitySeeded(t, slog.New(slog.DiscardHandler))
	admin := f.session(t, "admin", identityAdminID, "password", time.Now())

	assertJoined := func(when string, want bool) {
		t.Helper()
		var list usersResponse
		identityMust(t, json.Unmarshal(f.call(t, "GET /api/v1/users", "", http.StatusOK, "", admin).Body.Bytes(), &list))
		if !slices.ContainsFunc(list.Users, func(u userResponse) bool { return u.ID == "id-ivy" && u.Joined == want }) {
			t.Errorf("GET /api/v1/users %s = %+v, want id-ivy with joined %t", when, list.Users, want)
		}
	}

	f.user(t, "ivy")
	assertJoined("after creation", false)
	token := f.link(t, admin, "id-ivy", "invite")
	assertJoined("after a link is issued", false)
	named := identityBody("token", token, "name", "ivy", "password", identityPassword)
	f.call(t, "POST /api/v1/auth/exchange", named, http.StatusBadRequest, "invalid_body")
	f.exchange(t, token, "fourteen chars", http.StatusBadRequest, "invalid_password_length")
	session := identityCookie(t, f.exchange(t, token, identityPassword, http.StatusNoContent, ""))
	assertJoined("once the link set a password", true)
	f.call(t, "GET /api/v1/state", "", http.StatusOK, "", session)
	f.signIn(t, "ivy", identityPassword)
	f.exchange(t, token, identityPassword, http.StatusUnauthorized, "link_not_valid")
	f.token(t, storage.PurposeInvite, "expired", "id-ivy", time.Now().Add(-time.Hour))
	f.exchange(t, "expired", identityPassword, http.StatusUnauthorized, "link_not_valid")
	f.call(t, "POST /api/v1/users/id-ivy/disable", "", http.StatusNoContent, "", admin)
	assertJoined("after disabling", true)

	fresh := identityNewStore(t, slog.New(slog.DiscardHandler))
	fresh.token(t, storage.PurposeSetup, "setup-token", "", time.Time{})
	fresh.user(t, "dora")
	identityMust(t, fresh.store.DisablePrincipal(t.Context(), "id-dora", time.Now(), storage.Attribution{Actor: identityAdminID}))
	setUp := func(name string, status int, code string) *httptest.ResponseRecorder {
		t.Helper()
		body := identityBody("token", "setup-token", "name", name, "password", identityPassword)
		return fresh.call(t, "POST /api/v1/auth/exchange", body, status, code)
	}
	fresh.call(t, "GET /api/v1/state", "", http.StatusUnauthorized, "authentication_required")
	setUp("not a name", http.StatusBadRequest, "invalid_user_name")
	setUp("dora", http.StatusConflict, "user_name_taken")
	owner := identityCookie(t, setUp("grace", http.StatusNoContent, ""))
	fresh.call(t, "GET /api/v1/state", "", http.StatusOK, "", owner)
	fresh.call(t, "GET /api/v1/state", "", http.StatusUnauthorized, "authentication_required")
	setUp("grace", http.StatusUnauthorized, "link_not_valid")
}

func TestIdentityRoles(t *testing.T) {
	t.Parallel()

	f := identitySeeded(t, slog.New(slog.DiscardHandler))
	admin := f.session(t, "admin", identityAdminID, "password", time.Now())

	id := f.createUser(t, admin, "vera")
	vera := identityCookie(t, f.exchange(t, f.link(t, admin, id, "invite"), identityPassword, http.StatusNoContent, ""))
	f.call(t, "GET /api/v1/state", "", http.StatusOK, "", vera)
	f.call(t, "POST /api/v1/refresh", "", http.StatusForbidden, "insufficient_role", vera)
	f.call(t, "POST /api/v1/users/"+id+"/role", identityBody("role", "operator"), http.StatusNoContent, "", admin)
	f.call(t, "POST /api/v1/refresh", "", http.StatusAccepted, "", vera)

	for _, name := range []string{"анна", "host"} {
		got := f.call(t, "POST /api/v1/users", identityBody("name", name, "role", "viewer"), http.StatusBadRequest, "invalid_user_name", admin).Body.String()
		if !strings.Contains(got, "1 to 254 characters") || !strings.Contains(got, "network") {
			t.Errorf("create %q = %q, want the name rule", name, got)
		}
	}
	f.call(t, "POST /api/v1/users", identityBody("name", "VERA", "role", "viewer"), http.StatusConflict, "user_name_taken", admin)

	f.call(t, "POST /api/v1/users/"+id+"/disable", "", http.StatusNoContent, "", admin)
	rec := f.call(t, "GET /api/v1/state", "", http.StatusUnauthorized, "authentication_required", vera)
	identityAssertCookie(t, identityCookie(t, rec), identityCookieKey, false, true)
	var list usersResponse
	identityMust(t, json.Unmarshal(f.call(t, "GET /api/v1/users", "", http.StatusOK, "", admin).Body.Bytes(), &list))
	if !slices.ContainsFunc(list.Users, func(u userResponse) bool {
		return u.ID == id && u.Disabled && u.Role != nil && *u.Role == "operator"
	}) {
		t.Errorf("GET /api/v1/users = %+v, want %q disabled with role operator", list.Users, id)
	}

	self := "POST /api/v1/users/" + identityAdminID
	f.call(t, self+"/role", identityBody("role", "viewer"), http.StatusConflict, "last_administrator", admin)
	f.call(t, self+"/disable", "", http.StatusConflict, "last_administrator", admin)
}

func TestIdentityRouteAccess(t *testing.T) {
	t.Parallel()

	quiet := slog.New(slog.DiscardHandler)
	signedInRoutes := []string{
		"POST /api/v1/auth/sign-out", "GET " + identityPersonalTokens,
		"POST " + identityPersonalTokens, "POST " + identityPersonalTokens + "/x/revoke",
	}
	fresh := identityNewStore(t, quiet)
	for _, route := range append(signedInRoutes, identityUserRoutes...) {
		fresh.call(t, route, "", http.StatusUnauthorized, "authentication_required")
	}
	fresh.call(t, "POST /api/v1/auth/sign-in", identityBody("name", "nobody", "password", identityPassword), http.StatusUnauthorized, "sign_in_refused")
	fresh.exchange(t, "unknown", identityPassword, http.StatusUnauthorized, "link_not_valid")
	fresh.refuseHostRoutes(t, http.StatusUnauthorized, "authentication_required")

	legacy := identityNewStore(t, quiet)
	db, err := sql.Open("sqlite", legacy.path)
	identityMust(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.ExecContext(t.Context(), "UPDATE auth_state SET legacy_trust = 1")
	identityMust(t, err)
	for _, route := range identityUserRoutes {
		legacy.call(t, route, "", http.StatusForbidden, "insufficient_role")
	}
	for _, route := range signedInRoutes {
		legacy.call(t, route, "", http.StatusUnauthorized, "authentication_required")
	}
	legacy.refuseHostRoutes(t, http.StatusForbidden, "insufficient_role")

	f := identitySeeded(t, quiet)
	admin := f.session(t, "admin", identityAdminID, "password", time.Now())
	f.refuseHostRoutes(t, http.StatusForbidden, "insufficient_role", admin)
	f.user(t, "vic")
	viewer := f.session(t, "viewer", "id-vic", "password", time.Now())
	for _, route := range append([]string{"DELETE /api/v1/users"}, identityUserRoutes...) {
		f.call(t, route, "", http.StatusForbidden, "insufficient_role", viewer)
	}
	rec := f.call(t, "DELETE /api/v1/users", "", http.StatusMethodNotAllowed, "method_not_allowed", admin)
	if got := rec.Header().Get("Allow"); got != "GET, POST" {
		t.Errorf("DELETE /api/v1/users Allow = %q, want %q", got, "GET, POST")
	}
	token := f.issueToken(t, admin, f.serviceAccount(t, admin, "ci")).Token
	inQuery := "GET /api/v1/state?" + identityCookieKey + "=" + admin.Value + "&access_token=" + token
	f.call(t, inQuery, "", http.StatusUnauthorized, "authentication_required")
	f.bearer(t, "GET /api/v1/state", token, http.StatusOK, "")
}

func TestIdentityViewerToken(t *testing.T) {
	t.Parallel()

	f := identitySeeded(t, slog.New(slog.DiscardHandler))
	admin := f.session(t, "admin", identityAdminID, "password", time.Now())
	token := f.issueToken(t, admin, f.serviceAccount(t, admin, "reader")).Token
	// The event stream returns only once the feed is closed.
	f.server.changes.close()
	f.bearer(t, "GET /metrics", token, http.StatusOK, "")

	open := []string{"/api/v1/auth/sign-in", "/api/v1/auth/exchange", "/api/v1/auth/sign-out"}
	for _, row := range apiRoutes {
		path := pathWildcard.ReplaceAllString(row.pattern[strings.Index(row.pattern, "/"):], "x")
		if slices.Contains(open, path) {
			continue
		}
		route := row.method + " " + path
		switch {
		case strings.HasPrefix(path, identityPersonalTokens):
			f.bearer(t, route, token, http.StatusForbidden, "session_required")
		case row.method != http.MethodGet,
			strings.HasPrefix(path, "/api/v1/users"), strings.HasPrefix(path, "/api/v1/service-accounts"):
			f.bearer(t, route, token, http.StatusForbidden, "insufficient_role")
		case path == "/api/v1/state":
			f.bearer(t, route, token, http.StatusOK, "")
		default:
			got := serveRequest(f.handler, identityBearerRequest(t, route, token)).Code
			if got == http.StatusUnauthorized || got == http.StatusForbidden {
				t.Errorf("%s with a viewer token = %d, want neither 401 nor 403", route, got)
			}
		}
	}
}

func TestIdentityPersonalToken(t *testing.T) {
	t.Parallel()

	f := identitySeeded(t, slog.New(slog.DiscardHandler))
	admin := f.session(t, "admin", identityAdminID, "password", time.Now())
	f.user(t, "vic")
	f.password(t, "vic")
	vic := f.session(t, "vic", "id-vic", "password", time.Now())
	issued := f.createToken(t, vic, identityPersonalTokens)
	setRole := func(role string) {
		t.Helper()
		f.call(t, "POST /api/v1/users/id-vic/role", identityBody("role", role), http.StatusNoContent, "", admin)
	}

	f.bearer(t, "GET /api/v1/state", issued.Token, http.StatusOK, "")
	f.bearer(t, "POST /api/v1/refresh", issued.Token, http.StatusForbidden, "insufficient_role")
	setRole("operator")
	f.bearer(t, "POST /api/v1/refresh", issued.Token, http.StatusAccepted, "")
	setRole("viewer")
	f.bearer(t, "POST /api/v1/refresh", issued.Token, http.StatusForbidden, "insufficient_role")

	own := f.call(t, "GET "+identityPersonalTokens, "", http.StatusOK, "", vic).Body.String()
	others := f.call(t, "GET "+identityPersonalTokens, "", http.StatusOK, "", admin).Body.String()
	if !strings.Contains(own, issued.ID) || strings.Contains(others, issued.ID) {
		t.Errorf("GET %s = %q for the owner and %q for another user, want %q in the first alone", identityPersonalTokens, own, others, issued.ID)
	}
	revokeAsAdmin := func(id string) string {
		t.Helper()
		route := "POST " + identityPersonalTokens + "/" + id + "/revoke"
		return f.call(t, route, "", http.StatusNotFound, "token_not_found", admin).Body.String()
	}
	if got, want := revokeAsAdmin(issued.ID), revokeAsAdmin("unknown"); got != want {
		t.Errorf("revoke of another user's token = %q, want the answer for an unknown one %q", got, want)
	}
	f.bearer(t, "GET /api/v1/state", issued.Token, http.StatusOK, "")
	f.sameCreatedAt(t, vic, identityPersonalTokens, issued)

	reset := f.link(t, admin, "id-vic", "reset")
	vic = identityCookie(t, f.exchange(t, reset, identityPassword, http.StatusNoContent, ""))
	f.bearer(t, "GET /api/v1/state", issued.Token, http.StatusUnauthorized, "authentication_required")
	later := f.createToken(t, vic, identityPersonalTokens)
	f.bearer(t, "GET /api/v1/state", later.Token, http.StatusOK, "")
	f.call(t, "POST /api/v1/users/id-vic/disable", "", http.StatusNoContent, "", admin)
	f.bearer(t, "GET /api/v1/state", later.Token, http.StatusUnauthorized, "authentication_required")
}

func TestIdentityTokenEnds(t *testing.T) {
	t.Parallel()

	f := identitySeeded(t, slog.New(slog.DiscardHandler))
	admin := f.session(t, "admin", identityAdminID, "password", time.Now())
	account := f.serviceAccount(t, admin, "ci")
	revoked, disabled := f.issueToken(t, admin, account), f.issueToken(t, admin, account)
	const state = "GET /api/v1/state"

	f.bearer(t, state, revoked.Token, http.StatusOK, "")
	f.sameCreatedAt(t, admin, identityTokens(account), revoked)
	f.call(t, "POST "+identityTokens(account)+"/"+revoked.ID+"/revoke", "", http.StatusNoContent, "", admin)
	f.bearer(t, state, revoked.Token, http.StatusUnauthorized, "authentication_required")

	f.bearer(t, state, disabled.Token, http.StatusOK, "")
	f.call(t, "POST /api/v1/service-accounts/"+account+"/disable", "", http.StatusNoContent, "", admin)
	f.bearer(t, state, disabled.Token, http.StatusUnauthorized, "authentication_required")
}

func TestIdentityDeclaredServiceAccount(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.DiscardHandler)
	f := identitySeeded(t, logger)
	admin := f.session(t, "admin", identityAdminID, "password", time.Now())
	value := auth.GenerateServiceAccountToken()
	secret := filepath.Join(t.TempDir(), "token")
	identityMust(t, os.WriteFile(secret, []byte(value), 0o600))
	identityMust(t, auth.ReconcileDeclaration(t.Context(), f.store, &auth.Declaration{
		Revision: 1,
		Accounts: []auth.DeclaredAccount{{
			Name:   "ci",
			Role:   auth.RoleViewer,
			Tokens: []auth.DeclaredToken{{Name: "deploy", File: secret}},
		}},
	}, logger))
	db, err := sql.Open("sqlite", f.path)
	identityMust(t, err)
	t.Cleanup(func() { _ = db.Close() })
	const state = "GET /api/v1/state"
	f.bearer(t, state, value, http.StatusOK, "")

	accounts, err := f.store.ListServiceAccounts(t.Context(), time.Now())
	identityMust(t, err)
	if len(accounts) != 1 {
		t.Fatalf("ListServiceAccounts() = %+v, want the declared account", accounts)
	}
	id := accounts[0].ID
	stored := func() string {
		t.Helper()
		accounts, err := f.store.ListServiceAccounts(t.Context(), time.Now())
		identityMust(t, err)
		tokens, err := f.store.ListAPITokens(t.Context(), id)
		identityMust(t, err)
		return fmt.Sprintf("accounts %+v, tokens %+v, audit events %d", accounts, tokens, identityAuditCount(t, db))
	}
	want := stored()
	account := "/api/v1/service-accounts/" + id
	for _, tt := range []struct{ route, body string }{
		{"POST " + account + "/role", identityBody("role", "operator")},
		{"POST " + identityTokens(id), identityBody("name", "by-hand")},
		{"POST " + account + "/disable", ""},
	} {
		f.call(t, tt.route, tt.body, http.StatusConflict, "declared_service_account", admin)
		if got := stored(); got != want {
			t.Errorf("stored after %s = %s, want %s", tt.route, got, want)
		}
	}

	tokens, err := f.store.ListAPITokens(t.Context(), id)
	identityMust(t, err)
	if len(tokens) != 1 {
		t.Fatalf("ListAPITokens(%q) = %+v, want the declared token", id, tokens)
	}
	f.call(t, "POST "+identityTokens(id)+"/"+tokens[0].ID+"/revoke", "", http.StatusNoContent, "", admin)
	f.bearer(t, state, value, http.StatusUnauthorized, "authentication_required")
}

func TestIdentityTokenKindAndRevocation(t *testing.T) {
	t.Parallel()

	f := identitySeeded(t, slog.New(slog.DiscardHandler))
	admin := f.session(t, "admin", identityAdminID, "password", time.Now())

	f.user(t, "vera")
	user := "/api/v1/service-accounts/id-vera"
	for _, tt := range []struct{ route, body string }{
		{"POST " + user + "/role", identityBody("role", "viewer")},
		{"POST " + user + "/disable", ""},
		{"GET " + user + "/tokens", ""},
		{"POST " + user + "/tokens", identityBody("name", "ci")},
		{"POST " + user + "/tokens/x/revoke", ""},
	} {
		f.call(t, tt.route, tt.body, http.StatusNotFound, "service_account_not_found", admin)
	}

	first, second := f.serviceAccount(t, admin, "first"), f.serviceAccount(t, admin, "second")
	other := f.issueToken(t, admin, second)
	for _, id := range []string{"unknown", other.ID} {
		f.call(t, "POST "+identityTokens(first)+"/"+id+"/revoke", "", http.StatusNotFound, "token_not_found", admin)
	}
	f.bearer(t, "GET /api/v1/state", other.Token, http.StatusOK, "")
}

func TestIdentityTokenBodies(t *testing.T) {
	t.Parallel()

	f := identitySeeded(t, slog.New(slog.DiscardHandler))
	admin := f.session(t, "admin", identityAdminID, "password", time.Now())
	tokens := identityTokens(f.serviceAccount(t, admin, "ci"))

	for _, tt := range []struct{ body, code string }{
		{identityBody("name", "ci", "role", ""), "invalid_role"},
		{identityBody("name", "ci", "expires_at", ""), "invalid_expiry"},
		{identityBody("name", "ci", "expires_at", "2000-01-01T00:00:00Z"), "invalid_expiry"},
		{identityBody("name", "ci", "expires_at", "9999-12-31T23:59:59-01:00"), "invalid_expiry"},
		{`{"name":"ci","role":null}`, "invalid_body"},
	} {
		f.call(t, "POST "+tokens, tt.body, http.StatusBadRequest, tt.code, admin)
	}
	rec := f.call(t, "GET "+tokens, "", http.StatusOK, "", admin)
	if got := strings.TrimSpace(rec.Body.String()); got != `{"tokens":[]}` {
		t.Errorf("GET %s after refused requests = %q, want no token", tokens, got)
	}

	f.user(t, "vic")
	roleless := storage.Principal{ID: "id-nora", Kind: storage.PrincipalUser, Name: "nora"}
	identityMust(t, f.store.CreatePrincipal(t.Context(), roleless, "", nil, time.Now(), storage.Attribution{Actor: identityAdminID}))
	viewer := f.session(t, "viewer", "id-vic", "password", time.Now())
	nora := f.session(t, "nora", roleless.ID, "password", time.Now())
	for session, above := range map[*http.Cookie]string{viewer: "operator", nora: "viewer"} {
		f.call(t, "POST "+identityPersonalTokens, identityBody("name", "ci", "role", above), http.StatusBadRequest, "invalid_role", session)
		rec := f.call(t, "GET "+identityPersonalTokens, "", http.StatusOK, "", session)
		if got := strings.TrimSpace(rec.Body.String()); got != `{"tokens":[]}` {
			t.Errorf("GET %s after a refused role %q = %q, want no token", identityPersonalTokens, above, got)
		}
	}
	f.call(t, "POST "+identityPersonalTokens, identityBody("name", "ci", "role", "viewer"), http.StatusCreated, "", viewer)
}

type identityLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *identityLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *identityLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func TestIdentitySecrets(t *testing.T) {
	t.Parallel()

	const chosen, wrong = "a passphrase chosen by grace", "a mistyped passphrase of hers"
	logs := &identityLog{}
	f := identitySeeded(t, slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))

	admin := f.signIn(t, identityAdminName, identityPassword)
	f.call(t, "POST /api/v1/auth/sign-in", identityBody(identityPassword, identityAdminName), http.StatusBadRequest, "invalid_body")
	id := f.createUser(t, admin, "grace.hopper")
	invite := f.link(t, admin, id, "invite")
	f.exchange(t, invite, "fourteen chars", http.StatusBadRequest, "invalid_password_length")
	exchanged := identityCookie(t, f.exchange(t, invite, chosen, http.StatusNoContent, ""))
	signedIn := f.signIn(t, "grace.hopper", chosen)
	f.call(t, "POST /api/v1/auth/sign-in", identityBody("name", "grace.hopper", "password", wrong), http.StatusUnauthorized, "sign_in_refused")
	f.call(t, "GET /api/v1/state", "", http.StatusOK, "", signedIn)
	reset := f.link(t, admin, id, "reset")
	f.call(t, "POST /api/v1/auth/sign-out", "", http.StatusNoContent, "", signedIn)
	f.call(t, "POST /api/v1/users/"+id+"/disable", "", http.StatusNoContent, "", admin)
	account := f.serviceAccount(t, admin, "scraper")
	issued := f.issueToken(t, admin, account)
	f.bearer(t, "GET /api/v1/state", issued.Token, http.StatusOK, "")
	f.call(t, "POST "+identityTokens(account)+"/"+issued.ID+"/revoke", "", http.StatusNoContent, "", admin)

	files, err := filepath.Glob(f.path + "*")
	identityMust(t, err)
	var stored []byte
	for _, file := range files {
		content, err := os.ReadFile(file)
		identityMust(t, err)
		stored = append(stored, content...)
	}
	logged := logs.String()
	storeSearched := bytes.Contains(stored, []byte("grace.hopper"))
	logsSearched := strings.Contains(logged, "request served") && strings.Contains(logged, "invalid_body") &&
		strings.Contains(logged, "auth_method=api_token")
	if !storeSearched || !logsSearched {
		t.Fatalf("the searched database files or logs miss the flow: %s", logged)
	}
	for _, secret := range []string{identityPassword, chosen, wrong, "fourteen chars", admin.Value, exchanged.Value, signedIn.Value, invite, reset, issued.Token} {
		if strings.Contains(logged, secret) {
			t.Errorf("log holds the secret %q", secret)
		}
		if bytes.Contains(stored, []byte(secret)) {
			t.Errorf("database files hold the secret %q", secret)
		}
	}
	for _, name := range []string{identityAdminName, "grace.hopper"} {
		if strings.Contains(logged, name) {
			t.Errorf("log holds the user name %q", name)
		}
	}
}

func TestIdentityAudit(t *testing.T) {
	t.Parallel()

	f := identitySeeded(t, slog.New(slog.DiscardHandler))
	admin := f.session(t, "admin", identityAdminID, "password", time.Now())
	db, err := sql.Open("sqlite", f.path)
	identityMust(t, err)
	t.Cleanup(func() { _ = db.Close() })
	var last int64
	newEvents := func() []string {
		t.Helper()
		rows, err := db.QueryContext(t.Context(),
			"SELECT id, action, COALESCE(actor, ''), principal_id, object_id, detail FROM audit_events WHERE id > ? ORDER BY id", last)
		identityMust(t, err)
		defer func() { _ = rows.Close() }()
		var events []string
		for rows.Next() {
			var action, actor, principal, object, detail string
			identityMust(t, rows.Scan(&last, &action, &actor, &principal, &object, &detail))
			event := action + " by " + actor + " on " + principal
			switch action {
			case storage.AuditPrincipalCreated:
				event += " " + object + " " + detail
			case storage.AuditAPITokenCreated, storage.AuditAPITokenRevoked:
				event += " " + object
			}
			events = append(events, event)
		}
		identityMust(t, rows.Err())
		return events
	}
	wantEvents := func(step string, want ...string) {
		t.Helper()
		if got := newEvents(); !slices.Equal(got, want) {
			t.Errorf("events of %s = %q, want %q", step, got, want)
		}
	}
	newEvents()
	byAdmin := func(action, id string) string { return action + " by " + identityAdminID + " on " + id }

	id := f.createUser(t, admin, "eve")
	wantEvents("create", byAdmin("principal_created", id)+" root viewer")
	user := "POST /api/v1/users/" + id
	f.call(t, user+"/role", identityBody("role", "operator"), http.StatusNoContent, "", admin)
	wantEvents("role change", byAdmin("role_binding_saved", id))
	f.call(t, user+"/role", identityBody("role", "operator"), http.StatusNoContent, "", admin)
	wantEvents("unchanged role")
	invite := f.link(t, admin, id, "invite")
	wantEvents("invite", byAdmin("single_use_token_issued", id))
	self := " by " + id + " on " + id
	f.exchange(t, invite, identityPassword, http.StatusNoContent, "")
	wantEvents("exchange", "single_use_token_exchanged"+self, "signed_in"+self)
	session := f.signIn(t, "eve", identityPassword)
	wantEvents("sign-in", "signed_in"+self)
	f.call(t, "POST /api/v1/auth/sign-in", identityBody("name", "eve", "password", "not the password"), http.StatusUnauthorized, "sign_in_refused")
	wantEvents("refused sign-in")
	personal := f.createToken(t, session, identityPersonalTokens)
	wantEvents("personal issue", "api_token_created"+self+" "+personal.ID)
	f.call(t, "POST "+identityPersonalTokens+"/"+personal.ID+"/revoke", "", http.StatusNoContent, "", session)
	wantEvents("personal revoke", "api_token_revoked"+self+" "+personal.ID)
	live := f.createToken(t, session, identityPersonalTokens)
	wantEvents("second personal issue", "api_token_created"+self+" "+live.ID)
	f.call(t, "POST /api/v1/auth/sign-out", "", http.StatusNoContent, "", session)
	wantEvents("sign-out", "signed_out"+self)
	reset := f.link(t, admin, id, "reset")
	wantEvents("reset", byAdmin("single_use_token_issued", id))
	f.exchange(t, reset, identityPassword, http.StatusNoContent, "")
	wantEvents("reset exchange", "single_use_token_exchanged"+self, "api_token_revoked"+self+" "+live.ID, "signed_in"+self)
	f.call(t, user+"/disable", "", http.StatusNoContent, "", admin)
	wantEvents("disable", byAdmin("principal_disabled", id))
	f.call(t, user+"/disable", "", http.StatusNoContent, "", admin)
	wantEvents("repeated disable")

	account := f.serviceAccount(t, admin, "ci")
	wantEvents("create account", byAdmin("principal_created", account)+" root viewer")
	f.call(t, "POST /api/v1/service-accounts/"+account+"/role", identityBody("role", "operator"), http.StatusNoContent, "", admin)
	wantEvents("account role change", byAdmin("role_binding_saved", account))
	issued := f.issueToken(t, admin, account)
	wantEvents("issue", byAdmin("api_token_created", account)+" "+issued.ID)
	f.bearer(t, "GET /api/v1/state", issued.Token, http.StatusOK, "")
	wantEvents("token use")
	revoke := "POST " + identityTokens(account) + "/" + issued.ID + "/revoke"
	f.call(t, revoke, "", http.StatusNoContent, "", admin)
	wantEvents("revoke", byAdmin("api_token_revoked", account)+" "+issued.ID)
	f.call(t, revoke, "", http.StatusNoContent, "", admin)
	wantEvents("repeated revoke")
	f.call(t, "POST /api/v1/service-accounts/"+account+"/disable", "", http.StatusNoContent, "", admin)
	wantEvents("disable account", byAdmin("principal_disabled", account))
}

func TestIdentityTokenInPathIsMasked(t *testing.T) {
	t.Parallel()

	logs := &identityLog{}
	handler := slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug, ReplaceAttr: redact.ReplaceAttr})
	f := identitySeeded(t, slog.New(handler))
	admin := f.session(t, "admin", identityAdminID, "password", time.Now())
	account := f.serviceAccount(t, admin, "ci")
	token := f.issueToken(t, admin, account).Token
	short := token[:len(token)-1]
	tokens := identityTokens(account) + "/"
	personal := f.createToken(t, admin, identityPersonalTokens).Token

	for _, tt := range []struct{ tokens, value string }{{tokens, token}, {tokens, short}, {identityPersonalTokens + "/", personal}} {
		value, masked := tt.value, "path="+tt.tokens+redact.Marker+"/revoke"
		before := strings.Count(logs.String(), masked)
		f.call(t, "POST "+tt.tokens+value+"/revoke", "", http.StatusNotFound, "token_not_found", admin)
		if strings.Count(logs.String(), masked) == before {
			t.Errorf("revoke with a token of %d characters in the path logged no %q: %s", len(value), masked, logs)
		}
	}
	if logged := logs.String(); strings.Contains(logged, short) || strings.Contains(logged, personal) {
		t.Errorf("log holds the token: %s", logged)
	}
}

func identityPublicRequest(t *testing.T, route, body string, cookies ...*http.Cookie) *http.Request {
	t.Helper()
	r := identityRequest(t, route, body, cookies...)
	r.Host = "sortie.example.com"
	return r
}

func (f identityFixture) publicSession(t *testing.T, sessionID string, idle time.Duration) *http.Cookie {
	t.Helper()
	cookie := f.session(t, sessionID, identityAdminID, "password", time.Now().Add(-idle))
	cookie.Name = "__Host-sortie_session_443"
	return cookie
}

func identityDump(rec *httptest.ResponseRecorder) string {
	return fmt.Sprintf("%d %v %q", rec.Code, rec.Header(), rec.Body)
}

func TestRefusalSaysNothingAboutCredential(t *testing.T) {
	t.Parallel()

	f := identitySeeded(t, slog.New(slog.DiscardHandler))
	admin := f.session(t, "admin", identityAdminID, "password", time.Now())
	valid := f.issueToken(t, admin, f.serviceAccount(t, admin, "ci")).Token
	body := auth.APITokenPrefix + "_" + strings.Repeat("0", 40)
	unknown := body + fmt.Sprintf("%08x", crc32.ChecksumIEEE([]byte(body)))
	f.user(t, "ivy")
	link := f.link(t, admin, "id-ivy", "invite")

	bearer := func(tokens ...string) *http.Request {
		r := identityPublicRequest(t, "GET /api/v1/state", "")
		for _, token := range tokens {
			r.Header.Add("Authorization", "Bearer "+token)
		}
		return r
	}
	session := func(id string, idle time.Duration) *http.Request {
		return identityPublicRequest(t, "GET /api/v1/state", "", f.publicSession(t, id, idle))
	}
	signIn := func(origin, password string) *http.Request {
		return identityPublicRequest(t, "POST "+origin+"/api/v1/auth/sign-in", identityBody("name", identityAdminName, "password", password))
	}
	exchange := func(origin, token string) *http.Request {
		return identityPublicRequest(t, "POST "+origin+"/api/v1/auth/exchange", identityBody("token", token, "password", identityPassword))
	}

	var want string
	for name, r := range map[string]*http.Request{
		"valid token": bearer(valid), "unknown token": bearer(unknown),
		"malformed token": bearer(auth.APITokenPrefix + "_x"), "doubled token": bearer(valid, valid),
		"live session": session("live", 0), "ended session": session("ended", 13*time.Hour),
		"right password": signIn("", identityPassword), "wrong password": signIn("", "a wrong password entirely"),
		"live link": exchange("", link), "made-up link": exchange("", "made-up"),
	} {
		rec := f.expect(t, r, http.StatusForbidden, "insecure_transport")
		for _, header := range []string{"Set-Cookie", "Location", "WWW-Authenticate"} {
			if got := rec.Header().Values(header); got != nil {
				t.Errorf("%s: %s = %q, want none", name, header, got)
			}
		}
		want = cmp.Or(want, identityDump(rec))
		if got := identityDump(rec); got != want {
			t.Errorf("%s = %s, want %s", name, got, want)
		}
	}

	stored, found, err := f.store.GetPassword(t.Context(), identityAdminName)
	identityMust(t, err)
	if !found || stored.Failures != 0 {
		t.Errorf("GetPassword(%q) = found %t, %d failures, want found with none", identityAdminName, found, stored.Failures)
	}
	f.expect(t, exchange("https://sortie.example.com", link), http.StatusNoContent, "")
	f.expect(t, signIn("https://sortie.example.com", identityPassword), http.StatusNoContent, "")
}

func TestInsecureTransportAnonymousPaths(t *testing.T) {
	t.Parallel()

	f := identitySeeded(t, slog.New(slog.DiscardHandler))
	admin := f.session(t, "admin", identityAdminID, "password", time.Now())
	token := f.issueToken(t, admin, f.serviceAccount(t, admin, "ci")).Token
	live, ended := f.publicSession(t, "live", 0), f.publicSession(t, "ended", 13*time.Hour)

	for _, route := range []string{"GET /livez", "GET /ui/"} {
		want := identityDump(f.expect(t, identityPublicRequest(t, route, ""), http.StatusOK, ""))
		for _, cookie := range []*http.Cookie{live, ended} {
			rec := f.expect(t, identityPublicRequest(t, route, "", cookie), http.StatusOK, "")
			if got := identityDump(rec); got != want || rec.Header().Get("Set-Cookie") != "" {
				t.Errorf("%s with session %q = %.300s, want %.300s", route, cookie.Value, got, want)
			}
		}
	}

	form := identityPublicRequest(t, "POST /api/v1/auth/sign-in", "name=ada")
	form.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	f.expect(t, form, http.StatusForbidden, "insecure_transport")
	withToken := func(route string) *http.Request {
		r := identityPublicRequest(t, route, "")
		r.Header.Set("Authorization", "Bearer "+token)
		return r
	}
	f.expect(t, withToken("GET /api/v1/auth/sign-in"), http.StatusMethodNotAllowed, "method_not_allowed")
	f.expect(t, withToken("DELETE /api/v1/state"), http.StatusForbidden, "insecure_transport")
}

type identityModeWriter struct {
	auth.AccountStore
	onModeWrite func()
}

func (w identityModeWriter) SetAuthMode(ctx context.Context, mode string, at time.Time, by storage.Attribution) error {
	w.onModeWrite()
	return w.AccountStore.SetAuthMode(ctx, mode, at, by)
}

func (w identityModeWriter) ExchangeSetupToken(ctx context.Context, hash [sha256.Size]byte, admin storage.Principal, passwordHash string, at time.Time) error {
	w.onModeWrite()
	return w.AccountStore.ExchangeSetupToken(ctx, hash, admin, passwordHash, at)
}

func TestIdentityStartStateForgotten(t *testing.T) {
	t.Parallel()

	turnOn := func(t *testing.T, f identityFixture, status int, code string) {
		t.Helper()
		r := identityRequest(t, "POST /host/authentication/on", "")
		f.expect(t, r.WithContext(auth.WithHostPeer(r.Context())), status, code)
	}
	for _, tt := range []struct {
		name  string
		build func(*testing.T, *slog.Logger, ...func(*identityParts)) identityFixture
		write func(*testing.T, identityFixture)
	}{
		{"setup token exchanged", identityNewStore, func(t *testing.T, f identityFixture) {
			f.token(t, storage.PurposeSetup, "setup", "", time.Time{})
			body := identityBody("token", "setup", "name", identityAdminName, "password", identityPassword)
			f.call(t, "POST /api/v1/auth/exchange", body, http.StatusNoContent, "")
		}},
		{"turned on by the host", identitySeeded, func(t *testing.T, f identityFixture) { turnOn(t, f, http.StatusNoContent, "") }},
		{"turning on refused", identityNewStore, func(t *testing.T, f identityFixture) { turnOn(t, f, http.StatusConflict, "setup_required") }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var f identityFixture
			var writes int
			refused := func() {
				t.Helper()
				for _, route := range []string{"GET /api/v1/state", "GET /metrics"} {
					f.call(t, route, "", http.StatusServiceUnavailable, "authentication_unavailable")
				}
			}
			f = tt.build(t, slog.New(slog.DiscardHandler), func(p *identityParts) {
				p.writes = identityModeWriter{p.writes, func() {
					writes++
					identityMust(t, f.reads.Close())
					refused()
				}}
			})
			identityMust(t, f.store.SetAuthMode(t.Context(), storage.AuthModeOff, time.Now(), storage.Attribution{Actor: identityAdminID}))
			identityMust(t, f.chain.KeepStartState(t.Context()))

			tt.write(t, f)
			refused()

			if writes != 1 {
				t.Errorf("mode writes = %d, want 1", writes)
			}
		})
	}

	for _, marked := range []bool{false, true} {
		for _, madeUp := range []bool{false, true} {
			t.Run(fmt.Sprintf("kept, marked %t, made-up token %t", marked, madeUp), func(t *testing.T) {
				t.Parallel()

				logs := &identityLog{}
				f := identityNewStore(t, slog.New(slog.NewTextHandler(logs, nil)))
				db, err := sql.Open("sqlite", f.path)
				identityMust(t, err)
				t.Cleanup(func() { _ = db.Close() })
				_, err = db.ExecContext(t.Context(), "UPDATE auth_state SET legacy_trust = ?", marked)
				identityMust(t, err)
				identityMust(t, f.chain.KeepStartState(t.Context()))
				if madeUp {
					f.exchange(t, "made-up", identityPassword, http.StatusUnauthorized, "link_not_valid")
				}
				identityMust(t, f.reads.Close())

				f.call(t, "GET /metrics", "", http.StatusOK, "")
				if marked {
					f.call(t, "GET /api/v1/state", "", http.StatusOK, "")
					f.call(t, "POST /api/v1/refresh", "", http.StatusAccepted, "")
					f.call(t, "POST /api/v1/users", "", http.StatusForbidden, "insufficient_role")
				} else {
					f.call(t, "GET /api/v1/state", "", http.StatusUnauthorized, "authentication_required")
				}

				if got := strings.Count(logs.String(), "failed to read authentication state"); got != 1 {
					t.Errorf("records of the failed read = %d, want 1: %s", got, logs)
				}
			})
		}
	}
}

func TestIdentityOriginRequired(t *testing.T) {
	t.Parallel()

	f := identitySeeded(t, slog.New(slog.DiscardHandler))
	admin := f.session(t, "admin", identityAdminID, "password", time.Now())
	account := f.serviceAccount(t, admin, "ci")
	f.call(t, "POST /api/v1/service-accounts/"+account+"/role", identityBody("role", "operator"), http.StatusNoContent, "", admin)
	token := f.issueToken(t, admin, account).Token

	idle := f.session(t, "idle", identityAdminID, "password", time.Now().Add(-6*time.Minute))
	lastUsed := func() time.Time {
		t.Helper()
		session, found, err := f.store.GetAuthSession(t.Context(), sha256.Sum256([]byte(idle.Value)), time.Now())
		identityMust(t, err)
		if !found {
			t.Fatal("GetAuthSession(idle) found = false, want true")
		}
		return session.LastUsedAt
	}
	unnamed := func(route, body string, cookie *http.Cookie) *http.Request {
		t.Helper()
		r := identityRequest(t, route, body, cookie)
		r.Header.Del("Sec-Fetch-Site")
		return r
	}
	before := lastUsed()

	for _, route := range []string{"POST /api/v1/refresh", "POST /api/v1/auth/sign-out", "DELETE /api/v1/state"} {
		empty := unnamed(route, "", idle)
		empty.Header.Set("Sec-Fetch-Site", "")
		empty.Header.Set("Origin", "")
		for _, r := range []*http.Request{unnamed(route, "", idle), empty} {
			rec := f.expect(t, r, http.StatusForbidden, "origin_required")
			if got := rec.Header().Values("Set-Cookie"); got != nil {
				t.Errorf("%s Set-Cookie = %q, want none", route, got)
			}
		}
	}
	if got := lastUsed(); !got.Equal(before) {
		t.Errorf("last use after refused requests = %v, want %v", got, before)
	}
	f.expect(t, unnamed("GET /api/v1/state", "", idle), http.StatusOK, "")

	originOnly := unnamed("POST /api/v1/refresh", "", idle)
	originOnly.Header.Set("Origin", "http://"+identityHost)
	besideCookie := unnamed("POST /api/v1/refresh", "", idle)
	besideCookie.Header.Set("Authorization", "Bearer "+token)
	for _, r := range []*http.Request{originOnly, identityRequest(t, "POST /api/v1/refresh", "", idle), besideCookie} {
		f.expect(t, r, http.StatusAccepted, "")
	}
	f.bearer(t, "POST /api/v1/refresh", token, http.StatusAccepted, "")
	signIn := identityBody("name", identityAdminName, "password", identityPassword)
	f.expect(t, unnamed("POST /api/v1/auth/sign-in", signIn, idle), http.StatusNoContent, "")

	stale := f.session(t, "stale", identityAdminID, "password", time.Now().Add(-13*time.Hour))
	rec := f.expect(t, unnamed("POST /api/v1/refresh", "", stale), http.StatusUnauthorized, "authentication_required")
	identityAssertCookie(t, identityCookie(t, rec), identityCookieKey, false, true)
}

func identityDebugLogger() (*identityLog, *slog.Logger) {
	logs := &identityLog{}
	return logs, slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func identityAssertUnlogged(t *testing.T, logs *identityLog, record string, names ...string) {
	t.Helper()
	logged := logs.String()
	if !strings.Contains(logged, record) {
		t.Fatalf("captured log holds no %q: %s", record, logged)
	}
	for _, name := range names {
		if strings.Contains(logged, name) {
			t.Errorf("log holds the user name %q: %s", name, logged)
		}
	}
}

func identityAuditCount(t *testing.T, db *sql.DB) int {
	t.Helper()
	var count int
	identityMust(t, db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM audit_events").Scan(&count))
	return count
}

func identityNamedUser(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			UserName string `json:"user_name"`
		} `json:"error"`
	}
	identityMust(t, json.Unmarshal(rec.Body.Bytes(), &body))
	return body.Error.UserName
}

func TestIdentityRefusedLinkPasswordSpendsNothing(t *testing.T) {
	t.Parallel()

	const name = "qx.marmaduke-7f3"
	for _, kind := range []string{"invite", "reset"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			logs, logger := identityDebugLogger()
			f := identitySeeded(t, logger)
			admin := f.session(t, "admin", identityAdminID, "password", time.Now())
			id := f.createUser(t, admin, name)
			if kind == "reset" {
				f.exchange(t, f.link(t, admin, id, "invite"), identityPassword, http.StatusNoContent, "")
			}
			link := f.link(t, admin, id, kind)
			db, err := sql.Open("sqlite", f.path)
			identityMust(t, err)
			t.Cleanup(func() { _ = db.Close() })
			before := identityAuditCount(t, db)

			for _, password := range []string{"", "fourteen chars"} {
				rec := f.exchange(t, link, password, http.StatusBadRequest, "invalid_password_length")

				if got := identityNamedUser(t, rec); got != name {
					t.Errorf("exchange(%s, %q) user_name = %q, want %q", kind, password, got, name)
				}
				if got := rec.Header().Values("Set-Cookie"); got != nil {
					t.Errorf("exchange(%s, %q) Set-Cookie = %q, want none", kind, password, got)
				}
				if got := identityAuditCount(t, db); got != before {
					t.Errorf("audit events after exchange(%s, %q) = %d, want %d", kind, password, got, before)
				}
			}

			identityCookie(t, f.exchange(t, link, identityPassword, http.StatusNoContent, ""))
			if got := identityAuditCount(t, db); got <= before {
				t.Errorf("audit events after exchange(%s, good password) = %d, want more than %d", kind, got, before)
			}
			identityAssertUnlogged(t, logs, "code=invalid_password_length", name)
		})
	}
}

func TestIdentityDeadLinksAnswerAlike(t *testing.T) {
	t.Parallel()

	logs, logger := identityDebugLogger()
	f := identitySeeded(t, logger)
	admin := f.session(t, "admin", identityAdminID, "password", time.Now())
	names := []string{"qx.used-7f3", "qx.replaced-7f3", "qx.expired-7f3", "qx.disabled-7f3"}

	usedID := f.createUser(t, admin, names[0])
	used := f.link(t, admin, usedID, "invite")
	f.exchange(t, used, identityPassword, http.StatusNoContent, "")
	replacedID := f.createUser(t, admin, names[1])
	replaced := f.link(t, admin, replacedID, "invite")
	f.link(t, admin, replacedID, "invite")
	f.token(t, storage.PurposeInvite, "expired-link", f.createUser(t, admin, names[2]), time.Now().Add(-time.Hour))
	disabledID := f.createUser(t, admin, names[3])
	disabled := f.link(t, admin, disabledID, "invite")
	f.call(t, "POST /api/v1/users/"+disabledID+"/disable", "", http.StatusNoContent, "", admin)

	var want string
	for _, tt := range []struct{ state, link string }{
		{"made-up", "made-up"},
		{"used", used},
		{"replaced", replaced},
		{"expired", "expired-link"},
		{"disabled user", disabled},
	} {
		rec := f.exchange(t, tt.link, "", http.StatusUnauthorized, "link_not_valid")

		want = cmp.Or(want, identityDump(rec))
		if got := identityDump(rec); got != want {
			t.Errorf("exchange(%s link) = %s, want %s", tt.state, got, want)
		}
		for _, leak := range append([]string{`"user_name"`}, names...) {
			if strings.Contains(rec.Body.String(), leak) {
				t.Errorf("exchange(%s link) = %q, want no %q", tt.state, rec.Body, leak)
			}
		}
	}
	identityAssertUnlogged(t, logs, "code=link_not_valid", names...)
}

func TestIdentitySetupLinkNamesNoUser(t *testing.T) {
	t.Parallel()

	f := identityNewStore(t, slog.New(slog.DiscardHandler))
	f.token(t, storage.PurposeSetup, "setup-token", "", time.Time{})

	rec := f.exchange(t, "setup-token", "", http.StatusBadRequest, "invalid_user_name")

	if strings.Contains(rec.Body.String(), `"user_name"`) {
		t.Errorf("exchange(setup, %q) = %q, want no user_name member", "", rec.Body)
	}
}

func TestIdentityRefusedRequestNamesNoUser(t *testing.T) {
	t.Parallel()

	const name = "qx.persimmon-9d1"
	logs, logger := identityDebugLogger()
	f := identitySeeded(t, logger)
	admin := f.session(t, "admin", identityAdminID, "password", time.Now())
	link := f.link(t, admin, f.createUser(t, admin, name), "invite")
	const route = "POST /api/v1/auth/exchange"
	body := identityBody("token", link, "password", "")
	crossOrigin := identityRequest(t, route, body)
	crossOrigin.Header.Set("Sec-Fetch-Site", "cross-site")
	crossOrigin.Header.Set("Origin", "https://elsewhere.example.com")

	for _, tt := range []struct {
		from, code, record string
		request            *http.Request
	}{
		{"plain HTTP to a host name", "insecure_transport", "code=insecure_transport", identityPublicRequest(t, route, body)},
		{"another origin", "cross_origin_request_rejected", "cross-origin request rejected", crossOrigin},
	} {
		rec := f.expect(t, tt.request, http.StatusForbidden, tt.code)

		if got := identityDump(rec); strings.Contains(got, name) {
			t.Errorf("exchange from %s = %s, want no %q", tt.from, got, name)
		}
		identityAssertUnlogged(t, logs, tt.record, name)
	}

	rec := f.exchange(t, link, "", http.StatusBadRequest, "invalid_password_length")
	if got := identityNamedUser(t, rec); got != name {
		t.Errorf("exchange over an admitted transport user_name = %q, want %q", got, name)
	}
	identityAssertUnlogged(t, logs, "code=invalid_password_length", name)
}
