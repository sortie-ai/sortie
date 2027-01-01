package server

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/sortie-ai/sortie/internal/auth"
	"github.com/sortie-ai/sortie/internal/logging"
)

const (
	eventsPattern   = "/api/v1/events"
	signInPattern   = "/api/v1/auth/sign-in"
	exchangePattern = "/api/v1/auth/exchange"
	automaticHeader = "Sortie-Automatic"
)

// The values of the setup member of an error.
const (
	setupByCommand = "command"
	setupByFile    = "file"
)

const insecureTransportMessage = `This request carries a credential, and Sortie cannot tell that it was sent over HTTPS, so Sortie did not use it. Use an https:// address, or localhost on the machine that runs Sortie. When a proxy serves HTTPS in front of Sortie, the operator has to add the address range of its network to server.trusted_proxies, and the proxy has to send X-Forwarded-Proto: https. The Sortie log says what to change, in the record "credential refused over insecure transport".`

// credentialExchangeKinds names the kind of credential that a POST to a route
// carries in its body.
var credentialExchangeKinds = map[string]string{
	signInPattern:   auth.CredentialPassword,
	exchangePattern: auth.CredentialSingleUseToken,
}

// handle registers h under pattern for the callers access admits. It panics on
// the zero [auth.Access].
func (s *Server) handle(pattern string, access auth.Access, h http.HandlerFunc) {
	if access == 0 {
		panic("server.handle: route " + pattern + " states no access")
	}
	s.access[pattern] = access
	s.mux.HandleFunc(pattern, h)
}

// gate refuses a credential that r presents over an insecure transport. Else it
// resolves the caller of r and passes it to the mux when the matched route
// admits it. A request that matches no route is resolved too, so only an
// admitted caller learns which paths exist.
func (s *Server) gate(w http.ResponseWriter, r *http.Request) {
	_, pattern := s.mux.Handler(r)
	// [http.ServeMux.Handler] documents that a redirect may report a path
	// instead of a registered pattern, so the lookup, not the pattern, says
	// whether a route matched.
	access, routed := s.access[pattern]
	if !routed {
		access = auth.RequireViewer
	}
	if refused, ok := s.chain.RefusesCredential(r, access, credentialExchangeKinds[pattern]); ok {
		s.refuse(w, r, http.StatusForbidden, "insecure_transport", insecureTransportMessage)
		// After the answer, so that its timing says nothing about the credential.
		s.chain.LogRefusedCredential(refused)
		return
	}
	// The event stream is automatic whatever it carries, because EventSource
	// takes no header and reopens by itself.
	isAutomatic := pattern == eventsPattern || len(r.Header.Values(automaticHeader)) > 0
	principal, staleCookie, err := s.chain.Resolve(r, access, isAutomatic)
	if staleCookie {
		s.chain.ClearSessionCookie(w, r)
	}
	if err != nil {
		s.refuseUnresolved(w, r, err)
		return
	}
	r = r.WithContext(auth.WithPrincipal(r.Context(), principal))
	if !access.Admits(principal) {
		code, message := accessRefusal(access)
		s.refuse(w, r, http.StatusForbidden, code, message)
		return
	}
	s.mux.ServeHTTP(w, r)
}

// refusal is the answer to a caller that Sortie turns away.
type refusal struct {
	status  int
	code    string
	message string
}

// refusalOf returns the answer to an error of [auth.Chain.Resolve] that
// refuses the caller, and false for any other error, such as a failed read.
func refusalOf(err error) (answer refusal, refused bool) {
	switch {
	case errors.Is(err, auth.ErrHostNotAllowed):
		return refusal{http.StatusForbidden, "host_not_allowed",
			"Sortie does not serve this Host without a credential. Add the host name to server.allowed_hosts."}, true
	case errors.Is(err, auth.ErrSetupIncomplete):
		return refusal{http.StatusUnauthorized, "authentication_required",
			"Sortie serves this caller only the dashboard page, the health probes, the metrics, sign-in, and the link exchange until setup is complete. Complete setup on the host with the link that sortie admin setup-link prints, or on Windows with the setup token in the setup file, and give each client a credential, or set server.trust_network: true to serve callers without one. Setup is kept in the store, so a container needs a volume for it."}, true
	case errors.Is(err, auth.ErrNetworkNotTrusted):
		return refusal{http.StatusUnauthorized, "authentication_required",
			"This request needs a valid credential, because this store does not serve callers without one. Sign in on the dashboard, send an API token in the Authorization header as a bearer token, or set server.trust_network: true to serve callers without one while authentication is off."}, true
	case errors.Is(err, auth.ErrTokenNotValid):
		return refusal{http.StatusUnauthorized, "authentication_required",
			"This API token is not known here, was revoked, or has expired, or its owner is disabled. A password reset revokes the personal tokens of that user. Create a new personal token, or ask an administrator for a new service account token."}, true
	case errors.Is(err, auth.ErrCredentialRequired):
		return refusal{http.StatusUnauthorized, "authentication_required",
			"This request needs a valid credential. Sign in on the dashboard, or send an API token in the Authorization header as a bearer token."}, true
	case errors.Is(err, auth.ErrOriginRequired):
		return refusal{http.StatusForbidden, "origin_required",
			"Nothing changed. The Origin header is missing, so Sortie cannot tell that your dashboard sent this. A proxy or a browser extension may remove it. A script has to send an Origin header with the address it calls, or use an API token."}, true
	default:
		return refusal{}, false
	}
}

func (s *Server) refuseUnresolved(w http.ResponseWriter, r *http.Request, err error) {
	if answer, refused := refusalOf(err); refused {
		detail := errorDetail{Code: answer.code, Message: answer.message}
		if errors.Is(err, auth.ErrSetupIncomplete) {
			detail.Setup = setupByFile
			if s.setupByCommand() {
				detail.Setup = setupByCommand
			}
		}
		s.refuseWith(w, r, answer.status, detail)
		return
	}
	s.logUnreadableState(r, err)
	writeErrorJSON(w, s.requestLogger(r), http.StatusServiceUnavailable, "authentication_unavailable",
		"Sortie could not read its authentication state, so it did not serve the request.")
}

func (s *Server) setupByCommand() bool {
	return s.accounts != nil && s.accounts.SetupByCommand()
}

func (s *Server) logUnreadableState(r *http.Request, err error) {
	s.requestLogger(r).Error("failed to read authentication state",
		slog.String("method", r.Method),
		slog.String("path", r.URL.Path),
		slog.Any("error", err),
	)
}

// refuse answers a request that the caller may not make.
func (s *Server) refuse(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	s.refuseWith(w, r, status, errorDetail{Code: code, Message: message})
}

// refuseWith is [Server.refuse] for an answer that carries more than a code and
// a message. The log record names the code alone.
func (s *Server) refuseWith(w http.ResponseWriter, r *http.Request, status int, detail errorDetail) {
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Bearer realm="sortie"`)
	}
	logger := s.requestLogger(r)
	logger.Debug("request refused",
		slog.String("method", r.Method),
		slog.String("path", r.URL.Path),
		slog.Int("status", status),
		slog.String("code", detail.Code),
		slog.String("remote_addr", r.RemoteAddr),
	)
	writeJSON(w, logger, status, errorResponse{Error: detail})
}

func accessRefusal(access auth.Access) (code, message string) {
	switch access {
	case auth.RequireSession:
		return "session_required", "An API token cannot manage personal tokens. Sign in with your name and password first."
	case auth.RequireHost:
		return "insufficient_role", "This action is open only to sortie admin on the host that runs Sortie."
	default:
		return "insufficient_role", "This action needs the " + requiredRole(access) + " role."
	}
}

func requiredRole(access auth.Access) string {
	switch access {
	case auth.RequireOperator:
		return "operator"
	case auth.RequireAdmin:
		return "admin"
	default:
		return "viewer"
	}
}

// requestLogger returns the server's logger, naming the caller of r when one
// was resolved.
func (s *Server) requestLogger(r *http.Request) *slog.Logger {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		return s.logger
	}
	return logging.WithPrincipal(s.logger, principal.ID, principal.Method)
}
