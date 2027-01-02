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

// PersonalTokenPrefix is the type prefix of a user's API token.
const PersonalTokenPrefix = "sortie_pat"

const (
	tokenRandomBytes    = 20
	tokenChecksumDigits = 2 * crc32.Size

	tokenUseInterval = time.Minute
)

// Recognition and masking both read this list, so that no prefix is recognized
// and left unmasked.
var tokenPrefixes = []string{APITokenPrefix, PersonalTokenPrefix}

// Every process that can log a token masks it from its first record, also one
// that never builds a [Chain].
func init() {
	for _, prefix := range tokenPrefixes {
		redact.AddTokenPrefix(prefix + "_")
	}
}

// HasTokenPrefix reports whether value starts with the type prefix of any kind
// of owner and an underscore.
func HasTokenPrefix(value string) bool {
	_, ok := leadOf(value)
	return ok
}

// leadOf returns the type prefix and underscore that value starts with.
func leadOf(value string) (lead string, ok bool) {
	for _, prefix := range tokenPrefixes {
		if lead = prefix + "_"; strings.HasPrefix(value, lead) {
			return lead, true
		}
	}
	return "", false
}

// The length is fixed for secret scanners, which [rand.Text] does not promise,
// and hexadecimal digits let a tool outside Sortie check and make a token.
func newAPIToken(prefix string) string {
	var random [tokenRandomBytes]byte
	rand.Read(random[:])
	body := prefix + "_" + hex.EncodeToString(random[:])
	return body + tokenChecksum(body)
}

// GenerateServiceAccountToken returns a new API token of a service account,
// which nothing has stored.
func GenerateServiceAccountToken() string {
	return newAPIToken(APITokenPrefix)
}

func tokenChecksum(body string) string {
	return fmt.Sprintf("%08x", crc32.ChecksumIEEE([]byte(body)))
}

func wellFormedAPIToken(value string) bool {
	lead, ok := leadOf(value)
	if !ok || len(value) != len(lead)+2*tokenRandomBytes+tokenChecksumDigits {
		return false
	}
	notHex := func(r rune) bool { return !strings.ContainsRune("0123456789abcdef", r) }
	if strings.ContainsFunc(value[len(lead):], notHex) {
		return false
	}
	body := value[:len(value)-tokenChecksumDigits]
	return value[len(body):] == tokenChecksum(body)
}

// Any other value is someone else's, such as the JWT of a proxy, and must not
// change how the request is answered.
func bearerTokens(r *http.Request) []string {
	var tokens []string
	for _, value := range r.Header.Values("Authorization") {
		scheme, rest, _ := strings.Cut(value, " ")
		rest = strings.TrimLeft(rest, " ")
		if strings.EqualFold(scheme, "Bearer") && HasTokenPrefix(rest) {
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
	if err := c.uses.TouchAPIToken(ctx, token.ID, now, now.Add(-tokenUseInterval)); err != nil {
		c.logger.WarnContext(ctx, "failed to record API token use",
			slog.String("principal_id", token.PrincipalID),
			slog.String("auth_method", methodAPIToken),
			slog.Any("error", err))
	}
}
