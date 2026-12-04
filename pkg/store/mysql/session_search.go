package mysql

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lush/blowball/pkg/cursor"
	"github.com/lush/blowball/pkg/model"
)

// sessionContentSearchRow is the internal representative row. Content never
// leaves the store: it is reduced to a bounded snippet before the result is
// returned to the service/API layers.
type sessionContentSearchRow struct {
	SessionID  string    `db:"session_id"`
	UpdateTime time.Time `db:"update_time"`
	Title      string    `db:"title"`
	MessageID  int64     `db:"message_id"`
	TraceID    string    `db:"trace_id"`
	MsgIndex   int       `db:"msg_index"`
	MsgTime    time.Time `db:"msg_time"`
	Role       string    `db:"role"`
	Content    string    `db:"content"`
}

// sessionContentSearchSQL uses one fixed query. It ranks message IDs and applies
// keyset pagination before reading representative bodies or titles. The inner
// owner predicate is part of the messages/sessions join, not a Go-side filter.
func sessionContentSearchSQL(t Tables) string {
	return `SELECT page.session_id AS session_id, page.update_time AS update_time,
       COALESCE(t.title, '') AS title,
       representative.id AS message_id, representative.trace_id AS trace_id,
       representative.msg_index AS msg_index, representative.msg_time AS msg_time,
       representative.role AS role, representative.content AS content
FROM (
    SELECT matched.session_id AS session_id, matched.update_time AS update_time,
           matched.message_id AS message_id
    FROM (
        SELECT m.session_id AS session_id, s.update_time AS update_time,
               m.id AS message_id,
               ROW_NUMBER() OVER (PARTITION BY m.session_id ORDER BY m.msg_time DESC, m.id DESC) AS match_rank
        FROM ` + t.Messages + ` m
        INNER JOIN ` + t.Sessions + ` s
            ON s.session_id = m.session_id AND s.user_id = ?
        WHERE MATCH(m.content) AGAINST (? IN NATURAL LANGUAGE MODE)
          AND (
              (m.role = 'user' AND m.agent = 'user' AND m.event_type = 'message')
              OR
              (m.role = 'assistant' AND m.agent = 'Confucius' AND m.event_type IN ('message', 'token'))
          )
          AND COALESCE(m.run_id, '') = ''
          AND COALESCE(m.agent_instance_id, '') = ''
    ) matched
    WHERE matched.match_rank = 1
      AND (? = '' OR matched.update_time < ? OR (matched.update_time = ? AND matched.session_id < ?))
    ORDER BY matched.update_time DESC, matched.session_id DESC
    LIMIT ?
) page
INNER JOIN ` + t.Messages + ` representative ON representative.id = page.message_id
LEFT JOIN ` + t.Titles + ` t ON t.session_id = page.session_id
ORDER BY page.update_time DESC, page.session_id DESC`
}

// SearchSessionContent searches only the interactive table group. The caller
// supplies the authenticated owner and validated query/page parameters.
func (s *SessionStore) SearchSessionContent(ctx context.Context, userID string, params model.SessionContentSearchParams) ([]model.SessionContentSearchResult, string, error) {
	if s.scheduled() {
		return nil, "", fmt.Errorf("mysql.SearchSessionContent: scheduled sessions are not searchable")
	}
	queryText, err := model.NormalizeSessionContentSearchQuery(params.Query)
	if err != nil {
		return nil, "", err
	}
	limit, err := model.NormalizeSessionContentSearchLimit(params.Limit)
	if err != nil {
		return nil, "", err
	}
	if params.AfterSessionID != "" && params.AfterUpdateTime.IsZero() {
		return nil, "", fmt.Errorf("mysql.SearchSessionContent: invalid keyset position")
	}

	query := sessionContentSearchSQL(s.tables)
	// The first argument to the outer predicate is an empty string for page one;
	// keeping the predicate in the fixed SQL avoids building a second query shape.
	afterID := params.AfterSessionID
	args := []any{userID, queryText, afterID, params.AfterUpdateTime, params.AfterUpdateTime, afterID, limit + 1}
	logQuery(ctx, "session.content_search", query, args...)

	rows := make([]sessionContentSearchRow, 0, limit+1)
	if err := s.db.SelectContext(ctx, &rows, query, args...); err != nil {
		return nil, "", err
	}

	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	results := make([]model.SessionContentSearchResult, 0, len(rows))
	for _, row := range rows {
		results = append(results, model.SessionContentSearchResult{
			SessionID:  row.SessionID,
			Title:      row.Title,
			UpdateTime: row.UpdateTime.UTC(),
			Match: model.SessionContentSearchMatch{
				MessageID: row.MessageID,
				TraceID:   row.TraceID,
				MsgIndex:  row.MsgIndex,
				MsgTime:   row.MsgTime.UTC(),
				Role:      row.Role,
				Snippet:   sessionContentSnippet(row.Content, queryText),
			},
		})
	}
	if !hasMore {
		return results, "", nil
	}

	last := rows[len(rows)-1]
	next, err := cursor.EncodeSessionSearch(cursor.SessionSearchCursor{
		Version:    cursor.SessionSearchCursorVersion,
		QueryHash:  cursor.SessionSearchQueryHash(queryText),
		UpdateTime: last.UpdateTime,
		SessionID:  last.SessionID,
	})
	if err != nil {
		return nil, "", fmt.Errorf("mysql.SearchSessionContent: encode next cursor: %w", err)
	}
	return results, next, nil
}

// SearchSessionContent searches the interactive messages table.
func (s *Store) SearchSessionContent(ctx context.Context, userID string, params model.SessionContentSearchParams) ([]model.SessionContentSearchResult, string, error) {
	return s.ForSource(model.SessionSourceInteractive).SearchSessionContent(ctx, userID, params)
}

// sessionContentSnippet returns at most 240 runes, preserving UTF-8 and
// centering a case-insensitive raw-query match when one exists. FULLTEXT token
// matches without a raw substring use the beginning of the body instead.
func sessionContentSnippet(content, query string) string {
	text := []rune(content)
	maxRunes := model.SessionContentSearchSnippetRunes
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
