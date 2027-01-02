package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/sortie-ai/sortie/internal/auth"
)

type signInRequest struct {
	Name     string `json:"name"`
	Password string `json:"password"`
}

type exchangeRequest struct {
	Token    string `json:"token"`
	Name     string `json:"name,omitempty"`
	Password string `json:"password"`
}

type createUserRequest struct {
	Name string `json:"name"`
	Role string `json:"role"`
}

type changeRoleRequest struct {
	Role string `json:"role"`
}

type userResponse struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Role     *string `json:"role"` // null when the user holds none
	Disabled bool    `json:"disabled"`
	Joined   bool    `json:"joined"`
}

type usersResponse struct {
	Users []userResponse `json:"users"`
}

type linkResponse struct {
	Link      string    `json:"link"`
	ExpiresAt time.Time `json:"expires_at"`
}

type createServiceAccountRequest struct {
	Name string `json:"name"`
	Role string `json:"role"`
}

type serviceAccountResponse struct {
	ID                 string     `json:"id"`
	Name               string     `json:"name"`
	Role               *string    `json:"role"` // null when the account holds none
	Disabled           bool       `json:"disabled"`
	Declared           bool       `json:"declared"`
	LastUsedAt         *time.Time `json:"last_used_at"` // null until the first use
	ActiveTokenCount   int        `json:"active_token_count"`
	NextTokenExpiresAt *time.Time `json:"next_token_expires_at"` // null when no active token expires
	LastTokenExpiredAt *time.Time `json:"last_token_expired_at"` // null when no unrevoked token has expired
}

type serviceAccountsResponse struct {
	ServiceAccounts []serviceAccountResponse `json:"service_accounts"`
}

type issueAPITokenRequest struct {
	Name      string  `json:"name"`
	Role      *string `json:"role,omitempty"`
	ExpiresAt *string `json:"expires_at,omitempty"`
}

type apiTokenResponse struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Role       *string    `json:"role"`         // the cap, null without one
	CreatedAt  *time.Time `json:"created_at"`   // null when it is not known
	ExpiresAt  *time.Time `json:"expires_at"`   // null without one
	LastUsedAt *time.Time `json:"last_used_at"` // null until the first use
	RevokedAt  *time.Time `json:"revoked_at"`   // null while it is not revoked
	Declared   bool       `json:"declared"`
}

type apiTokensResponse struct {
	Tokens []apiTokenResponse `json:"tokens"`
}

type issuedAPITokenResponse struct {
	apiTokenResponse
	Token string `json:"token"`
}

type identityAnswer struct {
	cause   error
	status  int
	code    string
	message string
}

const principalNameMessage = "A name has 1 to 254 characters from A-Z, a-z, 0-9, and ._@+-, starts with a letter or a digit, and is not host, network, sortie, or system."

// auth.ErrSessionNotStarted comes first, because an error that wraps it wraps
// its cause too.
var identityAnswers = []identityAnswer{
	{
		cause:   auth.ErrSessionNotStarted,
		status:  http.StatusInternalServerError,
		code:    "session_not_started",
		message: "The password is set. Sign in with it.",
	},
	{
		cause:   auth.ErrSignInRefused,
		status:  http.StatusUnauthorized,
		code:    "sign_in_refused",
		message: "Check the name and the password. After several failures Sortie refuses every try for up to 5 minutes. An administrator can issue a reset link.",
	},
	{
		cause:   auth.ErrLinkNotValid,
		status:  http.StatusUnauthorized,
		code:    "link_not_valid",
		message: "The link was used, was replaced, or has expired. Ask an administrator for a new one. On the host, sortie admin user invite NAME prints one. While no administrator exists, sortie admin setup-link does, or the setup file holds the current token.",
	},
	{
		cause:   auth.ErrUnexpectedName,
		status:  http.StatusBadRequest,
		code:    "invalid_body",
		message: invalidBodyMessage,
	},
	{
		cause:   auth.ErrPasswordLength,
		status:  http.StatusBadRequest,
		code:    "invalid_password_length",
		message: "A password has 15 to 256 characters. The link still works.",
	},
	{
		cause:   auth.ErrHashingBusy,
		status:  http.StatusServiceUnavailable,
		code:    "sign_in_busy",
		message: "Too many sign-ins at once. Try again in a few seconds.",
	},
	{
		cause:   auth.ErrUserName,
		status:  http.StatusBadRequest,
		code:    "invalid_user_name",
		message: principalNameMessage,
	},
	{
		cause:   auth.ErrUserNameTaken,
		status:  http.StatusConflict,
		code:    "user_name_taken",
		message: "A user has this name. Letter case does not distinguish names, and a disabled user keeps its name.",
	},
	{
		cause:   auth.ErrRole,
		status:  http.StatusBadRequest,
		code:    "invalid_role",
		message: "A role is viewer, operator, or admin.",
	},
	{
		cause:   auth.ErrTokenRole,
		status:  http.StatusBadRequest,
		code:    "invalid_role",
		message: "The role of a personal token cannot be above the role of its user.",
	},
	{
		cause:   auth.ErrSessionEnded,
		status:  http.StatusUnauthorized,
		code:    "authentication_required",
		message: "Your session ended before the token was created, so there is no new token. Sign in again.",
	},
	{
		cause:   auth.ErrUserNotFound,
		status:  http.StatusNotFound,
		code:    "user_not_found",
		message: "No user has this identifier.",
	},
	{
		cause:   auth.ErrUserDisabled,
		status:  http.StatusConflict,
		code:    "user_disabled",
		message: "The user is disabled.",
	},
	{
		cause:   auth.ErrLastAdministrator,
		status:  http.StatusConflict,
		code:    "last_administrator",
		message: "This is the only administrator. Make another user an administrator first.",
	},
	{
		cause:   auth.ErrLastPasswordAdministrator,
		status:  http.StatusConflict,
		code:    "last_administrator_with_password",
		message: "This is the only administrator with a password. Another administrator has to set one first.",
	},
	{
		cause:   auth.ErrSetupRequired,
		status:  http.StatusConflict,
		code:    "setup_required",
		message: "No administrator exists. sortie admin setup-link prints the link that creates one and turns authentication on, or says what it needs first.",
	},
	{
		cause:   auth.ErrSetupComplete,
		status:  http.StatusConflict,
		code:    "setup_complete",
		message: "An administrator exists. For one who cannot sign in, sortie admin user reset NAME prints a link. When only a service account is an administrator, sortie admin user create --role admin NAME adds a person, and sortie admin user invite NAME prints the link.",
	},
	{
		cause:   auth.ErrSetupTokenForm,
		status:  http.StatusBadRequest,
		code:    "invalid_setup_token",
		message: "SORTIE_SETUP_TOKEN needs 32 to 256 characters from A-Z, a-z, 0-9, and -._+/=.",
	},
	{
		cause:   auth.ErrNoLinkAddress,
		status:  http.StatusConflict,
		code:    "no_link_address",
		message: "Sortie serves no HTTP port now, so nobody could open the link. Start it on a free port first, with server.port or --port if the default one is taken. On a new database, that start makes a new link. It prints the link in a terminal. Its log says which file holds the token, unless the log level is warn or error. On Linux and macOS you can also run this command again while Sortie serves that port.",
	},
	{
		cause:   auth.ErrDeclaredAdministrator,
		status:  http.StatusConflict,
		code:    "declared_administrator",
		message: "The access declaration makes a service account an administrator. Give that account another role or remove its entry, or declare an empty service_accounts list with allow_empty: true if the block is gone, then raise revision and restart Sortie first.",
	},
	{
		cause:   auth.ErrServiceAccountName,
		status:  http.StatusBadRequest,
		code:    "invalid_service_account_name",
		message: principalNameMessage,
	},
	{
		cause:   auth.ErrServiceAccountNameTaken,
		status:  http.StatusConflict,
		code:    "service_account_name_taken",
		message: "A service account has this name. Letter case does not distinguish names, and a disabled service account keeps its name.",
	},
	{
		cause:   auth.ErrServiceAccountNotFound,
		status:  http.StatusNotFound,
		code:    "service_account_not_found",
		message: "No service account has this identifier.",
	},
	{
		cause:   auth.ErrServiceAccountDisabled,
		status:  http.StatusConflict,
		code:    "service_account_disabled",
		message: "The service account is disabled.",
	},
	{
		cause:   auth.ErrDeclaredServiceAccount,
		status:  http.StatusConflict,
		code:    "declared_service_account",
		message: "The access declaration in the configuration manages this service account. Change it there and restart Sortie. A token of the account can still be revoked here.",
	},
	{
		cause:   auth.ErrTokenName,
		status:  http.StatusBadRequest,
		code:    "invalid_token_name",
		message: "A token needs a name. It has 1 to 254 characters from A-Z, a-z, 0-9, and ._@+-, starts with a letter or a digit, and is not host, network, sortie, or system.",
	},
	{
		cause:   auth.ErrTokenExpiry,
		status:  http.StatusBadRequest,
		code:    "invalid_expiry",
		message: "The expiry of a token is a time in the future, written like 2027-06-30T00:00:00Z.",
	},
	{
		cause:   auth.ErrTokenNotFound,
		status:  http.StatusNotFound,
		code:    "token_not_found",
		message: "This account has no token with this identifier.",
	},
}

var unlistedIdentityAnswer = identityAnswer{
	status:  http.StatusServiceUnavailable,
	code:    "authentication_unavailable",
	message: "Sortie could not use its authentication store. The request may or may not have taken effect.",
}

func identityAnswerFor(err error) identityAnswer {
	for _, answer := range identityAnswers {
		if errors.Is(err, answer.cause) {
			return answer
		}
	}
	return unlistedIdentityAnswer
}

func (s *Server) identityError(w http.ResponseWriter, r *http.Request, err error) {
	answer := identityAnswerFor(err)
	if answer.cause == nil || errors.Is(answer.cause, auth.ErrSessionNotStarted) {
		s.requestLogger(r).Error("failed to serve identity request",
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Any("error", err),
		)
		// The write may have committed.
		s.wakeStreams(r)
	}
	if errors.Is(answer.cause, auth.ErrHashingBusy) {
		w.Header().Set("Retry-After", "5")
	}
	detail := errorDetail{Code: answer.code, Message: answer.message}
	if refused, ok := errors.AsType[*auth.RefusedPasswordError](err); ok {
		detail.UserName = refused.UserName
	}
	s.refuseWith(w, r, answer.status, detail)
}

func (s *Server) routeSignIn(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	start := time.Now()
	var body signInRequest
	if !s.readBody(w, r, &body) {
		return
	}
	sessionID, err := s.accounts.SignIn(r.Context(), body.Name, body.Password, s.chain.SessionID(r))
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	s.chain.SetSessionCookie(w, r, sessionID)
	s.writeNoContent(w, r, start)
}

func (s *Server) routeExchange(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	start := time.Now()
	var body exchangeRequest
	if !s.readBody(w, r, &body) {
		return
	}
	sessionID, err := s.accounts.Exchange(r.Context(), body.Token, body.Name, body.Password, s.chain.SessionID(r))
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	s.chain.SetSessionCookie(w, r, sessionID)
	s.writeNoContent(w, r, start)
}

func (s *Server) routeSignOut(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	start := time.Now()
	principal, _ := auth.PrincipalFrom(r.Context())
	if err := s.accounts.SignOut(r.Context(), principal, s.chain.SessionID(r)); err != nil {
		s.identityError(w, r, err)
		return
	}
	s.chain.ClearSessionCookie(w, r)
	s.writeNoContent(w, r, start)
}

func (s *Server) routeUsers(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleListUsers(w, r)
	case http.MethodPost:
		s.handleCreateUser(w, r)
	default:
		s.methodNotAllowed(w, r, http.MethodGet, http.MethodPost)
	}
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	users, err := s.accounts.Users(r.Context())
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	resp := usersResponse{Users: make([]userResponse, 0, len(users))}
	for _, user := range users {
		resp.Users = append(resp.Users, newUserResponse(user))
	}
	s.writeServed(w, r, start, http.StatusOK, resp)
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var body createUserRequest
	if !s.readBody(w, r, &body) {
		return
	}
	principal, _ := auth.PrincipalFrom(r.Context())
	user, err := s.accounts.CreateUser(r.Context(), principal, body.Name, body.Role)
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	s.writeServed(w, r, start, http.StatusCreated, newUserResponse(user))
}

func newUserResponse(user auth.User) userResponse {
	return userResponse{ID: user.ID, Name: user.Name, Role: optionalRole(user.Role), Disabled: user.Disabled, Joined: user.Joined}
}

func optionalRole(role auth.Role) *string {
	if name := role.String(); name != "" {
		return &name
	}
	return nil
}

func optionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return new(t.UTC())
}

func (s *Server) routeUserRole(w http.ResponseWriter, r *http.Request) {
	s.serveRoleChange(w, r, s.accounts.ChangeRole)
}

func (s *Server) serveRoleChange(w http.ResponseWriter, r *http.Request, change func(context.Context, auth.Principal, string, string) error) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	start := time.Now()
	var body changeRoleRequest
	if !s.readBody(w, r, &body) {
		return
	}
	principal, _ := auth.PrincipalFrom(r.Context())
	if err := change(r.Context(), principal, r.PathValue("id"), body.Role); err != nil {
		s.identityError(w, r, err)
		return
	}
	s.writeNoContent(w, r, start)
}

func (s *Server) routeUserInvite(w http.ResponseWriter, r *http.Request) {
	s.serveLink(w, r, s.accounts.Invite)
}

func (s *Server) routeUserReset(w http.ResponseWriter, r *http.Request) {
	s.serveLink(w, r, s.accounts.Reset)
}

func (s *Server) serveLink(w http.ResponseWriter, r *http.Request, issue func(context.Context, auth.Principal, string) (auth.Link, error)) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	start := time.Now()
	principal, _ := auth.PrincipalFrom(r.Context())
	link, err := issue(r.Context(), principal, r.PathValue("id"))
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	s.writeServed(w, r, start, http.StatusCreated, linkResponse{Link: link.URL, ExpiresAt: link.ExpiresAt.UTC()})
}

func (s *Server) routeUserDisable(w http.ResponseWriter, r *http.Request) {
	s.serveDisable(w, r, s.accounts.DisableUser)
}

func (s *Server) serveDisable(w http.ResponseWriter, r *http.Request, disable func(context.Context, auth.Principal, string) error) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	start := time.Now()
	principal, _ := auth.PrincipalFrom(r.Context())
	if err := disable(r.Context(), principal, r.PathValue("id")); err != nil {
		s.identityError(w, r, err)
		return
	}
	s.writeNoContent(w, r, start)
}

func (s *Server) routeServiceAccounts(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleListServiceAccounts(w, r)
	case http.MethodPost:
		s.handleCreateServiceAccount(w, r)
	default:
		s.methodNotAllowed(w, r, http.MethodGet, http.MethodPost)
	}
}

func (s *Server) handleListServiceAccounts(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	accounts, err := s.accounts.ServiceAccounts(r.Context())
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	resp := serviceAccountsResponse{ServiceAccounts: make([]serviceAccountResponse, 0, len(accounts))}
	for _, account := range accounts {
		resp.ServiceAccounts = append(resp.ServiceAccounts, newServiceAccountResponse(account))
	}
	s.writeServed(w, r, start, http.StatusOK, resp)
}

func (s *Server) handleCreateServiceAccount(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var body createServiceAccountRequest
	if !s.readBody(w, r, &body) {
		return
	}
	principal, _ := auth.PrincipalFrom(r.Context())
	account, err := s.accounts.CreateServiceAccount(r.Context(), principal, body.Name, body.Role)
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	s.writeServed(w, r, start, http.StatusCreated, newServiceAccountResponse(account))
}

func newServiceAccountResponse(account auth.ServiceAccount) serviceAccountResponse {
	return serviceAccountResponse{
		ID:                 account.ID,
		Name:               account.Name,
		Role:               optionalRole(account.Role),
		Disabled:           account.Disabled,
		Declared:           account.Declared,
		LastUsedAt:         optionalTime(account.LastUsedAt),
		ActiveTokenCount:   account.ActiveTokens,
		NextTokenExpiresAt: optionalTime(account.NextTokenExpiry),
		LastTokenExpiredAt: optionalTime(account.LastTokenExpired),
	}
}

func (s *Server) routeServiceAccountRole(w http.ResponseWriter, r *http.Request) {
	s.serveRoleChange(w, r, s.accounts.ChangeServiceAccountRole)
}

func (s *Server) routeServiceAccountDisable(w http.ResponseWriter, r *http.Request) {
	s.serveDisable(w, r, s.accounts.DisableServiceAccount)
}

func serviceAccountTokenOwner(r *http.Request) auth.TokenOwner {
	return auth.ServiceAccountOwner(r.PathValue("id"))
}

func userTokenOwner(r *http.Request) auth.TokenOwner {
	return auth.UserOwner(r.PathValue("id"))
}

func (s *Server) signedInTokenOwner(r *http.Request) auth.TokenOwner {
	principal, _ := auth.PrincipalFrom(r.Context())
	return auth.SessionOwner(principal, s.chain.SessionID(r))
}

func (s *Server) routeAPITokens(owner func(*http.Request) auth.TokenOwner) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			s.handleListAPITokens(w, r, owner(r))
		case http.MethodPost:
			s.handleIssueAPIToken(w, r, owner(r))
		default:
			s.methodNotAllowed(w, r, http.MethodGet, http.MethodPost)
		}
	}
}

func (s *Server) handleListAPITokens(w http.ResponseWriter, r *http.Request, owner auth.TokenOwner) {
	start := time.Now()
	tokens, err := s.accounts.APITokens(r.Context(), owner)
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	resp := apiTokensResponse{Tokens: make([]apiTokenResponse, 0, len(tokens))}
	for _, token := range tokens {
		resp.Tokens = append(resp.Tokens, newAPITokenResponse(token))
	}
	s.writeServed(w, r, start, http.StatusOK, resp)
}

func (s *Server) handleIssueAPIToken(w http.ResponseWriter, r *http.Request, owner auth.TokenOwner) {
	start := time.Now()
	var body issueAPITokenRequest
	if !s.readBody(w, r, &body) {
		return
	}
	principal, _ := auth.PrincipalFrom(r.Context())
	issued, plaintext, err := s.accounts.IssueAPIToken(r.Context(), principal, owner, auth.APITokenRequest(body))
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	s.writeServed(w, r, start, http.StatusCreated,
		issuedAPITokenResponse{apiTokenResponse: newAPITokenResponse(issued), Token: plaintext})
}

func newAPITokenResponse(token auth.APIToken) apiTokenResponse {
	return apiTokenResponse{
		ID:         token.ID,
		Name:       token.Name,
		Role:       optionalRole(token.RoleCap),
		CreatedAt:  optionalTime(token.CreatedAt),
		ExpiresAt:  optionalTime(token.ExpiresAt),
		LastUsedAt: optionalTime(token.LastUsedAt),
		RevokedAt:  optionalTime(token.RevokedAt),
		Declared:   token.Declared,
	}
}

func (s *Server) routeAPITokenRevoke(owner func(*http.Request) auth.TokenOwner) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.serveDisable(w, r, func(ctx context.Context, by auth.Principal, _ string) error {
			return s.accounts.RevokeAPIToken(ctx, by, owner(r), r.PathValue("token_id"))
		})
	}
}

// wakeStreams makes every open stream check its caller again after a request
// that may have changed what a caller is allowed. It runs before the answer is
// written, so that a slow client cannot delay it.
func (s *Server) wakeStreams(r *http.Request) {
	if r.Method != http.MethodGet {
		s.changes.accessChanged()
	}
}

func (s *Server) writeServed(w http.ResponseWriter, r *http.Request, start time.Time, status int, body any) {
	s.wakeStreams(r)
	writeJSON(w, s.requestLogger(r), status, body)
	s.logServed(r, start, status)
}

func (s *Server) writeNoContent(w http.ResponseWriter, r *http.Request, start time.Time) {
	s.wakeStreams(r)
	w.WriteHeader(http.StatusNoContent)
	s.logServed(r, start, http.StatusNoContent)
}

func (s *Server) logServed(r *http.Request, start time.Time, status int) {
	s.requestLogger(r).Debug("request served",
		slog.String("method", r.Method),
		slog.String("path", r.URL.Path),
		slog.Int("status", status),
		slog.Duration("duration", time.Since(start)),
	)
}
