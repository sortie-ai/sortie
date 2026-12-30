package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
	"golang.org/x/text/unicode/norm"
)

// Bounds of a new password, in code points of its normalized form.
const (
	minPasswordLength = 15
	maxPasswordLength = 256
)

const (
	argonMemoryKiB = 19456
	argonPasses    = 2
	argonLanes     = 1
	saltLength     = 16
	tagLength      = 32

	// Stored passwords carry this prefix, so a release that raises the
	// parameters has to keep reading it or their users cannot sign in.
	hashPrefix = "$argon2id$v=19$m=19456,t=2,p=1$"
)

// ErrPasswordLength reports a new password that is too short or too long.
var ErrPasswordLength = errors.New("password length is out of bounds")

var errMalformedHash = errors.New("stored password hash is malformed")

var hashEncoding = base64.RawStdEncoding.Strict()

// decoyHash is what a sign-in without an account is checked against.
var decoyHash = encodeHash(make([]byte, saltLength), make([]byte, tagLength))

func checkNewPassword(password string) error {
	length := utf8.RuneCountInString(normalizePassword(password))
	if length < minPasswordLength || length > maxPasswordLength {
		return ErrPasswordLength
	}
	return nil
}

// hashPassword returns the form of password that the store keeps. It costs
// argonMemoryKiB of memory, so the caller bounds how many run at once.
func hashPassword(password string) string {
	salt := make([]byte, saltLength)
	rand.Read(salt)
	return encodeHash(salt, deriveTag(password, salt))
}

// verifyPassword reports whether password matches encoded. An encoded value in
// any other form than hashPassword returns is an error. It costs what
// hashPassword costs.
func verifyPassword(encoded, password string) (matches bool, err error) {
	salt, tag, err := decodeHash(encoded)
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(deriveTag(password, salt), tag) == 1, nil
}

// One password typed on two keyboards can differ in bytes without this.
func normalizePassword(password string) string {
	return norm.NFC.String(password)
}

func deriveTag(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(normalizePassword(password)), salt, argonPasses, argonMemoryKiB, argonLanes, tagLength)
}

func encodeHash(salt, tag []byte) string {
	return hashPrefix + hashEncoding.EncodeToString(salt) + "$" + hashEncoding.EncodeToString(tag)
}

func decodeHash(encoded string) (salt, tag []byte, err error) {
	rest, prefixed := strings.CutPrefix(encoded, hashPrefix)
	saltText, tagText, separated := strings.Cut(rest, "$")
	salt, saltOK := decodeExactly(saltText, saltLength)
	tag, tagOK := decodeExactly(tagText, tagLength)
	if !prefixed || !separated || !saltOK || !tagOK {
		return nil, nil, errMalformedHash
	}
	return salt, tag, nil
}

// decodeExactly checks both lengths because the decoder skips CR and LF, in
// strict mode too.
func decodeExactly(text string, length int) ([]byte, bool) {
	if len(text) != hashEncoding.EncodedLen(length) {
		return nil, false
	}
	decoded, err := hashEncoding.DecodeString(text)
	return decoded, err == nil && len(decoded) == length
}
