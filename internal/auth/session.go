package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/sortie-ai/sortie/internal/storage"
)

const (
	sessionIdleTimeout = 12 * time.Hour
	// A session ends up to this much early and never late, and costs at most
	// one synced write in each such interval.
	touchInterval = 5 * time.Minute
)

var errStaleSession = errors.New("session cookie is stale")

// cookieForm is the one place that decides the name and the Secure attribute of
// the session cookie, so that reading, setting, and clearing cannot disagree.
func (c *Chain) cookieForm(r *http.Request) (name string, secure bool) {
	_, secure = c.judgeTransport(r)
	// A browser sends the cookies of a host to every port of it, so the name
	// carries the port of the address in the browser, not of the listener.
	port, ok := hostPort(r.Host)
	if !ok {
		port = 80
		if secure {
			port = 443
		}
	}
	name = "sortie_session_" + strconv.Itoa(int(port))
	if secure {
		name = "__Host-" + name
	}
	return name, secure
}

// sessionCookies returns none over a refusing transport, so that an anonymous
// path neither reads the store for a cookie there nor clears it.
func (c *Chain) sessionCookies(r *http.Request) []*http.Cookie {
	if accepted, _ := c.judgeTransport(r); !accepted {
		return nil
	}
	return c.expectedCookies(r)
}

func (c *Chain) expectedCookies(r *http.Request) []*http.Cookie {
	name, _ := c.cookieForm(r)
	return r.CookiesNamed(name)
}

// SessionID returns the session identifier in the cookie of r. It is empty
// unless r carries exactly one session cookie.
func (c *Chain) SessionID(r *http.Request) string {
	cookies := c.sessionCookies(r)
	if len(cookies) != 1 {
		return ""
	}
	return cookies[0].Value
}

// SetSessionCookie puts the session cookie on the response to r. It replaces
// any Set-Cookie header already there.
func (c *Chain) SetSessionCookie(w http.ResponseWriter, r *http.Request, sessionID string) {
	c.writeSessionCookie(w, r, sessionID, 0)
}

// ClearSessionCookie makes the browser drop the session cookie of r. It
// replaces any Set-Cookie header already on the response.
func (c *Chain) ClearSessionCookie(w http.ResponseWriter, r *http.Request) {
	c.writeSessionCookie(w, r, "", -1)
}

func (c *Chain) writeSessionCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	name, secure := c.cookieForm(r)
	cookie := &http.Cookie{ //nolint:gosec // Secure is off only on a loopback Host over plain HTTP, which does not leave the machine, or under the operator's insecure-transport opt-out
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		Secure:   secure,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	}
	w.Header().Set("Set-Cookie", cookie.String())
}

func (c *Chain) session(r *http.Request, access Access, _ storage.AuthState, extends bool) (Principal, bool, error) {
	cookies := c.sessionCookies(r)
	if len(cookies) == 0 {
		return Principal{}, false, nil
	}
	// Sortie sets one, so it cannot tell which of several is its own.
	if len(cookies) > 1 {
		return Principal{}, true, errStaleSession
	}

	idHash := sha256.Sum256([]byte(cookies[0].Value))
	session, live, err := c.liveSession(r.Context(), idHash)
	var role Role
	if err == nil && live {
		role, err = c.rootRole(r.Context(), session.PrincipalID)
	}
	switch {
	case err != nil && access == AllowAnyone:
		// The path is served without the store, and the cookie stays because
		// nothing says it is bad.
		c.logger.ErrorContext(r.Context(), "failed to read authentication state",
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Any("error", err))
		return Principal{}, false, nil
	case err != nil:
		return Principal{}, true, err
	case !live:
		return Principal{}, true, errStaleSession
	}

	// The browser sends the cookie by itself, and [http.CrossOriginProtection]
	// lets a request pass when neither header says where it comes from.
	if access != AllowAnyone && lacksOrigin(r) {
		return Principal{}, true, ErrOriginRequired
	}

	if extends {
		c.touch(r.Context(), idHash, session)
	}
	return Principal{ID: session.PrincipalID, Role: role, Method: session.Method}, true, nil
}

// lacksOrigin reports a request that may change state and names no origin.
func lacksOrigin(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	default:
		return r.Header.Get("Sec-Fetch-Site") == "" && r.Header.Get("Origin") == ""
	}
}

func isSessionMethod(method string) bool {
	return method == methodPassword
}

// liveSession treats a session of an unknown method as dead, because such a
// method grants nothing.
func (c *Chain) liveSession(ctx context.Context, idHash [sha256.Size]byte) (storage.AuthSession, bool, error) {
	now := c.now()
	session, found, err := c.reads.GetAuthSession(ctx, idHash, now)
	if err != nil {
		return storage.AuthSession{}, false, fmt.Errorf("read session: %w", err)
	}
	live := found && isSessionMethod(session.Method) && now.Sub(session.LastUsedAt) < sessionIdleTimeout
	return session, live, nil
}

func (c *Chain) rootRole(ctx context.Context, principalID string) (Role, error) {
	bindings, err := c.reads.ListRoleBindings(ctx, principalID)
	if err != nil {
		return 0, fmt.Errorf("read role bindings: %w", err)
	}
	for _, binding := range bindings {
		if binding.ScopeID == storage.RootScopeID {
			role, _ := ParseRole(binding.Role)
			return role, nil
		}
	}
	return 0, nil
}

func (c *Chain) touch(ctx context.Context, idHash [sha256.Size]byte, session storage.AuthSession) {
	now := c.now()
	if now.Sub(session.LastUsedAt) < touchInterval {
		return
	}
	if err := c.uses.TouchAuthSession(ctx, idHash, now, now.Add(-touchInterval)); err != nil {
		c.logger.WarnContext(ctx, "failed to record session use",
			slog.String("principal_id", session.PrincipalID),
			slog.String("auth_method", session.Method),
			slog.Any("error", err))
	}
}
