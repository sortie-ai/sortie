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

// AccountStore is what [Accounts] keeps users, service accounts, passwords,
// sessions, links, and API tokens in.
type AccountStore interface {
	storage.IdentityStore
	storage.PasswordStore
	storage.AuthSessionStore
	storage.SingleUseTokenStore
	storage.APITokenStore
}

// User is a person who can hold a password.
type User struct {
	ID       string
	Name     string
	Role     Role // zero when the user holds none
	Disabled bool
	Joined   bool // has had a way to sign in
}

// ServiceAccount is a principal that calls with API tokens and holds no
// password.
type ServiceAccount struct {
	ID               string
	Name             string
	Role             Role // zero when the account holds none
	Disabled         bool
	LastUsedAt       time.Time // of any of its tokens, zero until the first use
	Declared         bool      // the access declaration has named it
	ActiveTokens     int       // neither revoked nor expired
	NextTokenExpiry  time.Time // zero when no active token expires
	LastTokenExpired time.Time // zero when no unrevoked token has expired
}

// APIToken describes an API token without its secret.
type APIToken struct {
	ID         string
	Name       string
	RoleCap    Role      // zero for no cap
	CreatedAt  time.Time // zero when it is not known
	ExpiresAt  time.Time // zero when the token does not expire
	LastUsedAt time.Time // zero until the first use
	RevokedAt  time.Time // zero while the token is not revoked
	Declared   bool      // the access declaration has named it
}

// TokenOwner says whose API tokens a call is about. Build it with
// [ServiceAccountOwner], [UserOwner], or [SessionOwner].
type TokenOwner struct {
	kind    principalKind
	id      string
	session [sha256.Size]byte // zero when another principal asks
}

// ServiceAccountOwner returns the service account as the owner of tokens.
func ServiceAccountOwner(accountID string) TokenOwner {
	return TokenOwner{kind: serviceAccountKind, id: accountID}
}

// UserOwner returns the user as the owner of tokens, for a call in which
// another principal asks.
func UserOwner(userID string) TokenOwner {
	return TokenOwner{kind: userKind, id: userID}
}

// SessionOwner returns the signed-in user as the owner of tokens, for a call
// that the user makes in the session with that identifier.
func SessionOwner(signedIn Principal, sessionID string) TokenOwner {
	owner := UserOwner(signedIn.ID)
	owner.session = sha256.Sum256([]byte(sessionID))
	return owner
}

// APITokenRequest is what the caller chooses about a new API token.
type APITokenRequest struct {
	Name      string
	Role      *string // nil for no cap
	ExpiresAt *string // RFC 3339, nil for no expiry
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

	ErrLastPasswordAdministrator = storage.ErrLastPasswordAdministrator

	ErrUnexpectedName        = errors.New("link takes no user name")
	ErrSetupRequired         = storage.ErrSetupRequired
	ErrSetupComplete         = storage.ErrSetupComplete
	ErrDeclaredAdministrator = storage.ErrDeclaredAdministrator

	// The name errors wrap no storage error, so that they never match the ones
	// for users.
	ErrServiceAccountName      = errors.New("service account name breaks the name rule")
	ErrServiceAccountNameTaken = errors.New("service account name is taken")
	ErrServiceAccountNotFound  = errors.New("unknown service account")
	ErrServiceAccountDisabled  = errors.New("service account is disabled")
	ErrDeclaredServiceAccount  = errors.New("service account is managed by the access declaration")

	ErrTokenName     = errors.New("token name breaks the name rule")
	ErrTokenExpiry   = errors.New("token expiry is not a time in the future")
	ErrTokenNotFound = storage.ErrUnknownToken
	ErrTokenRole     = errors.New("token role is above the role of its user")
	ErrSessionEnded  = storage.ErrSessionEnded
)

// RefusedPasswordError refuses the password of an exchange and names the user
// of the link, which stays usable.
type RefusedPasswordError struct{ UserName string }

// Error leaves the name out, so that logging the error cannot record it.
func (e *RefusedPasswordError) Error() string { return ErrPasswordLength.Error() }

// Unwrap returns [ErrPasswordLength].
func (e *RefusedPasswordError) Unwrap() error { return ErrPasswordLength }

type principalKind struct {
	stored      string
	noun        string
	tokenPrefix string
	capsAtRole  bool // refuses a token role above the role of the owner
	notFound    error
	disabled    error
}

var (
	userKind = principalKind{
		stored:      storage.PrincipalUser,
		noun:        "user",
		tokenPrefix: PersonalTokenPrefix,
		capsAtRole:  true,
		notFound:    ErrUserNotFound,
		disabled:    ErrUserDisabled,
	}
	serviceAccountKind = principalKind{
		stored:      storage.PrincipalService,
		noun:        "service account",
		tokenPrefix: APITokenPrefix,
		notFound:    ErrServiceAccountNotFound,
		disabled:    ErrServiceAccountDisabled,
	}
)

// Accounts signs people in and administers users, service accounts, and their
// API tokens. It is safe for concurrent use.
type Accounts struct {
	chain    *Chain
	reads    AccountStore
	writes   AccountStore
	settings AccountSettings
	slots    chan struct{}
	now      func() time.Time
}

// NewAccounts returns the identity operations over reads, which must see every
// committed write, and writes. chain is the one that resolves the callers, and
// a nil one is a programming error.
func NewAccounts(chain *Chain, reads, writes AccountStore, settings AccountSettings) *Accounts {
	if settings.Logger == nil {
		settings.Logger = slog.Default()
	}
	return &Accounts{
		chain:    chain,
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
// ErrPasswordLength, which for an invite or a reset is a
// *[RefusedPasswordError], ErrHashingBusy, ErrSessionNotStarted, or a store
// error. After ErrSessionNotStarted the password is set and the link is spent.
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
		if isSetup {
			return "", err
		}
		return "", a.refuseLinkPassword(ctx, stored.PrincipalID)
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

func (a *Accounts) refuseLinkPassword(ctx context.Context, userID string) error {
	user, err := a.findPrincipal(ctx, userKind, userID)
	if err != nil {
		return fmt.Errorf("exchange link: %w", err)
	}
	return &RefusedPasswordError{UserName: user.Name}
}

// UserName returns the name of a principal that is a user, and an empty string
// for any other.
func (a *Accounts) UserName(ctx context.Context, p Principal) (string, error) {
	if p.ID == "" || p.ID == storage.NetworkPrincipalID || p.ID == storage.HostPrincipalID {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, decisionTimeout)
	defer cancel()

	stored, found, err := a.reads.GetPrincipal(ctx, p.ID)
	if err != nil {
		return "", fmt.Errorf("read user name: %w", err)
	}
	if !found || stored.Kind != storage.PrincipalUser {
		return "", nil
	}
	return stored.Name, nil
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
	a.chain.forgetStartState()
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
		users[i] = User{ID: u.ID, Name: u.Name, Role: role, Disabled: !u.DisabledAt.IsZero(), Joined: u.HasPassword}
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
	id, err := a.createPrincipal(ctx, by, userKind, name, parsed)
	if err != nil {
		return User{}, fmt.Errorf("create user: %w", err)
	}
	return User{ID: id, Name: name, Role: parsed}, nil
}

// ChangeRole gives the user that role. It returns ErrRole, ErrUserNotFound,
// ErrUserDisabled, ErrLastAdministrator, ErrLastPasswordAdministrator,
// ErrSetupRequired, or a store error.
func (a *Accounts) ChangeRole(ctx context.Context, by Principal, userID, role string) error {
	return a.changeRole(ctx, by, userKind, userID, role)
}

// DisableUser ends the user's sessions, links, and API tokens for good.
// Disabling twice is a no-op. It returns ErrUserNotFound, ErrLastAdministrator,
// ErrLastPasswordAdministrator, or a store error.
func (a *Accounts) DisableUser(ctx context.Context, by Principal, userID string) error {
	return a.disable(ctx, by, userKind, userID)
}

// ServiceAccounts returns every service account, disabled ones included,
// ordered by name without regard to letter case.
func (a *Accounts) ServiceAccounts(ctx context.Context) ([]ServiceAccount, error) {
	stored, err := a.reads.ListServiceAccounts(ctx, a.now())
	if err != nil {
		return nil, fmt.Errorf("list service accounts: %w", err)
	}
	accounts := make([]ServiceAccount, len(stored))
	for i, s := range stored {
		role, _ := ParseRole(s.Role)
		accounts[i] = ServiceAccount{
			ID:               s.ID,
			Name:             s.Name,
			Role:             role,
			Disabled:         !s.DisabledAt.IsZero(),
			LastUsedAt:       s.LastUsedAt,
			Declared:         s.Declared,
			ActiveTokens:     s.ActiveTokens,
			NextTokenExpiry:  s.NextTokenExpiry,
			LastTokenExpired: s.LastTokenExpired,
		}
	}
	return accounts, nil
}

// CreateServiceAccount stores a service account without a token. It returns
// ErrRole, ErrServiceAccountName, ErrServiceAccountNameTaken,
// ErrSetupRequired, or a store error.
func (a *Accounts) CreateServiceAccount(ctx context.Context, by Principal, name, role string) (ServiceAccount, error) {
	parsed, ok := ParseRole(role)
	if !ok {
		return ServiceAccount{}, ErrRole
	}
	id, err := a.createPrincipal(ctx, by, serviceAccountKind, name, parsed)
	switch {
	case errors.Is(err, storage.ErrPrincipalName):
		return ServiceAccount{}, ErrServiceAccountName
	case errors.Is(err, storage.ErrNameTaken):
		return ServiceAccount{}, ErrServiceAccountNameTaken
	case err != nil:
		return ServiceAccount{}, fmt.Errorf("create service account: %w", err)
	}
	return ServiceAccount{ID: id, Name: name, Role: parsed}, nil
}

// ChangeServiceAccountRole gives the service account that role. It returns
// ErrRole, ErrServiceAccountNotFound, ErrServiceAccountDisabled,
// ErrDeclaredServiceAccount, ErrLastAdministrator, ErrSetupRequired, or a store
// error.
func (a *Accounts) ChangeServiceAccountRole(ctx context.Context, by Principal, accountID, role string) error {
	return a.changeRole(ctx, by, serviceAccountKind, accountID, role)
}

// DisableServiceAccount ends the account's API tokens for good. Disabling
// twice is a no-op. It returns ErrServiceAccountNotFound,
// ErrDeclaredServiceAccount, ErrLastAdministrator, or a store error.
func (a *Accounts) DisableServiceAccount(ctx context.Context, by Principal, accountID string) error {
	return a.disable(ctx, by, serviceAccountKind, accountID)
}

// APITokens returns every token of owner, revoked and expired ones included,
// ordered by name without regard to letter case, then by ID. It returns
// ErrUserNotFound or ErrServiceAccountNotFound, by the kind of owner, or a
// store error.
func (a *Accounts) APITokens(ctx context.Context, owner TokenOwner) ([]APIToken, error) {
	if _, err := a.findPrincipal(ctx, owner.kind, owner.id); err != nil {
		return nil, err
	}
	stored, err := a.reads.ListAPITokens(ctx, owner.id)
	if err != nil {
		return nil, fmt.Errorf("list api tokens: %w", err)
	}
	tokens := make([]APIToken, len(stored))
	for i, t := range stored {
		roleCap, _ := ParseRole(t.RoleCap)
		tokens[i] = APIToken{
			ID:         t.ID,
			Name:       t.Name,
			RoleCap:    roleCap,
			CreatedAt:  t.CreatedAt,
			ExpiresAt:  t.ExpiresAt,
			LastUsedAt: t.LastUsedAt,
			RevokedAt:  t.RevokedAt,
			Declared:   t.Declared,
		}
	}
	return tokens, nil
}

// IssueAPIToken creates a token for owner. The plaintext is not stored and
// cannot be read again. It returns ErrTokenName, ErrRole, ErrTokenExpiry,
// ErrTokenRole for a role above that of a user who owns the token,
// ErrDeclaredServiceAccount, ErrSessionEnded when the session of a [SessionOwner] is gone, the not-found
// or disabled error of the kind of owner, or a store error.
func (a *Accounts) IssueAPIToken(ctx context.Context, by Principal, owner TokenOwner, request APITokenRequest) (issued APIToken, plaintext string, err error) {
	if _, err := storage.PrincipalNameKey(request.Name); err != nil {
		return APIToken{}, "", ErrTokenName
	}
	var roleCap Role
	if request.Role != nil {
		parsed, ok := ParseRole(*request.Role)
		if !ok {
			return APIToken{}, "", ErrRole
		}
		roleCap = parsed
	}
	// The store keeps microseconds, and the answer must equal what a later list
	// reads back.
	now := a.now().Truncate(time.Microsecond)
	var expiresAt time.Time
	if request.ExpiresAt != nil {
		expiresAt, err = parseTokenExpiry(*request.ExpiresAt, now)
		if err != nil {
			return APIToken{}, "", err
		}
	}
	if err := a.requireEnabled(ctx, owner.kind, owner.id); err != nil {
		return APIToken{}, "", err
	}
	if owner.kind.capsAtRole {
		role, err := a.chain.rootRole(ctx, owner.id)
		if err != nil {
			return APIToken{}, "", fmt.Errorf("issue api token: %w", err)
		}
		if roleCap > role {
			return APIToken{}, "", ErrTokenRole
		}
	}

	plaintext = newAPIToken(owner.kind.tokenPrefix)
	stored := storage.APIToken{
		ID:          rand.Text(),
		PrincipalID: owner.id,
		Name:        request.Name,
		Prefix:      owner.kind.tokenPrefix,
		Hash:        sha256.Sum256([]byte(plaintext)),
		RoleCap:     roleCap.String(),
		ExpiresAt:   expiresAt,
	}
	err = a.writes.CreateAPIToken(ctx, stored, owner.session, now, attributionOf(by))
	// The owner was disabled after it was read.
	if errors.Is(err, storage.ErrUnknownPrincipal) {
		return APIToken{}, "", owner.kind.disabled
	}
	if err != nil {
		return APIToken{}, "", fmt.Errorf("issue api token: %w", err)
	}
	return APIToken{ID: stored.ID, Name: stored.Name, RoleCap: roleCap, CreatedAt: now, ExpiresAt: expiresAt}, plaintext, nil
}

func parseTokenExpiry(text string, now time.Time) (time.Time, error) {
	var expiresAt time.Time
	// Unlike time.Parse, UnmarshalText refuses a time that only resembles RFC
	// 3339.
	if err := expiresAt.UnmarshalText([]byte(text)); err != nil {
		return time.Time{}, ErrTokenExpiry
	}
	expiresAt = expiresAt.UTC()
	// The store writes a year with four digits.
	if !expiresAt.After(now) || expiresAt.Year() > 9999 {
		return time.Time{}, ErrTokenExpiry
	}
	return expiresAt, nil
}

// RevokeAPIToken ends one token of owner. Revoking twice is a no-op. It returns
// ErrUserNotFound or ErrServiceAccountNotFound, by the kind of owner,
// ErrTokenNotFound, or a store error.
func (a *Accounts) RevokeAPIToken(ctx context.Context, by Principal, owner TokenOwner, tokenID string) error {
	if _, err := a.findPrincipal(ctx, owner.kind, owner.id); err != nil {
		return err
	}
	if err := a.writes.RevokeAPIToken(ctx, owner.id, tokenID, a.now(), attributionOf(by)); err != nil {
		return fmt.Errorf("revoke api token: %w", err)
	}
	return nil
}

// createPrincipal returns the store's error as it is, so that each kind can
// name the refusals in its own words.
func (a *Accounts) createPrincipal(ctx context.Context, by Principal, kind principalKind, name string, role Role) (id string, err error) {
	p := storage.Principal{ID: rand.Text(), Kind: kind.stored, Name: name}
	if err := a.writes.CreatePrincipal(ctx, p, role.String(), nil, a.now(), attributionOf(by)); err != nil {
		return "", err
	}
	return p.ID, nil
}

func (a *Accounts) changeRole(ctx context.Context, by Principal, kind principalKind, id, role string) error {
	if _, ok := ParseRole(role); !ok {
		return ErrRole
	}
	if err := a.requireEnabled(ctx, kind, id); err != nil {
		return err
	}
	binding := storage.RoleBinding{PrincipalID: id, ScopeID: storage.RootScopeID, Role: role}
	err := a.writes.SaveRoleBinding(ctx, binding, a.now(), attributionOf(by))
	// The principal was disabled after it was read.
	if errors.Is(err, storage.ErrUnknownPrincipal) {
		return kind.disabled
	}
	if err != nil {
		return fmt.Errorf("change role: %w", err)
	}
	return nil
}

func (a *Accounts) disable(ctx context.Context, by Principal, kind principalKind, id string) error {
	p, err := a.findPrincipal(ctx, kind, id)
	if err != nil {
		return err
	}
	if err := refuseDeclared(p); err != nil {
		return err
	}
	if err := a.writes.DisablePrincipal(ctx, id, a.now(), attributionOf(by)); err != nil {
		return fmt.Errorf("disable %s: %w", kind.noun, err)
	}
	return nil
}

// Invite issues a link that replaces the user's unused one. It returns
// ErrUserNotFound, ErrUserDisabled, or a store error.
func (a *Accounts) Invite(ctx context.Context, by Principal, userID string) (Link, error) {
	return a.issueLink(ctx, by, userID, storage.PurposeInvite, "/ui/invite#")
}

// Reset is Invite for a user whose password is to be replaced. The old
// password, the sessions, and the API tokens last until the link is used, which
// revokes the tokens when it replaces a password.
func (a *Accounts) Reset(ctx context.Context, by Principal, userID string) (Link, error) {
	return a.issueLink(ctx, by, userID, storage.PurposeReset, "/ui/reset#")
}

func (a *Accounts) issueLink(ctx context.Context, by Principal, userID, purpose, path string) (Link, error) {
	if err := a.requireEnabled(ctx, userKind, userID); err != nil {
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

// findPrincipal reports a principal of another kind as not found, because the
// store checks no kind when it saves a binding or disables a principal.
func (a *Accounts) findPrincipal(ctx context.Context, kind principalKind, id string) (storage.Principal, error) {
	p, found, err := a.reads.GetPrincipal(ctx, id)
	if err != nil {
		return storage.Principal{}, fmt.Errorf("read %s: %w", kind.noun, err)
	}
	if !found || p.Kind != kind.stored {
		return storage.Principal{}, kind.notFound
	}
	return p, nil
}

func (a *Accounts) requireEnabled(ctx context.Context, kind principalKind, id string) error {
	p, err := a.findPrincipal(ctx, kind, id)
	if err != nil {
		return err
	}
	if !p.DisabledAt.IsZero() {
		return kind.disabled
	}
	return refuseDeclared(p)
}

// A disabled account passes, so that it answers as any disabled one does.
func refuseDeclared(p storage.Principal) error {
	if p.Declared && p.DisabledAt.IsZero() {
		return ErrDeclaredServiceAccount
	}
	return nil
}

func attributionOf(by Principal) storage.Attribution {
	return storage.Attribution{Actor: by.ID}
}
