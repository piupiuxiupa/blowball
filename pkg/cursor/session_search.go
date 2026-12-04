package cursor

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const SessionSearchCursorVersion = 1

var ErrInvalidSessionSearchCursor = errors.New("invalid session search cursor")

// SessionSearchCursor binds a keyset position to one normalized query. The
// timestamp uses time.Time's RFC3339Nano JSON representation so database
// fractional-second precision survives a round trip.
type SessionSearchCursor struct {
	Version    int       `json:"v"`
	QueryHash  string    `json:"q"`
	UpdateTime time.Time `json:"update_time"`
	SessionID  string    `json:"session_id"`
}

// SessionSearchQueryHash returns the cursor binding for trimmed q.
func SessionSearchQueryHash(query string) string {
	digest := sha256.Sum256([]byte(strings.TrimSpace(query)))
	return hex.EncodeToString(digest[:])
}

// EncodeSessionSearch encodes a validated cursor as unpadded base64url JSON.
func EncodeSessionSearch(c SessionSearchCursor) (string, error) {
	if err := validateSessionSearchCursor(c); err != nil {
		return "", err
	}
	c.UpdateTime = c.UpdateTime.UTC()
	raw, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("%w: marshal: %v", ErrInvalidSessionSearchCursor, err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// DecodeSessionSearch decodes token and verifies its query binding. An empty
// token is the first page and returns the zero cursor.
func DecodeSessionSearch(token, query string) (SessionSearchCursor, error) {
	if token == "" {
		return SessionSearchCursor{}, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return SessionSearchCursor{}, fmt.Errorf("%w: base64", ErrInvalidSessionSearchCursor)
	}

	var c SessionSearchCursor
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&c); err != nil {
		return SessionSearchCursor{}, fmt.Errorf("%w: json", ErrInvalidSessionSearchCursor)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return SessionSearchCursor{}, fmt.Errorf("%w: trailing json", ErrInvalidSessionSearchCursor)
	}
	if err := validateSessionSearchCursor(c); err != nil {
		return SessionSearchCursor{}, err
	}
	if c.QueryHash != SessionSearchQueryHash(query) {
		return SessionSearchCursor{}, fmt.Errorf("%w: query mismatch", ErrInvalidSessionSearchCursor)
	}
	c.UpdateTime = c.UpdateTime.UTC()
	return c, nil
}

func validateSessionSearchCursor(c SessionSearchCursor) error {
	if c.Version != SessionSearchCursorVersion ||
		c.QueryHash == "" ||
		len(c.QueryHash) != sha256.Size*2 ||
		c.SessionID == "" ||
		strings.TrimSpace(c.SessionID) != c.SessionID ||
		c.UpdateTime.IsZero() {
		return ErrInvalidSessionSearchCursor
	}
	if _, err := hex.DecodeString(c.QueryHash); err != nil {
		return fmt.Errorf("%w: query hash", ErrInvalidSessionSearchCursor)
	}
	return nil
}
