package model

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// DefaultScheduledSearchLimit is used when a scheduled search omits limit.
	DefaultScheduledSearchLimit = 20
	// MinScheduledSearchQueryRunes matches the default ngram token size.
	MinScheduledSearchQueryRunes = 2
	MaxScheduledSearchQueryRunes = 100
	MaxScheduledSearchLimit      = 100
	ScheduledSearchSnippetRunes  = 240
	// ScheduledSearchTimeout is the fixed storage deadline for scheduled search.
	ScheduledSearchTimeout = 5 * time.Second
	// MaxScheduledTaskSearchResponseBytes bounds the estimated serialized task
	// payload of one SearchTasks RPC page so it stays below gRPC's default 4 MiB
	// receive limit. A page may contain fewer tasks than limit; next_cursor
	// continues from the last returned task.
	MaxScheduledTaskSearchResponseBytes = 3 << 20
)

const (
	ScheduledSessionSearchScopeTitle   = "title"
	ScheduledSessionSearchScopeContent = "content"
)

// ScheduledSessionSearchScope selects the independent title or content search
// query. Only the exact lowercase values are accepted.
type ScheduledSessionSearchScope string

var (
	ErrInvalidScheduledSearchQuery     = errors.New("invalid scheduled search query")
	ErrInvalidScheduledSearchLimit     = errors.New("invalid scheduled search limit")
	ErrInvalidScheduledSearchScope     = errors.New("invalid scheduled search scope")
	ErrInvalidScheduledSearchTimeField = errors.New("invalid scheduled search time field")
	ErrInvalidScheduledSearchTimeRange = errors.New("invalid scheduled search time range")
	// ErrScheduledSearchUnavailable marks a bounded search that exceeded its
	// deadline or was canceled. The HTTP layer maps it to 503 SEARCH_UNAVAILABLE.
	ErrScheduledSearchUnavailable = errors.New("scheduled search unavailable")
)

// ScheduledTaskSearchRequest is the typed task search request after HTTP
// parsing. Limit zero means omitted.
type ScheduledTaskSearchRequest struct {
	Query  string
	Limit  int
	Cursor string
}

// ScheduledTaskSearchParams contains only validated values needed by the
// Scheduler store. A zero AfterUpdateTime and empty AfterTaskID identify the
// first page.
type ScheduledTaskSearchParams struct {
	Query           string
	Limit           int
	AfterUpdateTime time.Time
	AfterTaskID     string
}

// ScheduledTaskSearchResponse is one task search page. It deliberately has no
// exact count.
type ScheduledTaskSearchResponse struct {
	Tasks      []ScheduledTask `json:"tasks"`
	Limit      int             `json:"limit"`
	NextCursor string          `json:"next_cursor"`
}

// ScheduledSessionSearchRequest is the typed task-session search request after
// HTTP parsing. Limit zero means omitted; Scope is required. TimeField empty
// means update_time; ResultViewed zero means no state filter.
type ScheduledSessionSearchRequest struct {
	Query        string
	Scope        string
	TaskID       string
	TimeField    string
	StartTime    *time.Time
	EndTime      *time.Time
	ResultViewed ResultViewedFilter
	Limit        int
	Cursor       string
}

// ScheduledSessionSearchParams contains only validated values needed by the
// source-bound scheduled session store. TaskID is trimmed; empty means all
// owned task sessions. TimeField is create_time or update_time; bounds are
// half-open [StartTime, EndTime) and may be supplied independently.
type ScheduledSessionSearchParams struct {
	Query           string
	Scope           ScheduledSessionSearchScope
	TaskID          string
	TimeField       string
	StartTime       *time.Time
	EndTime         *time.Time
	ResultViewed    ResultViewedFilter
	Limit           int
	AfterUpdateTime time.Time
	AfterSessionID  string
}

// ScheduledSessionSearchMatch is the discriminated match payload. Title hits
// carry only type+snippet; content hits also carry the representative message
// location fields (pointer fields keep zero values such as msg_index=0
// present for content hits and absent for title hits).
type ScheduledSessionSearchMatch struct {
	Type      string     `json:"type"`
	Snippet   string     `json:"snippet"`
	MessageID *int64     `json:"message_id,omitempty"`
	TraceID   string     `json:"trace_id,omitempty"`
	MsgIndex  *int       `json:"msg_index,omitempty"`
	MsgTime   *time.Time `json:"msg_time,omitempty"`
	Role      string     `json:"role,omitempty"`
}

// ScheduledSessionSearchResult is one deduplicated task-session hit with its
// location fields and tri-state viewed state.
type ScheduledSessionSearchResult struct {
	SessionID    string                      `json:"session_id"`
	TaskID       string                      `json:"task_id"`
	OccurrenceID string                      `json:"occurrence_id"`
	RunID        string                      `json:"run_id"`
	Title        string                      `json:"title"`
	UpdateTime   time.Time                   `json:"update_time"`
	ResultViewed *bool                       `json:"result_viewed"`
	Match        ScheduledSessionSearchMatch `json:"match"`
}

// ScheduledSessionSearchResponse is one task-session search page with the
// exact distinct matching-session count computed before cursor pagination.
type ScheduledSessionSearchResponse struct {
	Sessions   []ScheduledSessionSearchResult `json:"sessions"`
	Count      int64                          `json:"count"`
	Limit      int                            `json:"limit"`
	NextCursor string                         `json:"next_cursor"`
}

// NewScheduledSessionTitleMatch builds a title match without any message
// fields.
func NewScheduledSessionTitleMatch(snippet string) ScheduledSessionSearchMatch {
	return ScheduledSessionSearchMatch{
		Type:    ScheduledSessionSearchScopeTitle,
		Snippet: snippet,
	}
}

// NewScheduledSessionContentMatch builds a content match for the
// representative message.
func NewScheduledSessionContentMatch(messageID int64, traceID string, msgIndex int, msgTime time.Time, role, snippet string) ScheduledSessionSearchMatch {
	id := messageID
	index := msgIndex
	at := msgTime.UTC()
	return ScheduledSessionSearchMatch{
		Type:      ScheduledSessionSearchScopeContent,
		Snippet:   snippet,
		MessageID: &id,
		TraceID:   traceID,
		MsgIndex:  &index,
		MsgTime:   &at,
		Role:      role,
	}
}

// NormalizeScheduledSearchQuery trims q and enforces its rune bounds.
func NormalizeScheduledSearchQuery(raw string) (string, error) {
	query := strings.TrimSpace(raw)
	if !utf8.ValidString(query) {
		return "", ErrInvalidScheduledSearchQuery
	}
	length := utf8.RuneCountInString(query)
	if length < MinScheduledSearchQueryRunes || length > MaxScheduledSearchQueryRunes {
		return "", ErrInvalidScheduledSearchQuery
	}
	return query, nil
}

// NormalizeScheduledSearchLimit applies the omitted-value default and enforces
// the inclusive page-size range.
func NormalizeScheduledSearchLimit(limit int) (int, error) {
	if limit == 0 {
		return DefaultScheduledSearchLimit, nil
	}
	if limit < 1 || limit > MaxScheduledSearchLimit {
		return 0, ErrInvalidScheduledSearchLimit
	}
	return limit, nil
}

// NormalizeScheduledSessionSearchScope accepts only the exact lowercase title
// or content scope. Missing, all and case variants are rejected.
func NormalizeScheduledSessionSearchScope(raw string) (ScheduledSessionSearchScope, error) {
	switch raw {
	case ScheduledSessionSearchScopeTitle:
		return ScheduledSessionSearchScopeTitle, nil
	case ScheduledSessionSearchScopeContent:
		return ScheduledSessionSearchScopeContent, nil
	default:
		return "", ErrInvalidScheduledSearchScope
	}
}

// NormalizeScheduledSessionSearchTaskID trims the optional task filter; empty
// means no task restriction.
func NormalizeScheduledSessionSearchTaskID(raw string) string {
	return strings.TrimSpace(raw)
}

// NormalizeScheduledSessionSearchTimeField defaults empty to update_time and
// accepts only create_time or update_time.
func NormalizeScheduledSessionSearchTimeField(raw string) (string, error) {
	field := strings.TrimSpace(raw)
	if field == "" {
		field = "update_time"
	}
	switch field {
	case "create_time", "update_time":
		return field, nil
	default:
		return "", ErrInvalidScheduledSearchTimeField
	}
}

// ValidateScheduledSessionSearchTimeRange enforces the half-open [start, end)
// order; either bound may be omitted.
func ValidateScheduledSessionSearchTimeRange(start, end *time.Time) error {
	if start != nil && end != nil && !start.Before(*end) {
		return ErrInvalidScheduledSearchTimeRange
	}
	return nil
}

// ScheduledTaskSearchWireBytes conservatively estimates the serialized Task
// payload size used to bound one search page. Prompt/name bytes dominate; the
// fixed allowance covers IDs, timestamps, schedule/config fields and proto
// framing tags.
func ScheduledTaskSearchWireBytes(task ScheduledTask) int {
	return len(task.Prompt) + len(task.Name) + len(task.Model) + len(task.ReasoningEffort) + 512
}

// BoundedSearchSnippet returns at most 240 runes, preserving UTF-8 and
// centering a case-insensitive raw-query match when one exists. FULLTEXT token
// matches without a raw substring use the beginning of the body instead.
func BoundedSearchSnippet(content, query string) string {
	text := []rune(content)
	maxRunes := ScheduledSearchSnippetRunes
	if len(text) <= maxRunes {
		return string(text)
	}

	foldedContent := strings.ToLower(content)
	foldedQuery := strings.ToLower(strings.TrimSpace(query))
	matchStart := -1
	matchLength := 0
	if foldedQuery != "" {
		if byteIndex := strings.Index(foldedContent, foldedQuery); byteIndex >= 0 {
			matchStart = utf8.RuneCountInString(foldedContent[:byteIndex])
			matchLength = utf8.RuneCountInString(foldedQuery)
		}
	}
	if matchStart < 0 {
		return string(text[:maxRunes-1]) + "…"
	}
	if matchLength > maxRunes {
		matchLength = maxRunes
	}

	start := matchStart - (maxRunes-matchLength)/2
	if start < 0 {
		start = 0
	}
	if start+maxRunes > len(text) {
		start = len(text) - maxRunes
	}
	end := start + maxRunes
	prefixEllipsis := start > 0
	suffixEllipsis := end < len(text)
	// Reserve one rune for each boundary ellipsis, keeping the whole snippet
	// bounded without dropping the matched keyword in normal-sized queries.
	if prefixEllipsis {
		start++
	}
	if suffixEllipsis {
		end--
	}

	var snippet strings.Builder
	if prefixEllipsis {
		snippet.WriteRune('…')
	}
	snippet.WriteString(string(text[start:end]))
	if suffixEllipsis {
		snippet.WriteRune('…')
	}
	return snippet.String()
}
