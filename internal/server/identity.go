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
}

type usersResponse struct {
	Users []userResponse `json:"users"`
}

type linkResponse struct {
	Link      string    `json:"link"`
	ExpiresAt time.Time `json:"expires_at"`
}

type identityAnswer struct {
	cause   error
	status  int
	code    string
	message string
}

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
		message: "The link was used, was replaced, or has expired. Ask an administrator for a new one. While no administrator exists, sortie admin setup-link on the host prints one, or the setup file holds the current token.",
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
		message: "A name has 1 to 254 characters from A-Z, a-z, 0-9, and ._@+-, starts with a letter or a digit, and is not host, network, sortie, or system.",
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
		cause:   auth.ErrSetupRequired,
		status:  http.StatusConflict,
		code:    "setup_required",
		message: "No administrator exists. sortie admin setup-link prints the link that creates one and turns authentication on, or says what it needs first.",
	},
	{
		cause:   auth.ErrSetupComplete,
		status:  http.StatusConflict,
		code:    "setup_complete",
		message: "An administrator exists. For one who cannot sign in, sortie admin user reset NAME prints a link.",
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
		message: "Sortie serves no HTTP port, so nobody could open the link. Start it on a free port first, with server.port or --port.",
	},
	{
		cause:   auth.ErrDeclaredAdministrator,
		status:  http.StatusConflict,
		code:    "declared_administrator",
		message: "The access declaration makes a service account an administrator. Remove that binding and restart Sortie first.",
	},
}

var unlistedIdentityAnswer = identityAnswer{
	status:  http.StatusServiceUnavailable,
	code:    "authentication_unavailable",
	message: "Sortie could not use its authentication store and did not carry out the request.",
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
	}
	if errors.Is(answer.cause, auth.ErrHashingBusy) {
		w.Header().Set("Retry-After", "5")
	}
	s.refuse(w, r, answer.status, answer.code, answer.message)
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
	resp := userResponse{ID: user.ID, Name: user.Name, Disabled: user.Disabled}
	if role := user.Role.String(); role != "" {
		resp.Role = &role
	}
	return resp
}

func (s *Server) routeUserRole(w http.ResponseWriter, r *http.Request) {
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
	if err := s.accounts.ChangeRole(r.Context(), principal, r.PathValue("id"), body.Role); err != nil {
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
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	start := time.Now()
	principal, _ := auth.PrincipalFrom(r.Context())
	if err := s.accounts.DisableUser(r.Context(), principal, r.PathValue("id")); err != nil {
		s.identityError(w, r, err)
		return
	}
	s.writeNoContent(w, r, start)
}

func (s *Server) writeServed(w http.ResponseWriter, r *http.Request, start time.Time, status int, body any) {
	writeJSON(w, s.requestLogger(r), status, body)
	s.logServed(r, start, status)
}

func (s *Server) writeNoContent(w http.ResponseWriter, r *http.Request, start time.Time) {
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
