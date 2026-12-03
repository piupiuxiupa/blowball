package model

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// DefaultSessionContentSearchLimit is used when the request omits limit.
	DefaultSessionContentSearchLimit = 20
	// MinSessionContentSearchQueryRunes matches the default ngram token size.
	MinSessionContentSearchQueryRunes = 2
	MaxSessionContentSearchQueryRunes = 100
	MaxSessionContentSearchLimit      = 100
	SessionContentSearchSnippetRunes  = 240
)

var (
	ErrInvalidSessionContentSearchQuery = errors.New("invalid session content search query")
	ErrInvalidSessionContentSearchLimit = errors.New("invalid session content search limit")
)

// SessionContentSearchRequest is the typed request after HTTP query parsing.
// Limit zero means omitted; the HTTP adapter rejects an explicitly supplied
// zero before constructing this request.
type SessionContentSearchRequest struct {
	Query  string
	Limit  int
	Cursor string
}

// SessionContentSearchParams contains only validated values needed by MySQL.
// A zero AfterUpdateTime and empty AfterSessionID identify the first page.
type SessionContentSearchParams struct {
	Query           string
	Limit           int
	AfterUpdateTime time.Time
	AfterSessionID  string
}

// SessionContentSearchMatch identifies the representative message for a hit.
// Snippet is the only message-body-derived value exposed by the API.
type SessionContentSearchMatch struct {
	MessageID int64     `json:"message_id"`
	TraceID   string    `json:"trace_id"`
	MsgIndex  int       `json:"msg_index"`
	MsgTime   time.Time `json:"msg_time"`
	Role      string    `json:"role"`
	Snippet   string    `json:"snippet"`
}

// SessionContentSearchResult is one deduplicated session hit.
type SessionContentSearchResult struct {
	SessionID  string                    `json:"session_id"`
	Title      string                    `json:"title"`
	UpdateTime time.Time                 `json:"update_time"`
	Match      SessionContentSearchMatch `json:"match"`
}

// SessionContentSearchResponse deliberately has no exact count.
type SessionContentSearchResponse struct {
	Sessions   []SessionContentSearchResult `json:"sessions"`
	Limit      int                          `json:"limit"`
	NextCursor string                       `json:"next_cursor"`
}

// NormalizeSessionContentSearchQuery trims q and enforces its rune bounds.
func NormalizeSessionContentSearchQuery(raw string) (string, error) {
	query := strings.TrimSpace(raw)
	if !utf8.ValidString(query) {
		return "", ErrInvalidSessionContentSearchQuery
	}
	length := utf8.RuneCountInString(query)
	if length < MinSessionContentSearchQueryRunes || length > MaxSessionContentSearchQueryRunes {
		return "", ErrInvalidSessionContentSearchQuery
	}
	return query, nil
}

// NormalizeSessionContentSearchLimit applies the omitted-value default and
// enforces the inclusive page-size range.
func NormalizeSessionContentSearchLimit(limit int) (int, error) {
	if limit == 0 {
		return DefaultSessionContentSearchLimit, nil
	}
	if limit < 1 || limit > MaxSessionContentSearchLimit {
		return 0, ErrInvalidSessionContentSearchLimit
	}
	return limit, nil
}
