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
	automaticHeader = "Sortie-Automatic"
)

// handle registers h under pattern for the callers access admits. It panics on
// the zero [auth.Access].
func (s *Server) handle(pattern string, access auth.Access, h http.HandlerFunc) {
	if access == 0 {
		panic("server.handle: route " + pattern + " states no access")
	}
	s.access[pattern] = access
	s.mux.HandleFunc(pattern, h)
}

// gate resolves the caller of r and passes it to the mux when the matched route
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
		s.refuse(w, r, http.StatusForbidden, "insufficient_role", roleRefusal(access))
		return
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) refuseUnresolved(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, auth.ErrHostNotAllowed):
		s.refuse(w, r, http.StatusForbidden, "host_not_allowed",
			"Sortie does not serve this Host without a credential. Add the host name to server.allowed_hosts.")
	case errors.Is(err, auth.ErrSetupIncomplete):
		s.refuse(w, r, http.StatusUnauthorized, "authentication_required",
			"Sortie serves this caller only the dashboard page, the health probes, the metrics, sign-in, and the link exchange until setup is complete. Complete setup on the host with the link that sortie admin setup-link prints, or on Windows with the setup token in the setup file, and give each client a credential, or set server.trust_network: true to serve callers without one. Setup is kept in the store, so a container needs a volume for it.")
	case errors.Is(err, auth.ErrNetworkNotTrusted):
		s.refuse(w, r, http.StatusUnauthorized, "authentication_required",
			"This request needs a valid credential, because this store does not serve callers without one. Sign in on the dashboard, send an API token in the Authorization header as a bearer token, or set server.trust_network: true to serve callers without one while authentication is off.")
	case errors.Is(err, auth.ErrTokenNotValid):
		s.refuse(w, r, http.StatusUnauthorized, "authentication_required",
			"This API token is not known here, was revoked, or has expired, or its service account is disabled. An administrator can issue a new one.")
	case errors.Is(err, auth.ErrCredentialRequired):
		s.refuse(w, r, http.StatusUnauthorized, "authentication_required",
			"This request needs a valid credential. Sign in on the dashboard, or send an API token in the Authorization header as a bearer token.")
	default:
		logger := s.requestLogger(r)
		logger.Error("failed to read authentication state",
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Any("error", err),
		)
		writeErrorJSON(w, logger, http.StatusServiceUnavailable, "authentication_unavailable",
			"Sortie could not read its authentication state, so it did not serve the request.")
	}
}

// refuse answers a request that the caller may not make.
func (s *Server) refuse(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Bearer realm="sortie"`)
	}
	logger := s.requestLogger(r)
	logger.Debug("request refused",
		slog.String("method", r.Method),
		slog.String("path", r.URL.Path),
		slog.Int("status", status),
		slog.String("code", code),
	)
	writeErrorJSON(w, logger, status, code, message)
}

func roleRefusal(access auth.Access) string {
	if access == auth.RequireHost {
		return "This action is open only to sortie admin on the host that runs Sortie."
	}
	return "This action needs the " + requiredRole(access) + " role."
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
