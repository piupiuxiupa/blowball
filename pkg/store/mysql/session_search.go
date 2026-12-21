package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/lush/blowball/pkg/cursor"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/store/dialect"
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

type sessionSearchPageRow struct {
	SessionID  string    `db:"session_id"`
	UpdateTime time.Time `db:"update_time"`
	Title      string    `db:"title"`
}

type sessionSearchRepresentativeRow struct {
	SessionID string    `db:"session_id"`
	MessageID int64     `db:"message_id"`
	TraceID   string    `db:"trace_id"`
	MsgIndex  int       `db:"msg_index"`
	MsgTime   time.Time `db:"msg_time"`
	Role      string    `db:"role"`
	Content   string    `db:"content"`
}

// sessionContentSearchSQL returns the MySQL single-statement search SQL.
// Kept as a package helper for the existing SQL-shape tests.
func sessionContentSearchSQL(t Tables) string {
	return dialect.MySQL().SessionContentSearch(dialect.SessionSearchTables{
		Sessions: t.Sessions, Messages: t.Messages, Titles: t.Titles, Projection: t.SearchProjection,
	}).Single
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

	queries := s.db.d.SessionContentSearch(dialect.SessionSearchTables{
		Sessions: s.tables.Sessions, Messages: s.tables.Messages, Titles: s.tables.Titles, Projection: s.tables.SearchProjection,
	})
	if queries.Single != "" {
		return s.searchSessionContentSingle(ctx, userID, queryText, limit, params, queries.Single)
	}
	if queries.Page == "" || queries.Representative == "" {
		return nil, "", fmt.Errorf("mysql.SearchSessionContent: backend search queries are incomplete")
	}
	return s.searchSessionContentTwoStep(ctx, userID, queryText, limit, params, queries)
}

func (s *SessionStore) searchSessionContentSingle(ctx context.Context, userID, queryText string, limit int, params model.SessionContentSearchParams, query string) ([]model.SessionContentSearchResult, string, error) {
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
	next, err := encodeSessionSearchCursor(queryText, last.UpdateTime, last.SessionID)
	if err != nil {
		return nil, "", fmt.Errorf("mysql.SearchSessionContent: encode next cursor: %w", err)
	}
	return results, next, nil
}

// searchSessionContentTwoStep implements the PostgreSQL fixed-two-statement
// search: statement 1 selects the ordered page of matched sessions via the
// pg_search aggregate scan; statement 2 fetches the latest matching message
// for those session ids in one term-array BM25 scan. A read-only repeatable
// read snapshot keeps both statements consistent.
func (s *SessionStore) searchSessionContentTwoStep(ctx context.Context, userID, queryText string, limit int, params model.SessionContentSearchParams, queries dialect.SessionSearchQueries) ([]model.SessionContentSearchResult, string, error) {
	tx, err := s.db.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, "", fmt.Errorf("mysql.SearchSessionContent: begin read tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	afterID := params.AfterSessionID
	afterTime := ""
	if afterID != "" {
		afterTime = params.AfterUpdateTime.UTC().Format(time.RFC3339Nano)
	}
	pageArgs := []any{userID, queryText, userID, afterID, afterTime, afterTime, afterID, limit + 1}
	logQuery(ctx, "session.content_search.page", queries.Page, pageArgs...)
	var pageRows []sessionSearchPageRow
	if err := tx.SelectContext(ctx, &pageRows, queries.Page, pageArgs...); err != nil {
		return nil, "", err
	}
	if len(pageRows) == 0 {
		return []model.SessionContentSearchResult{}, "", nil
	}
	hasMore := len(pageRows) > limit
	if hasMore {
		pageRows = pageRows[:limit]
	}

	ids := make([]string, 0, len(pageRows))
	for _, row := range pageRows {
		ids = append(ids, row.SessionID)
	}
	repArgs := []any{userID, queryText, dialect.TextArrayLiteral(ids)}
	logQuery(ctx, "session.content_search.representatives", queries.Representative, repArgs...)
	var repRows []sessionSearchRepresentativeRow
	if err := tx.SelectContext(ctx, &repRows, queries.Representative, repArgs...); err != nil {
		return nil, "", err
	}
	if err := tx.Commit(); err != nil {
		return nil, "", fmt.Errorf("mysql.SearchSessionContent: commit read tx: %w", err)
	}

	reps := make(map[string]sessionSearchRepresentativeRow, len(repRows))
	for _, row := range repRows {
		reps[row.SessionID] = row
	}
	results := make([]model.SessionContentSearchResult, 0, len(pageRows))
	for _, page := range pageRows {
		rep, ok := reps[page.SessionID]
		if !ok {
			continue
		}
		results = append(results, model.SessionContentSearchResult{
			SessionID:  page.SessionID,
			Title:      page.Title,
			UpdateTime: page.UpdateTime.UTC(),
			Match: model.SessionContentSearchMatch{
				MessageID: rep.MessageID,
				TraceID:   rep.TraceID,
				MsgIndex:  rep.MsgIndex,
				MsgTime:   rep.MsgTime.UTC(),
				Role:      rep.Role,
				Snippet:   sessionContentSnippet(rep.Content, queryText),
			},
		})
	}
	if !hasMore {
		return results, "", nil
	}

	last := pageRows[len(pageRows)-1]
	next, err := encodeSessionSearchCursor(queryText, last.UpdateTime, last.SessionID)
	if err != nil {
		return nil, "", fmt.Errorf("mysql.SearchSessionContent: encode next cursor: %w", err)
	}
	return results, next, nil
}

func encodeSessionSearchCursor(queryText string, updateTime time.Time, sessionID string) (string, error) {
	return cursor.EncodeSessionSearch(cursor.SessionSearchCursor{
		Version:    cursor.SessionSearchCursorVersion,
		QueryHash:  cursor.SessionSearchQueryHash(queryText),
		UpdateTime: updateTime,
		SessionID:  sessionID,
	})
}

// SearchSessionContent searches the interactive messages table.
func (s *Store) SearchSessionContent(ctx context.Context, userID string, params model.SessionContentSearchParams) ([]model.SessionContentSearchResult, string, error) {
	return s.ForSource(model.SessionSourceInteractive).SearchSessionContent(ctx, userID, params)
}

// sessionContentSnippet keeps the ordinary-search call site while sharing the
// bounded rune-safe implementation with scheduled search.
func sessionContentSnippet(content, query string) string {
	return model.BoundedSearchSnippet(content, query)
}
