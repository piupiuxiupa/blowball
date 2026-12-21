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

	"github.com/lush/blowball/pkg/model"
)

const (
	ScheduledTaskSearchCursorVersion    = 1
	ScheduledSessionSearchCursorVersion = 1
)

var ErrInvalidScheduledSearchCursor = errors.New("invalid scheduled search cursor")

// ScheduledTaskSearchCursor binds a task keyset position to one normalized
// query. The timestamp uses time.Time's RFC3339Nano JSON representation so
// database fractional-second precision survives a round trip.
type ScheduledTaskSearchCursor struct {
	Version    int       `json:"v"`
	QueryHash  string    `json:"q"`
	UpdateTime time.Time `json:"update_time"`
	TaskID     string    `json:"task_id"`
}

// ScheduledSessionSearchCursor binds a scheduled-session keyset position to
// the complete normalized query fingerprint (q, scope and optional task_id).
type ScheduledSessionSearchCursor struct {
	Version    int       `json:"v"`
	QueryHash  string    `json:"q"`
	Scope      string    `json:"scope"`
	TaskID     string    `json:"task_id"`
	UpdateTime time.Time `json:"update_time"`
	SessionID  string    `json:"session_id"`
}

// ScheduledTaskSearchQueryHash returns the cursor binding for trimmed q.
func ScheduledTaskSearchQueryHash(query string) string {
	return scheduledSearchHash(strings.TrimSpace(query))
}

// ScheduledSessionSearchQueryHash returns the cursor binding for trimmed q,
// the exact scope and the trimmed optional task filter.
func ScheduledSessionSearchQueryHash(query, scope, taskID string) string {
	return scheduledSearchHash(scope, strings.TrimSpace(taskID), strings.TrimSpace(query))
}

func scheduledSearchHash(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		_, _ = fmt.Fprintf(h, "%d:%s", len(part), part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// EncodeScheduledTaskSearch encodes a validated task cursor as unpadded
// base64url JSON.
func EncodeScheduledTaskSearch(c ScheduledTaskSearchCursor) (string, error) {
	if err := validateScheduledTaskSearchCursor(c); err != nil {
		return "", err
	}
	c.UpdateTime = c.UpdateTime.UTC()
	raw, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("%w: marshal: %v", ErrInvalidScheduledSearchCursor, err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// DecodeScheduledTaskSearch decodes token and verifies its query binding. An
// empty token is the first page and returns the zero cursor.
func DecodeScheduledTaskSearch(token, query string) (ScheduledTaskSearchCursor, error) {
	if token == "" {
		return ScheduledTaskSearchCursor{}, nil
	}
	var c ScheduledTaskSearchCursor
	if err := decodeScheduledCursor(token, &c); err != nil {
		return ScheduledTaskSearchCursor{}, err
	}
	if err := validateScheduledTaskSearchCursor(c); err != nil {
		return ScheduledTaskSearchCursor{}, err
	}
	if c.QueryHash != ScheduledTaskSearchQueryHash(query) {
		return ScheduledTaskSearchCursor{}, fmt.Errorf("%w: query mismatch", ErrInvalidScheduledSearchCursor)
	}
	c.UpdateTime = c.UpdateTime.UTC()
	return c, nil
}

// EncodeScheduledSessionSearch encodes a validated session cursor as unpadded
// base64url JSON.
func EncodeScheduledSessionSearch(c ScheduledSessionSearchCursor) (string, error) {
	if err := validateScheduledSessionSearchCursor(c); err != nil {
		return "", err
	}
	c.UpdateTime = c.UpdateTime.UTC()
	raw, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("%w: marshal: %v", ErrInvalidScheduledSearchCursor, err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// DecodeScheduledSessionSearch decodes token and verifies its complete query
// binding. An empty token is the first page and returns the zero cursor.
func DecodeScheduledSessionSearch(token, query, scope, taskID string) (ScheduledSessionSearchCursor, error) {
	if token == "" {
		return ScheduledSessionSearchCursor{}, nil
	}
	var c ScheduledSessionSearchCursor
	if err := decodeScheduledCursor(token, &c); err != nil {
		return ScheduledSessionSearchCursor{}, err
	}
	if err := validateScheduledSessionSearchCursor(c); err != nil {
		return ScheduledSessionSearchCursor{}, err
	}
	trimmedTaskID := strings.TrimSpace(taskID)
	if c.Scope != scope || c.TaskID != trimmedTaskID ||
		c.QueryHash != ScheduledSessionSearchQueryHash(query, scope, trimmedTaskID) {
		return ScheduledSessionSearchCursor{}, fmt.Errorf("%w: query mismatch", ErrInvalidScheduledSearchCursor)
	}
	c.UpdateTime = c.UpdateTime.UTC()
	return c, nil
}

func decodeScheduledCursor(token string, dst any) error {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return fmt.Errorf("%w: base64", ErrInvalidScheduledSearchCursor)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return fmt.Errorf("%w: json", ErrInvalidScheduledSearchCursor)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: trailing json", ErrInvalidScheduledSearchCursor)
	}
	return nil
}

func validateScheduledTaskSearchCursor(c ScheduledTaskSearchCursor) error {
	if c.Version != ScheduledTaskSearchCursorVersion ||
		c.UpdateTime.IsZero() ||
		c.TaskID == "" ||
		strings.TrimSpace(c.TaskID) != c.TaskID {
		return ErrInvalidScheduledSearchCursor
	}
	return validateScheduledQueryHash(c.QueryHash)
}

func validateScheduledSessionSearchCursor(c ScheduledSessionSearchCursor) error {
	if c.Version != ScheduledSessionSearchCursorVersion ||
		c.UpdateTime.IsZero() ||
		c.SessionID == "" ||
		strings.TrimSpace(c.SessionID) != c.SessionID ||
		strings.TrimSpace(c.TaskID) != c.TaskID {
		return ErrInvalidScheduledSearchCursor
	}
	if _, err := model.NormalizeScheduledSessionSearchScope(c.Scope); err != nil {
		return fmt.Errorf("%w: scope", ErrInvalidScheduledSearchCursor)
	}
	return validateScheduledQueryHash(c.QueryHash)
}

func validateScheduledQueryHash(hash string) error {
	if hash == "" || len(hash) != sha256.Size*2 {
		return ErrInvalidScheduledSearchCursor
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return fmt.Errorf("%w: query hash", ErrInvalidScheduledSearchCursor)
	}
	return nil
}