package auth

import (
	"context"
	"crypto/sha256"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// The kinds of a refused credential, as the log names them.
const (
	CredentialAPIToken       = "api_token"
	CredentialSessionCookie  = "session_cookie"
	CredentialPassword       = "password"
	CredentialSingleUseToken = "single_use_token"
)

// What a forwarding header, or the listed peer that sent it, says about the
// scheme of a request.
const (
	reportNone  = "none"
	reportHTTPS = "https"
	reportHTTP  = "http"
	reportOther = "other"
)

const (
	refusalInterval       = time.Second
	refusalRepeatInterval = time.Minute
	tokenNameTimeout      = time.Second
)

// RefusedCredential describes a credential that a request presents over a
// transport that does not protect it. It holds no text of the credential.
type RefusedCredential struct {
	facts      refusalFacts
	peerAddr   netip.Addr // zero when the request has no peer address
	namesToken bool       // the digest is of one well-formed API token
}

// refusalFacts has to stay comparable, because equal facts are one repeated
// refusal.
type refusalFacts struct {
	peer            string
	listed          bool
	xForwardedProto string
	forwarded       string
	kind            string
	digest          [sha256.Size]byte // zero for a credential in the body
}

type refusalRecord struct {
	at    time.Time
	facts refusalFacts
}

// judgeTransport is the only judge of a transport. accepted says whether a
// credential of r may be used, and secure whether the connection of its sender
// counts as HTTPS, which decides the form of the session cookie.
func (c *Chain) judgeTransport(r *http.Request) (accepted, secure bool) {
	// A listed proxy knows the first hop, which TLS and Host say nothing about.
	if _, listed := c.peerOf(r); listed {
		switch peerReport(headerReports(r.Header)) {
		case reportHTTPS:
			return true, true
		case reportOther:
			if c.settings.AllowInsecureTransport {
				return true, false
			}
			return false, !namesLoopback(r.Host)
		}
	}

	switch {
	case r.TLS != nil:
		return true, true
	case namesLoopback(r.Host) || c.settings.AllowInsecureTransport:
		return true, false
	default:
		return false, true
	}
}

func (c *Chain) peerOf(r *http.Request) (peer netip.Addr, listed bool) {
	addrPort, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}, false
	}
	// Contains is false for a mapped address in an IPv4 range and for every
	// address with a zone.
	peer = addrPort.Addr().Unmap().WithZone("")
	return peer, slices.ContainsFunc(c.settings.TrustedProxies, func(trusted netip.Prefix) bool {
		return trusted.Contains(peer)
	})
}

func headerReports(header http.Header) (xForwardedProto, forwarded string) {
	var schemes []string
	for _, line := range header.Values("X-Forwarded-Proto") {
		for value := range strings.SplitSeq(line, ",") {
			if value = trimBlanks(value); value != "" {
				schemes = append(schemes, value)
			}
		}
	}

	var protos []string
	for _, line := range header.Values("Forwarded") {
		values, wellFormed := forwardedProtos(line)
		protos = append(protos, values...)
		if !wellFormed {
			// It names no scheme, so a malformed line vouches for none.
			protos = append(protos, "")
		}
	}

	return headerReport(schemes), headerReport(protos)
}

func headerReport(schemes []string) string {
	if len(schemes) == 0 {
		return reportNone
	}
	for _, report := range []string{reportHTTPS, reportHTTP} {
		differs := func(scheme string) bool { return !strings.EqualFold(scheme, report) }
		if !slices.ContainsFunc(schemes, differs) {
			return report
		}
	}
	return reportOther
}

func peerReport(xForwardedProto, forwarded string) string {
	vouches := func(report string) bool { return report == reportHTTPS || report == reportNone }
	switch {
	case xForwardedProto == reportNone && forwarded == reportNone:
		return reportNone
	case vouches(xForwardedProto) && vouches(forwarded):
		return reportHTTPS
	default:
		return reportOther
	}
}

func forwardedProtos(line string) (protos []string, wellFormed bool) {
	for rest := line; ; {
		end := strings.IndexAny(rest, `=,;"`)
		if end < 0 {
			return protos, trimBlanks(rest) == ""
		}
		if rest[end] != '=' {
			if rest[end] == '"' || trimBlanks(rest[:end]) != "" {
				return protos, false
			}
			rest = rest[end+1:]
			continue
		}

		name := trimBlanks(rest[:end])
		value, after, ok := cutForwardedValue(rest[end+1:])
		if !ok || name == "" {
			return protos, false
		}
		if strings.EqualFold(name, "proto") {
			protos = append(protos, value)
		}
		rest = after
	}
}

func cutForwardedValue(s string) (value, rest string, ok bool) {
	s = strings.TrimLeft(s, " \t")
	if quoted, found := strings.CutPrefix(s, `"`); found {
		value, rest, ok = cutQuotedString(quoted)
		rest = strings.TrimLeft(rest, " \t")
		return value, rest, ok && (rest == "" || rest[0] == ',' || rest[0] == ';')
	}

	end := strings.IndexAny(s, ",;")
	if end < 0 {
		end = len(s)
	}
	value = trimBlanks(s[:end])
	return value, s[end:], value != "" && !strings.Contains(value, `"`)
}

func cutQuotedString(afterQuote string) (value, rest string, closed bool) {
	var unquoted strings.Builder
	for i := 0; i < len(afterQuote); i++ {
		switch afterQuote[i] {
		case '"':
			return unquoted.String(), afterQuote[i+1:], true
		case '\\':
			i++
			if i == len(afterQuote) {
				return "", "", false
			}
		}
		unquoted.WriteByte(afterQuote[i])
	}
	return "", "", false
}

func trimBlanks(s string) string {
	return strings.Trim(s, " \t")
}

// RefusesCredential reports the credential that r presents to a route of the
// given access over a transport that does not protect it, and whether there is
// one. inBody is the kind of credential that a POST to the route carries in its
// body, empty for a route that takes none there. It reads no body and no store.
func (c *Chain) RefusesCredential(r *http.Request, access Access, inBody string) (RefusedCredential, bool) {
	if _, decided := c.resolveWithoutStore(r, access); decided {
		return RefusedCredential{}, false
	}
	if accepted, _ := c.judgeTransport(r); accepted {
		return RefusedCredential{}, false
	}
	kind, secrets := c.presentedCredential(r, access, inBody)
	if kind == "" {
		return RefusedCredential{}, false
	}

	peer, listed := c.peerOf(r)
	xForwardedProto, forwarded := headerReports(r.Header)
	refused := RefusedCredential{
		facts: refusalFacts{
			peer:            r.RemoteAddr,
			listed:          listed,
			xForwardedProto: xForwardedProto,
			forwarded:       forwarded,
			kind:            kind,
		},
		peerAddr:   peer,
		namesToken: kind == CredentialAPIToken && len(secrets) == 1 && wellFormedAPIToken(secrets[0]),
	}
	if peer.IsValid() {
		refused.facts.peer = peer.String()
	}
	if len(secrets) > 0 {
		refused.facts.digest = sha256.Sum256([]byte(strings.Join(secrets, "\n")))
	}
	return refused, true
}

func (c *Chain) presentedCredential(r *http.Request, access Access, inBody string) (kind string, secrets []string) {
	switch {
	case inBody != "" && r.Method == http.MethodPost:
		return inBody, nil
	case inBody == "" && access == AllowAnyone:
		return "", nil
	case inBody == "":
		if tokens := bearerTokens(r); len(tokens) > 0 {
			return CredentialAPIToken, tokens
		}
	}

	for _, cookie := range c.expectedCookies(r) {
		secrets = append(secrets, cookie.Value)
	}
	if len(secrets) == 0 {
		return "", nil
	}
	return CredentialSessionCookie, secrets
}

// LogRefusedCredential records a refusal without making its caller wait, and
// limits the number of records. Call it after the answer is written.
func (c *Chain) LogRefusedCredential(refused RefusedCredential) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.closed {
		return
	}
	now := c.now()
	if !c.lastRefusal.at.IsZero() {
		since := now.Sub(c.lastRefusal.at)
		if since < refusalInterval || refused.facts == c.lastRefusal.facts && since < refusalRepeatInterval {
			return
		}
	}
	c.lastRefusal = refusalRecord{at: now, facts: refused.facts}
	// Registered under the mutex, so that Close misses none.
	c.lookups.Go(func() { c.nameAndLog(refused, now) })
}

func (c *Chain) nameAndLog(refused RefusedCredential, now time.Time) {
	facts := refused.facts
	attrs := []slog.Attr{
		slog.String("peer", facts.peer),
		slog.Bool("listed", facts.listed),
		slog.String("x_forwarded_proto", facts.xForwardedProto),
		slog.String("forwarded", facts.forwarded),
		slog.String("credential", facts.kind),
	}
	if refused.namesToken {
		if id, found := c.tokenID(facts.digest, now); found {
			attrs = append(attrs, slog.String("token_id", id))
		}
	}
	attrs = append(attrs, slog.String("remedy", remedyFor(refused)))
	c.logger.LogAttrs(context.Background(), slog.LevelWarn, "credential refused over insecure transport", attrs...)
}

// tokenID records no use of the token, because the refusal used none.
func (c *Chain) tokenID(hash [sha256.Size]byte, now time.Time) (id string, found bool) {
	ctx, cancel := context.WithTimeout(c.lookupContext, tokenNameTimeout)
	defer cancel()
	token, found, err := c.reads.GetAPIToken(ctx, hash, now)
	if err != nil || !found {
		return "", false
	}
	return token.ID, true
}

func remedyFor(refused RefusedCredential) string {
	report := peerReport(refused.facts.xForwardedProto, refused.facts.forwarded)
	if refused.facts.listed {
		if report == reportNone {
			return "if your proxy sent this, let it send X-Forwarded-Proto: https with each request that it received over HTTPS; any other client has to use HTTPS"
		}
		return "send credentials to the HTTPS address of the proxy, and let it pass on the scheme that the client used"
	}

	remedy := listingRemedy(refused.peerAddr)
	switch report {
	case reportNone:
		return remedy + "; let the proxy send X-Forwarded-Proto: https; any other client has to use HTTPS"
	case reportOther:
		return remedy + "; send credentials to the HTTPS address of the proxy"
	default:
		return remedy
	}
}

func listingRemedy(peer netip.Addr) string {
	network, found := proxyNetwork(peer)
	if !found {
		return "if your proxy sent this, add the address range of its network to server.trusted_proxies and restart Sortie; a single address stops matching when the proxy moves"
	}
	// YAML refuses an unquoted IPv6 range, and the log escapes double quotes.
	remedy := "if your proxy sent this, add it with server.trusted_proxies: ['" + network.String() + "'] and restart Sortie"
	if !peer.IsLoopback() {
		remedy += "; in Kubernetes use the pod range of the cluster instead"
	}
	return remedy
}

// The interfaces are read each time, because a container can join a network
// after the start.
func proxyNetwork(peer netip.Addr) (narrowest netip.Prefix, found bool) {
	if !peer.IsLoopback() && !peer.IsPrivate() {
		return netip.Prefix{}, false
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return netip.Prefix{}, false
	}
	for _, addr := range addrs {
		network, err := netip.ParsePrefix(addr.String())
		// A network of one address would stop matching when a proxy moves.
		if err != nil || !network.Contains(peer) || network.IsSingleIP() && !peer.IsLoopback() {
			continue
		}
		if !narrowest.IsValid() || network.Bits() > narrowest.Bits() {
			narrowest = network.Masked()
		}
	}
	return narrowest, narrowest.IsValid()
}
