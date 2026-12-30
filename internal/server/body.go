package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"unicode/utf8"
)

// maxBodyBytes holds the longest password written as JSON escapes beside the
// longest user name.
const maxBodyBytes = 8 << 10

const invalidBodyMessage = "The request body must be one JSON object in UTF-8 with only the members this route takes."

// readBody decodes the JSON body of r into dst, which points to a struct of
// strings and, for optional members, string pointers. When it refuses the body,
// it has written the answer and returns false.
func (s *Server) readBody(w http.ResponseWriter, r *http.Request, dst any) (ok bool) {
	// Parameters are ignored, so their errors are too: a type that does not
	// parse comes back empty.
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		s.refuse(w, r, http.StatusUnsupportedMediaType, "unsupported_media_type",
			"The request body must be application/json.")
		return false
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		s.refuse(w, r, http.StatusRequestEntityTooLarge, "body_too_large",
			"The request body is larger than 8 KiB.")
		return false
	}
	if err != nil || !decodeOneValue(body, dst) {
		s.refuse(w, r, http.StatusBadRequest, "invalid_body", invalidBodyMessage)
		return false
	}
	return true
}

// decodeOneValue reports whether body is one JSON object of strings that dst
// takes whole.
// The decoder's error stays here, because it quotes an unknown member name, and
// a client that swaps a name and a value puts the password there.
func decodeOneValue(body []byte, dst any) bool {
	// The decoder would replace invalid bytes silently and weaken a password.
	if !utf8.Valid(body) {
		return false
	}
	// Decoded into dst alone, a null would pass as an empty string or as an
	// absent member.
	var members map[string]*string
	if json.Unmarshal(body, &members) != nil || members == nil {
		return false
	}
	for _, value := range members {
		if value == nil {
			return false
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	return decoder.Decode(dst) == nil
}
