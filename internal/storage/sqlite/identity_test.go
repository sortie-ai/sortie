package sqlite

import (
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/waittest"
)

var identityEpoch = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func identityHash(label string) [sha256.Size]byte {
	return sha256.Sum256([]byte(label))
}

func argonHash(label string) string {
	return "$argon2id$" + label
}

func createFirstAdministrator(t *testing.T, s *Store, id, name string) {
	t.Helper()
	ctx := waittest.Context(t)
	token := storage.SingleUseToken{Hash: identityHash("setup " + id), Purpose: storage.PurposeSetup}
	if err := s.ReplaceSingleUseToken(ctx, token, identityEpoch, storage.Attribution{}); err != nil {
		t.Fatalf("ReplaceSingleUseToken(setup) = %v, want nil", err)
	}
	admin := storage.Principal{ID: id, Name: name}
	if err := s.ExchangeSetupToken(ctx, token.Hash, admin, argonHash(id), identityEpoch); err != nil {
		t.Fatalf("ExchangeSetupToken(%q) = %v, want nil", id, err)
	}
}

func createUser(t *testing.T, s *Store, id, name string) {
	t.Helper()
	user := storage.Principal{ID: id, Kind: storage.PrincipalUser, Name: name}
	by := storage.Attribution{Actor: storage.HostPrincipalID}
	if err := s.CreatePrincipal(waittest.Context(t), user, "", nil, identityEpoch, by); err != nil {
		t.Fatalf("CreatePrincipal(%q) = %v, want nil", id, err)
	}
}

func callTogether(t *testing.T, n int, call func(i int) error) []error {
	t.Helper()
	type result struct {
		i   int
		err error
	}
	release := make(chan struct{})
	results := make(chan result, n)
	for i := range n {
		go func() {
			<-release
			results <- result{i, call(i)}
		}()
	}
	close(release)
	errs := make([]error, n)
	for range n {
		r := waittest.Receive(t, results, "a simultaneous call")
		errs[r.i] = r.err
	}
	return errs
}

func assertOneWinner(t *testing.T, call string, errs []error, refusal error) (winner int) {
	t.Helper()
	winners := 0
	for i, err := range errs {
		switch {
		case err == nil:
			winner = i
			winners++
		case !errors.Is(err, refusal):
			t.Errorf("simultaneous %s [%d] = %v, want nil or %v", call, i, err, refusal)
		}
	}
	if winners != 1 {
		t.Fatalf("simultaneous %s: %d of %d succeeded, want 1 (%v)", call, winners, len(errs), errs)
	}
	return winner
}

func assertAuthMode(t *testing.T, s *Store, want string) {
	t.Helper()
	state, err := s.GetAuthState(waittest.Context(t))
	if err != nil {
		t.Fatalf("GetAuthState() = %v, want nil error", err)
	}
	if state.Mode != want {
		t.Errorf("GetAuthState().Mode = %q, want %q", state.Mode, want)
	}
}

func TestIdentityOnlySetupCreatesTheOneFirstAdministrator(t *testing.T) {
	t.Parallel()

	ctx := waittest.Context(t)
	s := mustOpenStore(t)
	host := storage.Attribution{Actor: storage.HostPrincipalID}
	service := storage.Principal{ID: "ci-id", Kind: storage.PrincipalService, Name: "ci"}
	if err := s.CreatePrincipal(ctx, service, "", nil, identityEpoch, host); err != nil {
		t.Fatalf("CreatePrincipal(ci) = %v, want nil", err)
	}
	createUser(t, s, "taken-id", "taken")

	binding := storage.RoleBinding{PrincipalID: service.ID, ScopeID: storage.RootScopeID, Role: storage.RoleAdmin}
	if err := s.SaveRoleBinding(ctx, binding, identityEpoch, host); !errors.Is(err, storage.ErrSetupRequired) {
		t.Errorf("SaveRoleBinding(ci, admin) before setup = %v, want %v", err, storage.ErrSetupRequired)
	}

	setupToken := func(label string, expiresAt time.Time, by storage.Attribution) storage.SingleUseToken {
		t.Helper()
		token := storage.SingleUseToken{Hash: identityHash(label), Purpose: storage.PurposeSetup, ExpiresAt: expiresAt}
		if err := s.ReplaceSingleUseToken(ctx, token, identityEpoch, by); err != nil {
			t.Fatalf("ReplaceSingleUseToken(%q) = %v, want nil", label, err)
		}
		return token
	}
	assertRefused := func(label string, token storage.SingleUseToken) {
		t.Helper()
		if _, found, err := s.GetSingleUseToken(ctx, token.Hash, identityEpoch); err != nil || found {
			t.Errorf("GetSingleUseToken(%s) = found %t, %v, want found false, nil", label, found, err)
		}
		eve := storage.Principal{ID: "eve-id", Name: "eve"}
		if err := s.ExchangeSetupToken(ctx, token.Hash, eve, argonHash("eve"), identityEpoch); !errors.Is(err, storage.ErrTokenSpent) {
			t.Errorf("ExchangeSetupToken(%s) = %v, want %v", label, err, storage.ErrTokenSpent)
		}
	}
	byStart := setupToken("start", time.Time{}, storage.Attribution{})
	byLink := setupToken("link", time.Time{}, host)
	assertRefused("start token replaced by setup-link", byStart)
	expired := setupToken("expired", identityEpoch, storage.Attribution{})
	assertRefused("setup-link token replaced by a start", byLink)
	assertRefused("expiry equal to now", expired)
	token := setupToken("setup", identityEpoch.Add(time.Microsecond), host)
	got, found, err := s.GetSingleUseToken(ctx, token.Hash, identityEpoch)
	if err != nil || !found || got.Purpose != storage.PurposeSetup || !got.ExpiresAt.Equal(token.ExpiresAt) {
		t.Errorf("GetSingleUseToken(current) = %+v, %t, %v, want %+v, true, nil", got, found, err, token)
	}
	clash := storage.Principal{ID: "clash-id", Name: "TAKEN"}
	if err := s.ExchangeSetupToken(ctx, token.Hash, clash, argonHash("clash"), identityEpoch); !errors.Is(err, storage.ErrNameTaken) {
		t.Errorf("ExchangeSetupToken(name %q) = %v, want %v", clash.Name, err, storage.ErrNameTaken)
	}
	plain := storage.Principal{ID: "plain-id", Name: "plain"}
	if err := s.ExchangeSetupToken(ctx, token.Hash, plain, "hunter2", identityEpoch); err == nil {
		t.Errorf("ExchangeSetupToken(plain-text password hash) = nil, want error")
	}
	for _, id := range []string{"", storage.HostPrincipalID} {
		admin := storage.Principal{ID: id, Name: "eve"}
		if err := s.ExchangeSetupToken(ctx, token.Hash, admin, argonHash("eve"), identityEpoch); err == nil {
			t.Fatalf("ExchangeSetupToken(ID %q) = nil, want error", id)
		}
	}
	assertAuthMode(t, s, storage.AuthModeOff)

	admins := []storage.Principal{{ID: "a-id", Name: "alice"}, {ID: "b-id", Name: "bob"}}
	errs := callTogether(t, len(admins), func(i int) error {
		return s.ExchangeSetupToken(ctx, token.Hash, admins[i], argonHash(admins[i].ID), identityEpoch)
	})

	assertOneWinner(t, "ExchangeSetupToken", errs, storage.ErrTokenSpent)
	assertAuthMode(t, s, storage.AuthModeOn)
	next := storage.SingleUseToken{Hash: identityHash("setup again"), Purpose: storage.PurposeSetup}
	if err := s.ReplaceSingleUseToken(ctx, next, identityEpoch, host); !errors.Is(err, storage.ErrSetupComplete) {
		t.Errorf("ReplaceSingleUseToken(setup) after setup = %v, want %v", err, storage.ErrSetupComplete)
	}
	// Only a direct write leaves an unused setup token beside an administrator.
	if _, err := s.db.ExecContext(ctx, `UPDATE single_use_tokens SET used_at = ''`); err != nil {
		t.Fatalf("clear used_at = %v, want nil", err)
	}
	assertRefused("unused token beside an administrator", token)
}

func TestIdentityLastAdministratorCannotBeRemoved(t *testing.T) {
	t.Parallel()

	ctx := waittest.Context(t)
	s := mustOpenStore(t)
	host := storage.Attribution{Actor: storage.HostPrincipalID}
	bind := func(id, role string) error {
		b := storage.RoleBinding{PrincipalID: id, ScopeID: storage.RootScopeID, Role: role}
		return s.SaveRoleBinding(ctx, b, identityEpoch, host)
	}
	disable := func(id string) error {
		return s.DisablePrincipal(ctx, id, identityEpoch, host)
	}
	createFirstAdministrator(t, s, "a-id", "alice")
	createUser(t, s, "b-id", "bob")
	if err := bind("b-id", storage.RoleAdmin); err != nil {
		t.Fatalf("SaveRoleBinding(b-id, admin) = %v, want nil", err)
	}
	if err := disable("b-id"); err != nil {
		t.Fatalf("DisablePrincipal(b-id) = %v, want nil", err)
	}

	removals := []struct {
		name   string
		remove func() error
	}{
		{"demote", func() error { return bind("a-id", storage.RoleOperator) }},
		{"delete binding", func() error {
			return s.DeleteRoleBinding(ctx, "a-id", storage.RootScopeID, identityEpoch, host)
		}},
		{"disable", func() error { return disable("a-id") }},
	}
	for _, tt := range removals {
		if err := tt.remove(); !errors.Is(err, storage.ErrLastAdministrator) {
			t.Errorf("%s of the only enabled administrator = %v, want %v", tt.name, err, storage.ErrLastAdministrator)
		}
	}

	createUser(t, s, "c-id", "carol")
	if err := bind("c-id", storage.RoleAdmin); err != nil {
		t.Fatalf("SaveRoleBinding(c-id, admin) = %v, want nil", err)
	}
	givePassword(t, s, "c-id", argonHash("carol"))
	ids := []string{"a-id", "c-id"}
	errs := callTogether(t, len(ids), func(i int) error { return disable(ids[i]) })

	winner := assertOneWinner(t, "DisablePrincipal", errs, storage.ErrLastAdministrator)
	for i, id := range ids {
		p, found, err := s.GetPrincipal(ctx, id)
		if err != nil || !found {
			t.Fatalf("GetPrincipal(%q) = found %t, %v, want found", id, found, err)
		}
		if disabled := !p.DisabledAt.IsZero(); disabled != (i == winner) {
			t.Errorf("GetPrincipal(%q) disabled = %t, want %t", id, disabled, i == winner)
		}
	}
}

func TestIdentityLastAdministratorWithPasswordNeedsASuccessor(t *testing.T) {
	t.Parallel()

	open := func(t *testing.T) *Store {
		t.Helper()
		ctx := waittest.Context(t)
		s := mustOpenStore(t)
		host := storage.Attribution{Actor: storage.HostPrincipalID}
		createFirstAdministrator(t, s, "a-id", "alice")
		createUser(t, s, "i-id", "ivan")
		for _, id := range []string{"h-id", "d-id"} {
			account := storage.Principal{ID: id, Kind: storage.PrincipalService, Name: id, Declared: id == "d-id"}
			if err := s.CreatePrincipal(ctx, account, "", nil, identityEpoch, host); err != nil {
				t.Fatalf("CreatePrincipal(%q) = %v, want nil", id, err)
			}
		}
		for _, id := range []string{"i-id", "h-id", "d-id"} {
			b := storage.RoleBinding{PrincipalID: id, ScopeID: storage.RootScopeID, Role: storage.RoleAdmin, Declared: id == "d-id"}
			if err := s.SaveRoleBinding(ctx, b, identityEpoch, host); err != nil {
				t.Fatalf("SaveRoleBinding(%q, admin) = %v, want nil", id, err)
			}
		}
		return s
	}

	removals := []struct {
		name   string
		remove func(t *testing.T, s *Store, by storage.Attribution) error
	}{
		{"demote", func(t *testing.T, s *Store, by storage.Attribution) error {
			b := storage.RoleBinding{PrincipalID: "a-id", ScopeID: storage.RootScopeID, Role: storage.RoleOperator}
			return s.SaveRoleBinding(waittest.Context(t), b, identityEpoch, by)
		}},
		{"delete binding", func(t *testing.T, s *Store, by storage.Attribution) error {
			return s.DeleteRoleBinding(waittest.Context(t), "a-id", storage.RootScopeID, identityEpoch, by)
		}},
		{"disable", func(t *testing.T, s *Store, by storage.Attribution) error {
			return s.DisablePrincipal(waittest.Context(t), "a-id", identityEpoch, by)
		}},
	}
	for _, tt := range removals {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := open(t)
			for _, actor := range []string{"a-id", "h-id", storage.HostPrincipalID} {
				err := tt.remove(t, s, storage.Attribution{Actor: actor})
				if !errors.Is(err, storage.ErrLastPasswordAdministrator) {
					t.Errorf("%s of a-id by %q = %v, want %v", tt.name, actor, err, storage.ErrLastPasswordAdministrator)
				}
			}
			if err := tt.remove(t, s, storage.Attribution{Actor: "d-id"}); err != nil {
				t.Errorf("%s of a-id by the declared %q = %v, want nil", tt.name, "d-id", err)
			}
		})
	}

	t.Run("two with a password disable each other", func(t *testing.T) {
		t.Parallel()

		ctx := waittest.Context(t)
		s := open(t)
		givePassword(t, s, "i-id", argonHash("ivan"))
		ids := []string{"a-id", "i-id"}
		errs := callTogether(t, len(ids), func(i int) error {
			return s.DisablePrincipal(ctx, ids[i], identityEpoch, storage.Attribution{Actor: ids[1-i]})
		})

		kept := ids[1-assertOneWinner(t, "DisablePrincipal", errs, storage.ErrLastPasswordAdministrator)]
		if p, found, err := s.GetPrincipal(ctx, kept); err != nil || !found || !p.DisabledAt.IsZero() {
			t.Errorf("GetPrincipal(%q) = %+v, %t, %v, want it enabled", kept, p, found, err)
		}
	})
}

func TestIdentityLinkWorksOnce(t *testing.T) {
	t.Parallel()

	ctx := waittest.Context(t)
	s := mustOpenStore(t)
	createFirstAdministrator(t, s, "a-id", "alice")
	createUser(t, s, "u-id", "uma")
	exchangeAt := identityEpoch.Add(time.Minute)
	store := func(label, purpose string, expiresAt time.Time) [sha256.Size]byte {
		t.Helper()
		token := storage.SingleUseToken{Hash: identityHash(label), Purpose: purpose, PrincipalID: "u-id", ExpiresAt: expiresAt}
		if err := s.ReplaceSingleUseToken(ctx, token, identityEpoch, storage.Attribution{Actor: "a-id"}); err != nil {
			t.Fatalf("ReplaceSingleUseToken(%q) = %v, want nil", label, err)
		}
		return token.Hash
	}
	exchange := func(hash [sha256.Size]byte) (string, error) {
		return s.ExchangeInvite(ctx, hash, argonHash("new"), exchangeAt)
	}
	later := exchangeAt.Add(time.Hour)

	invite := store("invite", storage.PurposeInvite, later)
	ids := make([]string, 8)
	errs := callTogether(t, len(ids), func(i int) (err error) {
		ids[i], err = exchange(invite)
		return err
	})

	if winner := assertOneWinner(t, "ExchangeInvite", errs, storage.ErrTokenSpent); ids[winner] != "u-id" {
		t.Errorf("ExchangeInvite(invite) = %q, want %q", ids[winner], "u-id")
	}

	expired := store("expired", storage.PurposeInvite, exchangeAt)
	if _, err := exchange(expired); !errors.Is(err, storage.ErrTokenSpent) {
		t.Errorf("ExchangeInvite(expiry equal to now) = %v, want %v", err, storage.ErrTokenSpent)
	}

	first := store("first reset", storage.PurposeReset, later)
	second := store("second reset", storage.PurposeReset, later)
	if _, err := exchange(first); !errors.Is(err, storage.ErrTokenSpent) {
		t.Errorf("ExchangeInvite(replaced reset) = %v, want %v", err, storage.ErrTokenSpent)
	}
	if id, err := exchange(second); err != nil || id != "u-id" {
		t.Errorf("ExchangeInvite(current reset) = %q, %v, want %q, nil", id, err, "u-id")
	}
}
