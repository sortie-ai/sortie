package sqlite

import (
	"crypto/sha256"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/waittest"
)

const accessUserID, accessUserName = "p-user", "Uma"

func storeAccessLink(t *testing.T, s *Store, purpose, userID, label string) [sha256.Size]byte {
	t.Helper()
	link := storage.SingleUseToken{Hash: identityHash(label), Purpose: purpose, PrincipalID: userID, ExpiresAt: identityEpoch.Add(24 * time.Hour)}
	by := storage.Attribution{Actor: storage.HostPrincipalID}
	if err := s.ReplaceSingleUseToken(waittest.Context(t), link, identityEpoch, by); err != nil {
		t.Fatalf("ReplaceSingleUseToken(%q, %q) = %v, want nil", purpose, userID, err)
	}
	return link.Hash
}

func givePassword(t *testing.T, s *Store, userID, passwordHash string) {
	t.Helper()
	link := storeAccessLink(t, s, storage.PurposeInvite, userID, "invite-"+userID)
	if _, err := s.ExchangeInvite(waittest.Context(t), link, passwordHash, identityEpoch); err != nil {
		t.Fatalf("ExchangeInvite(invite of %q) = %v, want nil", userID, err)
	}
}

func accessSession(label string, expiresAt time.Time) storage.AuthSession {
	return storage.AuthSession{
		IDHash: identityHash(label), PrincipalID: accessUserID, Method: "password",
		CreatedAt: identityEpoch, LastUsedAt: identityEpoch, ExpiresAt: expiresAt,
	}
}

func assertSessionFound(t *testing.T, s *Store, label string, now time.Time, want bool) {
	t.Helper()
	_, found, err := s.GetAuthSession(waittest.Context(t), identityHash(label), now)
	if err != nil || found != want {
		t.Errorf("GetAuthSession(%q) = found %t, %v, want found %t, nil", label, found, err, want)
	}
}

func assertTokenFound(t *testing.T, s *Store, label string, now time.Time, want bool) storage.APIToken {
	t.Helper()
	token, found, err := s.GetAPIToken(waittest.Context(t), identityHash(label), now)
	if err != nil || found != want {
		t.Errorf("GetAPIToken(%q) = found %t, %v, want found %t, nil", label, found, err, want)
	}
	return token
}

func assertFailures(t *testing.T, s *Store, want int, wantAt time.Time) {
	t.Helper()
	password, found, err := s.GetPassword(waittest.Context(t), accessUserName)
	if err != nil || !found {
		t.Fatalf("GetPassword(%q) = found %t, %v, want found true, nil", accessUserName, found, err)
	}
	if password.Failures != want || !password.LastFailureAt.Equal(wantAt) {
		t.Errorf("GetPassword(%q) = %d failures at %v, want %d at %v", accessUserName, password.Failures, password.LastFailureAt, want, wantAt)
	}
}

func TestIdentityAccessEnds(t *testing.T) {
	t.Parallel()

	const admin, user = "p-admin", accessUserID
	s := mustOpenStore(t)
	ctx := waittest.Context(t)
	now := identityEpoch.Add(time.Hour)
	later := now.Add(time.Hour)
	by := storage.Attribution{Actor: admin}

	createFirstAdministrator(t, s, admin, "Ada")
	createUser(t, s, user, accessUserName)
	for _, token := range []storage.APIToken{
		{ID: "live", RoleCap: storage.RoleViewer},
		{ID: "expired", ExpiresAt: now},
		{ID: "revoked"},
	} {
		token.PrincipalID, token.Name, token.Prefix, token.Hash = user, token.ID, "sk_", identityHash(token.ID)
		if err := s.CreateAPIToken(ctx, token, [sha256.Size]byte{}, identityEpoch, by); err != nil {
			t.Fatalf("CreateAPIToken(%q) = %v, want nil", token.ID, err)
		}
	}
	givePassword(t, s, user, argonHash("first"))
	binding := storage.RoleBinding{PrincipalID: user, ScopeID: storage.RootScopeID, Role: storage.RoleOperator}
	if err := s.SaveRoleBinding(ctx, binding, identityEpoch, by); err != nil {
		t.Fatalf("SaveRoleBinding(%+v) = %v, want nil", binding, err)
	}
	for label, expiresAt := range map[string]time.Time{"live": later, "replaced": later, "expired": now, "signed-out": later} {
		if err := s.CreateAuthSession(ctx, accessSession(label, expiresAt), argonHash("first"), [sha256.Size]byte{}); err != nil {
			t.Fatalf("CreateAuthSession(%q) = %v, want nil", label, err)
		}
	}
	if err := s.DeleteAuthSession(ctx, identityHash("signed-out"), identityEpoch, by); err != nil {
		t.Fatalf("DeleteAuthSession(signed-out) = %v, want nil", err)
	}
	if err := s.RevokeAPIToken(ctx, user, "revoked", identityEpoch, by); err != nil {
		t.Fatalf("RevokeAPIToken(revoked) = %v, want nil", err)
	}

	assertSessionFound(t, s, "live", now, true)
	assertSessionFound(t, s, "expired", now, false)
	assertSessionFound(t, s, "signed-out", now, false)
	assertTokenFound(t, s, "expired", now, false)
	assertTokenFound(t, s, "revoked", now, false)
	if err := s.RevokeAPIToken(ctx, admin, "live", now, by); !errors.Is(err, storage.ErrUnknownToken) {
		t.Errorf("RevokeAPIToken(another owner, live) = %v, want %v", err, storage.ErrUnknownToken)
	}
	if got := assertTokenFound(t, s, "live", now, true); got.PrincipalID != user || got.RoleCap != storage.RoleViewer {
		t.Errorf("GetAPIToken(live) = owner %q cap %q, want owner %q cap %q", got.PrincipalID, got.RoleCap, user, storage.RoleViewer)
	}

	var zero time.Time
	undated := accessSession("undated", later)
	undated.CreatedAt = zero
	for name, call := range map[string]func() error{
		"GetAuthSession": func() error {
			_, _, err := s.GetAuthSession(ctx, identityHash("live"), zero)
			return err
		},
		"GetAPIToken": func() error {
			_, _, err := s.GetAPIToken(ctx, identityHash("live"), zero)
			return err
		},
		"RevokeAPIToken":    func() error { return s.RevokeAPIToken(ctx, user, "live", zero, by) },
		"DisablePrincipal":  func() error { return s.DisablePrincipal(ctx, user, zero, by) },
		"CreateAuthSession": func() error { return s.CreateAuthSession(ctx, undated, argonHash("first"), [sha256.Size]byte{}) },
	} {
		if err := call(); err == nil {
			t.Errorf("%s(zero time) = nil, want error", name)
		}
	}
	assertTokenFound(t, s, "live", now, true)

	assertSessionFound(t, s, "expired", identityEpoch, true)
	next := accessSession("next", later)
	next.CreatedAt = now
	if err := s.CreateAuthSession(ctx, next, argonHash("first"), identityHash("replaced")); err != nil {
		t.Fatalf("CreateAuthSession(replacing a session) = %v, want nil", err)
	}
	assertSessionFound(t, s, "replaced", now, false)
	assertSessionFound(t, s, "expired", identityEpoch, false)
	assertSessionFound(t, s, "live", now, true)

	tables := auditDump(ctx, t, s)
	if err := s.TouchAuthSession(ctx, identityHash("signed-out"), now, now); err != nil {
		t.Errorf("TouchAuthSession(deleted session) = %v, want nil", err)
	}
	if got := auditDump(ctx, t, s); !slices.Equal(got, tables) {
		t.Errorf("tables after TouchAuthSession(deleted session) = %q, want %q", got, tables)
	}
	for _, overlap := range []time.Duration{0, time.Second} {
		at := now.Add(overlap)
		if err := s.TouchAuthSession(ctx, identityHash("live"), at, at.Add(-5*time.Minute)); err != nil {
			t.Fatalf("TouchAuthSession(live, %v) = %v, want nil", at, err)
		}
	}
	if got, _, err := s.GetAuthSession(ctx, identityHash("live"), now); err != nil || !got.LastUsedAt.Equal(now) {
		t.Errorf("LastUsedAt after overlapping touches = %v, %v, want %v, nil", got.LastUsedAt, err, now)
	}

	reset := storeAccessLink(t, s, storage.PurposeReset, user, "reset-used")
	if _, err := s.ExchangeInvite(ctx, reset, argonHash("second"), now); err != nil {
		t.Fatalf("ExchangeInvite(reset) = %v, want nil", err)
	}
	assertSessionFound(t, s, "live", now, false)
	assertTokenFound(t, s, "live", now, false)
	stale := storage.APIToken{ID: "stale", PrincipalID: user, Hash: identityHash("stale")}
	if err := s.CreateAPIToken(ctx, stale, identityHash("live"), now, by); !errors.Is(err, storage.ErrSessionEnded) {
		t.Errorf("CreateAPIToken(ended session) = %v, want %v", err, storage.ErrSessionEnded)
	}
	assertTokenFound(t, s, "stale", now, false)
	fresh := storage.APIToken{ID: "fresh", PrincipalID: user, Hash: identityHash("fresh")}
	if err := s.CreateAPIToken(ctx, fresh, [sha256.Size]byte{}, now, by); err != nil {
		t.Fatalf("CreateAPIToken(fresh) = %v, want nil", err)
	}
	err := s.CreateAuthSession(ctx, accessSession("old-password", later), argonHash("first"), [sha256.Size]byte{})
	if !errors.Is(err, storage.ErrPasswordChanged) {
		t.Errorf("CreateAuthSession(old password) = %v, want %v", err, storage.ErrPasswordChanged)
	}
	if err := s.CreateAuthSession(ctx, accessSession("new", later), argonHash("second"), [sha256.Size]byte{}); err != nil {
		t.Fatalf("CreateAuthSession(new password) = %v, want nil", err)
	}
	assertSessionFound(t, s, "new", now, true)

	setDisabledAt := func(value string) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, `UPDATE principals SET disabled_at = ? WHERE id = ?`, value, user); err != nil {
			t.Fatalf("set disabled_at of %q to %q: %v", user, value, err)
		}
	}
	setDisabledAt(identityTime(now))
	assertSessionFound(t, s, "new", now, false)
	assertTokenFound(t, s, "fresh", now, false)
	setDisabledAt("")
	assertSessionFound(t, s, "new", now, true)
	assertTokenFound(t, s, "fresh", now, true)
	assertTokenFound(t, s, "live", now, false)

	unused := storeAccessLink(t, s, storage.PurposeReset, user, "reset-unused")
	if err := s.DisablePrincipal(ctx, user, now, by); err != nil {
		t.Fatalf("DisablePrincipal(%q) = %v, want nil", user, err)
	}
	assertEnded := func() {
		t.Helper()
		assertSessionFound(t, s, "new", now, false)
		assertTokenFound(t, s, "fresh", now, false)
		if _, err := s.ExchangeInvite(ctx, unused, argonHash("third"), now); !errors.Is(err, storage.ErrTokenSpent) {
			t.Errorf("ExchangeInvite(unused link) = %v, want %v", err, storage.ErrTokenSpent)
		}
	}
	assertEnded()
	if _, found, err := s.GetPassword(ctx, accessUserName); err != nil || found {
		t.Errorf("GetPassword(disabled) = found %t, %v, want found false, nil", found, err)
	}
	if got, err := s.ListRoleBindings(ctx, user); err != nil || len(got) != 0 {
		t.Errorf("ListRoleBindings(disabled) = %+v, %v, want none, nil", got, err)
	}
	err = s.CreateAuthSession(ctx, accessSession("after", later), argonHash("second"), [sha256.Size]byte{})
	if !errors.Is(err, storage.ErrUnknownPrincipal) {
		t.Errorf("CreateAuthSession(disabled) = %v, want %v", err, storage.ErrUnknownPrincipal)
	}
	err = s.CreateAPIToken(ctx, storage.APIToken{ID: "after", PrincipalID: user, Hash: identityHash("after")}, [sha256.Size]byte{}, now, by)
	if !errors.Is(err, storage.ErrUnknownPrincipal) {
		t.Errorf("CreateAPIToken(disabled) = %v, want %v", err, storage.ErrUnknownPrincipal)
	}
	got, found, err := s.GetPrincipal(ctx, user)
	if err != nil || !found || got.Name != accessUserName || got.DisabledAt.IsZero() {
		t.Errorf("GetPrincipal(disabled) = %+v, %t, %v, want name Uma and a disable time", got, found, err)
	}

	setDisabledAt("")
	assertFailures(t, s, 0, time.Time{})
	assertEnded()
}

func TestIdentityServiceAccountTokenFacts(t *testing.T) {
	t.Parallel()

	now := identityEpoch.Add(24 * time.Hour)
	hourAgo, twoHoursAgo := now.Add(-time.Hour), now.Add(-2*time.Hour)
	soon, later := now.Add(time.Second), now.Add(time.Hour)
	type token struct {
		expiresAt time.Time
		revoked   bool
	}

	for _, tt := range []struct {
		name        string
		tokens      []token
		wantActive  int
		wantNext    time.Time
		wantExpired time.Time
	}{
		{name: "no token"},
		{name: "only revoked ones, one expired first", tokens: []token{{revoked: true}, {expiresAt: later, revoked: true}, {expiresAt: hourAgo, revoked: true}}},
		{name: "only expired ones, one at the time of the read", tokens: []token{{expiresAt: twoHoursAgo}, {expiresAt: now}}, wantExpired: now},
		{name: "none that expires", tokens: []token{{}, {}}, wantActive: 2},
		{name: "none that expires beside expired ones", tokens: []token{{}, {expiresAt: hourAgo}, {expiresAt: twoHoursAgo}}, wantActive: 1, wantExpired: hourAgo},
		{name: "some that expire", tokens: []token{{}, {expiresAt: later}, {expiresAt: soon}}, wantActive: 3, wantNext: soon},
		{name: "some that expire beside an expired one", tokens: []token{{expiresAt: later}, {expiresAt: hourAgo}}, wantActive: 1, wantNext: later, wantExpired: hourAgo},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := mustOpenStore(t)
			ctx := waittest.Context(t)
			by := storage.Attribution{Actor: storage.HostPrincipalID}
			bot := storage.Principal{ID: "p-bot", Kind: storage.PrincipalService, Name: "bot"}
			if err := s.CreatePrincipal(ctx, bot, "", nil, identityEpoch, by); err != nil {
				t.Fatalf("CreatePrincipal(%q) = %v, want nil", bot.ID, err)
			}
			for i, token := range tt.tokens {
				id := strconv.Itoa(i)
				stored := storage.APIToken{ID: id, PrincipalID: bot.ID, Name: id, Prefix: "sk_", Hash: identityHash(id), ExpiresAt: token.expiresAt}
				if err := s.CreateAPIToken(ctx, stored, [sha256.Size]byte{}, identityEpoch, by); err != nil {
					t.Fatalf("CreateAPIToken(%q) = %v, want nil", id, err)
				}
				if token.revoked {
					if err := s.RevokeAPIToken(ctx, bot.ID, id, now, by); err != nil {
						t.Fatalf("RevokeAPIToken(%q) = %v, want nil", id, err)
					}
				}
				if token.expiresAt.Equal(now) {
					assertTokenFound(t, s, id, now, false)
				}
			}

			accounts, err := s.ListServiceAccounts(ctx, now)

			if err != nil || len(accounts) != 1 {
				t.Fatalf("ListServiceAccounts(%v) = %+v, %v, want one account, nil", now, accounts, err)
			}
			if got := accounts[0]; got.ActiveTokens != tt.wantActive || !got.NextTokenExpiry.Equal(tt.wantNext) || !got.LastTokenExpired.Equal(tt.wantExpired) {
				t.Errorf("ListServiceAccounts(%v) = %d active, next expiry %v, last expired %v, want %d, %v, %v",
					now, got.ActiveTokens, got.NextTokenExpiry, got.LastTokenExpired, tt.wantActive, tt.wantNext, tt.wantExpired)
			}
		})
	}
}

func TestIdentityFailedSignInCountedOnce(t *testing.T) {
	t.Parallel()

	const user = accessUserID
	s := mustOpenStore(t)
	ctx := waittest.Context(t)
	createUser(t, s, user, accessUserName)
	givePassword(t, s, user, argonHash("first"))
	assertFailures(t, s, 0, time.Time{})
	at := identityEpoch.Add(time.Minute)

	var counted [8]bool
	errs := callTogether(t, len(counted), func(i int) error {
		var err error
		counted[i], err = s.CountFailedSignIn(ctx, user, 0, at)
		return err
	})

	wins := 0
	for i, err := range errs {
		if err != nil {
			t.Errorf("CountFailedSignIn(%q, 0) call %d = %v, want nil error", user, i, err)
		}
		if counted[i] {
			wins++
		}
	}
	if wins != 1 {
		t.Errorf("CountFailedSignIn(%q, 0) counted %d of %d calls, want 1", user, wins, len(counted))
	}
	assertFailures(t, s, 1, at)

	if err := s.ClearFailedSignIns(ctx, user); err != nil {
		t.Fatalf("ClearFailedSignIns(%q) = %v, want nil", user, err)
	}
	assertFailures(t, s, 0, time.Time{})
}

func TestIdentityNamesAndLinks(t *testing.T) {
	t.Parallel()

	s := mustOpenStore(t)
	ctx := waittest.Context(t)
	create := func(id, kind, name string, identities ...storage.ExternalIdentity) error {
		p := storage.Principal{ID: id, Kind: kind, Name: name}
		return s.CreatePrincipal(ctx, p, "", identities, identityEpoch, storage.Attribution{Actor: id})
	}

	for _, tt := range []struct {
		id, kind, name string
		wantErr        error
	}{
		{"p-1", storage.PrincipalUser, "Alice", nil},
		{"p-2", storage.PrincipalUser, "alice", storage.ErrNameTaken},
		{"p-3", storage.PrincipalService, "ALICE", nil},
	} {
		if err := create(tt.id, tt.kind, tt.name); !errors.Is(err, tt.wantErr) {
			t.Errorf("CreatePrincipal(%s %q) = %v, want %v", tt.kind, tt.name, err, tt.wantErr)
		}
	}

	linked := storage.ExternalIdentity{Issuer: "https://idp.example/a", Subject: "bc"}
	ids := []string{"p-4", "p-5"}
	errs := callTogether(t, len(ids), func(i int) error {
		return create(ids[i], storage.PrincipalUser, "bob", linked)
	})
	winner, loser := 0, 1
	if errs[0] != nil {
		winner, loser = 1, 0
	}
	if errs[winner] != nil || !errors.Is(errs[loser], storage.ErrIdentityLinked) {
		t.Fatalf("simultaneous CreatePrincipal(bob) = %v, want one nil and one %v", errs, storage.ErrIdentityLinked)
	}
	got, found, err := s.GetLinkedPrincipal(ctx, linked)
	if err != nil || !found || got.ID != ids[winner] {
		t.Errorf("GetLinkedPrincipal(%+v) = %q, %t, %v, want %q", linked, got.ID, found, err, ids[winner])
	}

	joined := storage.ExternalIdentity{Issuer: "https://idp.example/ab", Subject: "c"}
	if got, found, err := s.GetLinkedPrincipal(ctx, joined); err != nil || found {
		t.Errorf("GetLinkedPrincipal(%+v) = %q, %t, %v, want not found", joined, got.ID, found, err)
	}

	if err := create("p-6", storage.PrincipalUser, "carol", storage.ExternalIdentity{Issuer: linked.Issuer}); err == nil {
		t.Errorf("CreatePrincipal(empty subject) = nil, want error")
	}
	if _, found, err := s.GetPrincipal(ctx, "p-6"); err != nil || found {
		t.Errorf("GetPrincipal(p-6) = found %t, %v, want found false, nil", found, err)
	}

	if err := create("p-7", "robot", "dave"); err == nil {
		t.Errorf("CreatePrincipal(kind robot) = nil, want error")
	}
	if _, found, err := s.GetPrincipal(ctx, "p-7"); err != nil || found {
		t.Errorf("GetPrincipal(p-7) = found %t, %v, want found false, nil", found, err)
	}
}
