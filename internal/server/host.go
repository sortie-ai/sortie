package server

import (
	"net/http"
	"time"

	"github.com/sortie-ai/sortie/internal/auth"
)

type setupLinkRequest struct {
	Token   string `json:"token,omitempty"`
	BaseURL string `json:"base_url,omitempty"`
}

// setupLinkResponse is not a linkResponse, because a setup link of a new store
// has no expiry.
type setupLinkResponse struct {
	Link      string     `json:"link"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

func (s *Server) routeSetupLink(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	start := time.Now()
	var body setupLinkRequest
	if !s.readBody(w, r, &body) {
		return
	}
	principal, _ := auth.PrincipalFrom(r.Context())
	link, err := s.accounts.SetupLink(r.Context(), principal, body.Token, body.BaseURL)
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	resp := setupLinkResponse{Link: link.URL}
	if !link.ExpiresAt.IsZero() {
		expiresAt := link.ExpiresAt.UTC()
		resp.ExpiresAt = &expiresAt
	}
	s.writeServed(w, r, start, http.StatusCreated, resp)
}

func (s *Server) routeAuthenticationOn(w http.ResponseWriter, r *http.Request) {
	s.serveSetMode(w, r, "on")
}

func (s *Server) routeAuthenticationOff(w http.ResponseWriter, r *http.Request) {
	s.serveSetMode(w, r, "off")
}

func (s *Server) serveSetMode(w http.ResponseWriter, r *http.Request, mode string) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, r, http.MethodPost)
		return
	}
	start := time.Now()
	principal, _ := auth.PrincipalFrom(r.Context())
	if err := s.accounts.SetMode(r.Context(), principal, mode); err != nil {
		s.identityError(w, r, err)
		return
	}
	s.writeNoContent(w, r, start)
}
