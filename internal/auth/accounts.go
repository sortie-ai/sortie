package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/sortie-ai/sortie/internal/storage"
)

const (
	hashingSlots    = 2
	hashingWait     = 5 * time.Second
	sessionLifetime = 7 * 24 * time.Hour
	linkLifetime    = 24 * time.Hour
)

// AccountStore is what [Accounts] keeps users, passwords, sessions, and links
// in.
type AccountStore interface {
	storage.IdentityStore
	storage.PasswordStore
	storage.AuthSessionStore
	storage.SingleUseTokenStore
}

// User is a person who can hold a password.
type User struct {
	ID       string
	Name     string
	Role     Role // zero when the user holds none
	Disabled bool
}

// Link is a single-use link with which a user sets a password.
type Link struct {
	URL       string    // an invite or a reset is a path alone when no public URL is set
	ExpiresAt time.Time // zero for a setup link that has no time limit
}

// SetupFile is where the setup token lies for whoever controls the host.
type SetupFile interface {
	WriteSetupFile(token string) error
	RemoveSetupFile() error // nil when there is none
	SetupFilePath() string
}

// AccountSettings is what the process contributes to [Accounts].
type AccountSettings struct {
	PublicURL   string
	ListenerURL string // empty without a TCP listener
	HostSocket  bool
	SetupFile   SetupFile    // nil keeps no file
	Logger      *slog.Logger // nil means slog.Default
}

// Errors of [Accounts].
var (
	ErrSignInRefused     = errors.New("sign-in refused")
	ErrLinkNotValid      = errors.New("link is not valid")
	ErrHashingBusy       = errors.New("too many passwords are being hashed")
	ErrSessionNotStarted = errors.New("password is set but the session was not started")

	ErrRole              = errors.New("unknown role")
	ErrUserNotFound      = errors.New("unknown user")
	ErrUserDisabled      = errors.New("user is disabled")
	ErrUserName          = storage.ErrPrincipalName
	ErrUserNameTaken     = storage.ErrNameTaken
	ErrLastAdministrator = storage.ErrLastAdministrator

	ErrUnexpectedName        = errors.New("link takes no user name")
	ErrSetupRequired         = storage.ErrSetupRequired
	ErrSetupComplete         = storage.ErrSetupComplete
	ErrDeclaredAdministrator = storage.ErrDeclaredAdministrator
)

// Accounts signs people in and administers users. It is safe for concurrent
// use.
type Accounts struct {
	reads    AccountStore
	writes   AccountStore
	settings AccountSettings
	slots    chan struct{}
	now      func() time.Time
}

// NewAccounts returns the identity operations over reads, which must see every
// committed write, and writes.
func NewAccounts(reads, writes AccountStore, settings AccountSettings) *Accounts {
	if settings.Logger == nil {
		settings.Logger = slog.Default()
	}
	return &Accounts{
		reads:    reads,
		writes:   writes,
		settings: settings,
		slots:    make(chan struct{}, hashingSlots),
		now:      time.Now,
	}
}

// SignIn starts a session for the user of that name and ends previousSession.
// It returns ErrSignInRefused, ErrHashingBusy, or a store error.
func (a *Accounts) SignIn(ctx context.Context, name, password, previousSession string) (sessionID string, err error) {
	account, matches, err := a.checkPassword(ctx, name, password)
	if err != nil {
		return "", err
	}
	if !matches {
		return "", ErrSignInRefused
	}

	if err := a.writes.ClearFailedSignIns(ctx, account.PrincipalID); err != nil {
		return "", fmt.Errorf("sign in: %w", err)
	}
	sessionID, err = a.startSession(ctx, account.PrincipalID, account.Hash, previousSession)
	// A disable or a reset came in after the password was read.
	if errors.Is(err, storage.ErrUnknownPrincipal) || errors.Is(err, storage.ErrPasswordChanged) {
		return "", ErrSignInRefused
	}
	if err != nil {
		return "", fmt.Errorf("sign in: %w", err)
	}
	return sessionID, nil
}

// checkPassword computes exactly one hash whether or not name has an account,
// so that the time taken does not tell the two apart.
func (a *Accounts) checkPassword(ctx context.Context, name, password string) (account storage.Password, matches bool, err error) {
	// The slot comes first, so that a try that gets none is not counted.
	release, err := a.takeSlot(ctx)
	if err != nil {
		return storage.Password{}, false, err
	}
	defer release()

	account, found, err := a.claimTry(ctx, name)
	if err != nil {
		return storage.Password{}, false, fmt.Errorf("sign in: %w", err)
	}
	encoded := decoyHash
	if found {
		encoded = account.Hash
	}
	matches, err = verifyPassword(encoded, password)
	if err != nil {
		return storage.Password{}, false, fmt.Errorf("sign in principal %q: %w", account.PrincipalID, err)
	}
	return account, found && matches, nil
}

// claimTry counts a failure before the password is checked, so that guesses
// sent at once cannot share a count. found is false for an unknown name and for
// an account in back-off.
func (a *Accounts) claimTry(ctx context.Context, name string) (account storage.Password, found bool, err error) {
	for {
		account, found, err = a.reads.GetPassword(ctx, name)
		if err != nil || !found {
			return storage.Password{}, false, err
		}
		now := a.now()
		// A last failure in the future means that the clock stepped back.
		if since := now.Sub(account.LastFailureAt); since >= 0 && since < backoffWait(account.Failures) {
			return storage.Password{}, false, nil
		}
		counted, err := a.writes.CountFailedSignIn(ctx, account.PrincipalID, account.Failures, now)
		if err != nil {
			return storage.Password{}, false, err
		}
		if counted {
			return account, true, nil
		}
	}
}

func backoffWait(failuresInRow int) time.Duration {
	switch {
	case failuresInRow < 3:
		return 0
	case failuresInRow < 12:
		return time.Second << (failuresInRow - 3)
	default:
		return 5 * time.Minute
	}
}

func (a *Accounts) takeSlot(ctx context.Context) (release func(), err error) {
	timeout := time.NewTimer(hashingWait)
	defer timeout.Stop()

	select {
	case a.slots <- struct{}{}:
		return func() { <-a.slots }, nil
	case <-timeout.C:
	case <-ctx.Done():
	}
	return nil, ErrHashingBusy
}

// Exchange spends a setup token, an invite, or a reset, sets the password, and
// starts a session in place of previousSession. A setup token creates the first
// administrator under name, and the other links take no name. It returns
// ErrLinkNotValid, ErrUserName, ErrUserNameTaken, ErrUnexpectedName,
// ErrPasswordLength, ErrHashingBusy, ErrSessionNotStarted, or a store error.
// After ErrSessionNotStarted the password is set and the link is spent.
func (a *Accounts) Exchange(ctx context.Context, token, name, password, previousSession string) (sessionID string, err error) {
	tokenHash := sha256.Sum256([]byte(token))
	// Looked up first, so that a made-up token costs no hash and no slot.
	stored, found, err := a.reads.GetSingleUseToken(ctx, tokenHash, a.now())
	if err != nil {
		return "", fmt.Errorf("exchange link: %w", err)
	}
	if !found {
		return "", ErrLinkNotValid
	}
	isSetup := stored.Purpose == storage.PurposeSetup
	if err := checkExchangeName(name, isSetup); err != nil {
		return "", err
	}
	if err := checkNewPassword(password); err != nil {
		return "", err
	}
	encoded, err := a.hashInSlot(ctx, password)
	if err != nil {
		return "", err
	}

	var userID string
	if isSetup {
		userID, err = a.createFirstAdministrator(ctx, tokenHash, name, encoded)
	} else {
		userID, err = a.writes.ExchangeInvite(ctx, tokenHash, encoded, a.now())
	}
	if errors.Is(err, storage.ErrTokenSpent) {
		return "", ErrLinkNotValid
	}
	if err != nil {
		return "", fmt.Errorf("exchange link: %w", err)
	}
	sessionID, err = a.startSession(ctx, userID, encoded, previousSession)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrSessionNotStarted, err)
	}
	return sessionID, nil
}

func checkExchangeName(name string, isSetup bool) error {
	if isSetup {
		_, err := storage.PrincipalNameKey(name)
		return err
	}
	if name != "" {
		return ErrUnexpectedName
	}
	return nil
}

func (a *Accounts) createFirstAdministrator(ctx context.Context, tokenHash [sha256.Size]byte, name, passwordHash string) (userID string, err error) {
	admin := storage.Principal{ID: rand.Text(), Kind: storage.PrincipalUser, Name: name}
	if err := a.writes.ExchangeSetupToken(ctx, tokenHash, admin, passwordHash, a.now()); err != nil {
		return "", err
	}
	a.removeSetupFile(ctx)
	return admin.ID, nil
}

func (a *Accounts) hashInSlot(ctx context.Context, password string) (string, error) {
	release, err := a.takeSlot(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	return hashPassword(password), nil
}

func (a *Accounts) startSession(ctx context.Context, principalID, passwordHash, previousSession string) (string, error) {
	sessionID := rand.Text()
	now := a.now()
	session := storage.AuthSession{
		IDHash:      sha256.Sum256([]byte(sessionID)),
		PrincipalID: principalID,
		Method:      methodPassword,
		CreatedAt:   now,
		LastUsedAt:  now,
		ExpiresAt:   now.Add(sessionLifetime),
	}
	err := a.writes.CreateAuthSession(ctx, session, passwordHash, sha256.Sum256([]byte(previousSession)))
	if err != nil {
		return "", err
	}
	return sessionID, nil
}

// SignOut ends the session with that identifier in the name of by. An unknown
// session is a no-op.
func (a *Accounts) SignOut(ctx context.Context, by Principal, sessionID string) error {
	err := a.writes.DeleteAuthSession(ctx, sha256.Sum256([]byte(sessionID)), a.now(), attributionOf(by))
	if err != nil {
		return fmt.Errorf("sign out: %w", err)
	}
	return nil
}

// Users returns every user, disabled ones included, ordered by name without
// regard to letter case.
func (a *Accounts) Users(ctx context.Context) ([]User, error) {
	stored, err := a.reads.ListUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	users := make([]User, len(stored))
	for i, u := range stored {
		role, _ := ParseRole(u.Role)
		users[i] = User{ID: u.ID, Name: u.Name, Role: role, Disabled: !u.DisabledAt.IsZero()}
	}
	return users, nil
}

// CreateUser stores a user without a password. It returns ErrRole,
// ErrUserName, ErrUserNameTaken, ErrSetupRequired, or a store error.
func (a *Accounts) CreateUser(ctx context.Context, by Principal, name, role string) (User, error) {
	parsed, ok := ParseRole(role)
	if !ok {
		return User{}, ErrRole
	}
	p := storage.Principal{ID: rand.Text(), Kind: storage.PrincipalUser, Name: name}
	if err := a.writes.CreatePrincipal(ctx, p, role, nil, a.now(), attributionOf(by)); err != nil {
		return User{}, fmt.Errorf("create user: %w", err)
	}
	return User{ID: p.ID, Name: p.Name, Role: parsed}, nil
}

// ChangeRole gives the user that role. It returns ErrRole, ErrUserNotFound,
// ErrUserDisabled, ErrLastAdministrator, ErrSetupRequired, or a store error.
func (a *Accounts) ChangeRole(ctx context.Context, by Principal, userID, role string) error {
	if _, ok := ParseRole(role); !ok {
		return ErrRole
	}
	if err := a.requireEnabledUser(ctx, userID); err != nil {
		return err
	}
	binding := storage.RoleBinding{PrincipalID: userID, ScopeID: storage.RootScopeID, Role: role}
	err := a.writes.SaveRoleBinding(ctx, binding, a.now(), attributionOf(by))
	// The user was disabled after it was read.
	if errors.Is(err, storage.ErrUnknownPrincipal) {
		return ErrUserDisabled
	}
	if err != nil {
		return fmt.Errorf("change role: %w", err)
	}
	return nil
}

// DisableUser ends the user's sessions and links for good. Disabling twice is
// a no-op. It returns ErrUserNotFound, ErrLastAdministrator, or a store error.
func (a *Accounts) DisableUser(ctx context.Context, by Principal, userID string) error {
	if _, err := a.findUser(ctx, userID); err != nil {
		return err
	}
	if err := a.writes.DisablePrincipal(ctx, userID, a.now(), attributionOf(by)); err != nil {
		return fmt.Errorf("disable user: %w", err)
	}
	return nil
}

// Invite issues a link that replaces the user's unused one. It returns
// ErrUserNotFound, ErrUserDisabled, or a store error.
func (a *Accounts) Invite(ctx context.Context, by Principal, userID string) (Link, error) {
	return a.issueLink(ctx, by, userID, storage.PurposeInvite, "/ui/invite#")
}

// Reset is Invite for a user whose password is to be replaced. The old
// password and the sessions last until the link is used.
func (a *Accounts) Reset(ctx context.Context, by Principal, userID string) (Link, error) {
	return a.issueLink(ctx, by, userID, storage.PurposeReset, "/ui/reset#")
}

func (a *Accounts) issueLink(ctx context.Context, by Principal, userID, purpose, path string) (Link, error) {
	if err := a.requireEnabledUser(ctx, userID); err != nil {
		return Link{}, err
	}
	token := rand.Text()
	now := a.now()
	stored := storage.SingleUseToken{
		Hash:        sha256.Sum256([]byte(token)),
		Purpose:     purpose,
		PrincipalID: userID,
		ExpiresAt:   now.Add(linkLifetime).UTC(),
	}
	err := a.writes.ReplaceSingleUseToken(ctx, stored, now, attributionOf(by))
	// The user was disabled after it was read.
	if errors.Is(err, storage.ErrUnknownPrincipal) {
		return Link{}, ErrUserDisabled
	}
	if err != nil {
		return Link{}, fmt.Errorf("issue link: %w", err)
	}
	return Link{URL: a.settings.PublicURL + path + token, ExpiresAt: stored.ExpiresAt}, nil
}

// findUser returns ErrUserNotFound for a service account too, because the store
// checks no kind when it saves a binding or disables a principal.
func (a *Accounts) findUser(ctx context.Context, userID string) (storage.Principal, error) {
	p, found, err := a.reads.GetPrincipal(ctx, userID)
	if err != nil {
		return storage.Principal{}, fmt.Errorf("read user: %w", err)
	}
	if !found || p.Kind != storage.PrincipalUser {
		return storage.Principal{}, ErrUserNotFound
	}
	return p, nil
}

func (a *Accounts) requireEnabledUser(ctx context.Context, userID string) error {
	p, err := a.findUser(ctx, userID)
	if err != nil {
		return err
	}
	if !p.DisabledAt.IsZero() {
		return ErrUserDisabled
	}
	return nil
}

func attributionOf(by Principal) storage.Attribution {
	return storage.Attribution{Actor: by.ID}
}
