package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/storage/sqlite"
	"github.com/sortie-ai/sortie/internal/waittest"
)

var accountsEpoch = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func newAdminStore(t *testing.T) *sqlite.Store {
	t.Helper()
	ctx := waittest.Context(t)
	store, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:) = %v, want nil", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("Close() = %v, want nil", err)
		}
	})
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("Migrate() = %v, want nil", err)
	}
	setup := storage.SingleUseToken{Hash: sha256.Sum256([]byte("setup")), Purpose: storage.PurposeSetup}
	if err := store.ReplaceSingleUseToken(ctx, setup, accountsEpoch, storage.Attribution{}); err != nil {
		t.Fatalf("ReplaceSingleUseToken(setup) = %v, want nil", err)
	}
	admin := storage.Principal{ID: "ada-id", Name: "ada"}
	if err := store.ExchangeSetupToken(ctx, setup.Hash, admin, libargon2Hash, accountsEpoch); err != nil {
		t.Fatalf("ExchangeSetupToken(ada) = %v, want nil", err)
	}
	return store
}

func adaPassword(t *testing.T, store *sqlite.Store) storage.Password {
	t.Helper()
	password, found, err := store.GetPassword(waittest.Context(t), "ada")
	if err != nil || !found {
		t.Fatalf("GetPassword(ada) = found %t, %v, want found, nil", found, err)
	}
	return password
}

func TestAccountsBackoff(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		failures int
		wait     time.Duration
	}{
		{"third failure", 3, time.Second},
		{"twelfth failure", 12, 5 * time.Minute},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx := waittest.Context(t)
			store := newAdminStore(t)
			for seen := range tt.failures - 1 {
				counted, err := store.CountFailedSignIn(ctx, "ada-id", seen, accountsEpoch.Add(-time.Hour))
				if err != nil || !counted {
					t.Fatalf("CountFailedSignIn(seen %d) = %t, %v, want true, nil", seen, counted, err)
				}
			}
			now := accountsEpoch
			accounts := NewAccounts(NewChain(store, store, Settings{}, nil), store, store, AccountSettings{})
			accounts.now = func() time.Time { return now }

			if _, err := accounts.SignIn(ctx, "ada", "not the password of ada", ""); !errors.Is(err, ErrSignInRefused) {
				t.Fatalf("SignIn(wrong password) = %v, want %v", err, ErrSignInRefused)
			}
			for _, since := range []time.Duration{tt.wait / 2, tt.wait - time.Millisecond} {
				now = accountsEpoch.Add(since)
				if _, err := accounts.SignIn(ctx, "ada", composedPassword, ""); !errors.Is(err, ErrSignInRefused) {
					t.Errorf("SignIn(right password, %v after failure %d) = %v, want %v", since, tt.failures, err, ErrSignInRefused)
				}
			}
			if got := adaPassword(t, store); got.Failures != tt.failures || !got.LastFailureAt.Equal(accountsEpoch) {
				t.Errorf("after tries during the wait: failures %d, last at %v, want %d, %v", got.Failures, got.LastFailureAt, tt.failures, accountsEpoch)
			}

			now = accountsEpoch.Add(tt.wait)
			if _, err := accounts.SignIn(ctx, "ada", composedPassword, ""); err != nil {
				t.Errorf("SignIn(right password, %v after failure %d) = %v, want nil", tt.wait, tt.failures, err)
			}
		})
	}
}

func TestAccountsHashingSlots(t *testing.T) {
	t.Parallel()

	store := newAdminStore(t)
	accounts := NewAccounts(NewChain(store, store, Settings{}, nil), store, store, AccountSettings{})
	for range cap(accounts.slots) {
		accounts.slots <- struct{}{}
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()

	for _, name := range []string{"ada", "nobody"} {
		if _, err := accounts.SignIn(canceled, name, composedPassword, ""); !errors.Is(err, ErrHashingBusy) {
			t.Errorf("SignIn(%q) with every slot held = %v, want %v", name, err, ErrHashingBusy)
		}
	}
	if got := adaPassword(t, store).Failures; got != 0 {
		t.Errorf("failures of ada after a try without a slot = %d, want 0", got)
	}
	if _, err := accounts.Exchange(waittest.Context(t), "made-up", "", composedPassword, ""); !errors.Is(err, ErrLinkNotValid) {
		t.Errorf("Exchange(made-up token) with every slot held = %v, want %v", err, ErrLinkNotValid)
	}
}
