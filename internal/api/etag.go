package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

const ifMatchHeader = "If-Match"

// entityTag is the strong tag of a representation.
func entityTag(data []byte) string {
	sum := sha256.Sum256(data)
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

// writeTagged is writeJSON for a single resource, whose tag it sends.
func (s *server) writeTagged(w http.ResponseWriter, r *http.Request, status int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		s.fail(w, r, fmt.Errorf("encode response: %w", err))
		return
	}
	w.Header().Set("ETag", entityTag(data))
	send(w, status, data)
}

// checkIfMatch applies the request's If-Match, if it has one, to the current
// representation of the resource.
func checkIfMatch(r *http.Request, current any) error {
	values := r.Header.Values(ifMatchHeader)
	if len(values) == 0 {
		return nil
	}
	data, err := json.Marshal(current)
	if err != nil {
		return fmt.Errorf("encode the current representation: %w", err)
	}
	tag := entityTag(data)
	for _, value := range values {
		for candidate := range strings.SplitSeq(value, ",") {
			if c := strings.TrimSpace(candidate); c == "*" || c == tag {
				return nil
			}
		}
	}
	return fmt.Errorf("the resource changed since it was read: %w", ErrVersionMismatch)
}
