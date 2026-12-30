package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/sortie-ai/sortie/internal/redact"
	"github.com/sortie-ai/sortie/internal/storage"
)

// APITokenPrefix is the type prefix of a service account's API token.
const APITokenPrefix = "sortie_sa"

const (
	tokenLead           = APITokenPrefix + "_"
	tokenRandomBytes    = 20
	tokenChecksumDigits = 2 * crc32.Size
	tokenLength         = len(tokenLead) + 2*tokenRandomBytes + tokenChecksumDigits

	tokenUseInterval = time.Minute
)

// Every process that can log a token masks it from its first record, also one
// that never builds a [Chain].
func init() { redact.AddTokenPrefix(tokenLead) }

// The length is fixed for secret scanners, which [rand.Text] does not promise,
// and hexadecimal digits let a tool outside Sortie check and make a token.
func newAPIToken() string {
	var random [tokenRandomBytes]byte
	rand.Read(random[:])
	body := tokenLead + hex.EncodeToString(random[:])
	return body + tokenChecksum(body)
}

func tokenChecksum(body string) string {
	return fmt.Sprintf("%08x", crc32.ChecksumIEEE([]byte(body)))
}

func wellFormedAPIToken(value string) bool {
	if len(value) != tokenLength || !strings.HasPrefix(value, tokenLead) {
		return false
	}
	body := value[:tokenLength-tokenChecksumDigits]
	return value[len(body):] == tokenChecksum(body)
}

// Any other value is someone else's, such as the JWT of a proxy, and must not
// change how the request is answered.
func bearerTokens(r *http.Request) []string {
	var tokens []string
	for _, value := range r.Header.Values("Authorization") {
		scheme, rest, _ := strings.Cut(value, " ")
		rest = strings.TrimLeft(rest, " ")
		if strings.EqualFold(scheme, "Bearer") && strings.HasPrefix(rest, tokenLead) {
			tokens = append(tokens, rest)
		}
	}
	return tokens
}

func (c *Chain) apiToken(r *http.Request, access Access) (p Principal, mine bool, err error) {
	// An ended token in the headers of a probe must not fail it.
	if access == AllowAnyone {
		return Principal{}, false, nil
	}
	tokens := bearerTokens(r)
	if len(tokens) == 0 {
		return Principal{}, false, nil
	}
	// Sortie cannot tell which of several is meant.
	if len(tokens) > 1 || !wellFormedAPIToken(tokens[0]) {
		return Principal{}, true, ErrTokenNotValid
	}

	now := c.now()
	token, found, err := c.reads.GetAPIToken(r.Context(), sha256.Sum256([]byte(tokens[0])), now)
	if err != nil {
		return Principal{}, true, fmt.Errorf("read API token: %w", err)
	}
	if !found {
		return Principal{}, true, ErrTokenNotValid
	}
	role, err := c.rootRole(r.Context(), token.PrincipalID)
	if err != nil {
		return Principal{}, true, err
	}
	if token.RoleCap != "" {
		// An unknown cap parses to the zero Role, so it grants nothing.
		roleCap, _ := ParseRole(token.RoleCap)
		role = min(role, roleCap)
	}

	c.recordTokenUse(r.Context(), token, now)
	return Principal{ID: token.PrincipalID, Role: role, Method: methodAPIToken}, true, nil
}

// The write runs in the request, because a goroutine would wait for the same
// connection and hide its failure.
func (c *Chain) recordTokenUse(ctx context.Context, token storage.APIToken, now time.Time) {
	if now.Sub(token.LastUsedAt) < tokenUseInterval {
		return
	}
	writeCtx, cancel := context.WithTimeout(ctx, touchTimeout)
	defer cancel()
	if err := c.uses.TouchAPIToken(writeCtx, token.ID, now, now.Add(-tokenUseInterval)); err != nil {
		c.logger.WarnContext(ctx, "failed to record API token use",
			slog.String("principal_id", token.PrincipalID),
			slog.String("auth_method", methodAPIToken),
			slog.Any("error", err))
	}
}
