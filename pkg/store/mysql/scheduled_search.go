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

type scheduledSessionSearchTitleRow struct {
	SessionID    string    `db:"session_id"`
	TaskID       string    `db:"task_id"`
	OccurrenceID string    `db:"occurrence_id"`
	RunID        string    `db:"run_id"`
	UpdateTime   time.Time `db:"update_time"`
	Title        string    `db:"title"`
}

type scheduledSessionSearchContentRow struct {
	SessionID    string    `db:"session_id"`
	TaskID       string    `db:"task_id"`
	OccurrenceID string    `db:"occurrence_id"`
	RunID        string    `db:"run_id"`
	UpdateTime   time.Time `db:"update_time"`
	Title        string    `db:"title"`
	MessageID    int64     `db:"message_id"`
	TraceID      string    `db:"trace_id"`
	MsgIndex     int       `db:"msg_index"`
	MsgTime      time.Time `db:"msg_time"`
	Role         string    `db:"role"`
	Content      string    `db:"content"`
}

type scheduledSessionSearchRepresentativeRow struct {
	SessionID string    `db:"session_id"`
	MessageID int64     `db:"message_id"`
	TraceID   string    `db:"trace_id"`
	MsgIndex  int       `db:"msg_index"`
	MsgTime   time.Time `db:"msg_time"`
	Role      string    `db:"role"`
	Content   string    `db:"content"`
}

// SearchScheduledSessions searches only the scheduled table group bound to
// this source view. Title and content are independent queries over their own
// FULLTEXT indexes/projections; the caller supplies validated owner/scope/page
// values and the returned next cursor is empty on the last page.
func (s *SessionStore) SearchScheduledSessions(ctx context.Context, userID string, params model.ScheduledSessionSearchParams) ([]model.ScheduledSessionSearchResult, string, error) {
	if !s.scheduled() {
		return nil, "", fmt.Errorf("mysql.SearchScheduledSessions: store is not bound to the scheduled source")
	}
	queryText, err := model.NormalizeScheduledSearchQuery(params.Query)
	if err != nil {
		return nil, "", err
	}
	scope, err := model.NormalizeScheduledSessionSearchScope(string(params.Scope))
	if err != nil {
		return nil, "", err
	}
	limit, err := model.NormalizeScheduledSearchLimit(params.Limit)
	if err != nil {
		return nil, "", err
	}
	taskID := model.NormalizeScheduledSessionSearchTaskID(params.TaskID)
	if params.AfterSessionID != "" && params.AfterUpdateTime.IsZero() {
		return nil, "", fmt.Errorf("mysql.SearchScheduledSessions: invalid keyset position")
	}

	taskScoped := taskID != ""
	queries := s.db.d.ScheduledSessionSearch(dialect.ScheduledSessionSearchTables{
		Sessions: s.tables.Sessions, Messages: s.tables.Messages, Titles: s.tables.Titles,
		TitleProjection: s.tables.TitleSearchProjection, MessageProjection: s.tables.MessageSearchProjection,
	}, taskScoped)

	switch scope {
	case model.ScheduledSessionSearchScopeTitle:
		if queries.TitleSingle != "" {
			return s.searchScheduledTitlesSingle(ctx, userID, queryText, taskID, limit, params, queries.TitleSingle)
		}
		if queries.TitlePage == "" {
			return nil, "", fmt.Errorf("mysql.SearchScheduledSessions: backend title search queries are incomplete")
		}
		return s.searchScheduledTitlesTwoStep(ctx, userID, queryText, taskID, limit, params, queries.TitlePage)
	case model.ScheduledSessionSearchScopeContent:
		if queries.ContentSingle != "" {
			return s.searchScheduledContentSingle(ctx, userID, queryText, taskID, limit, params, queries.ContentSingle)
		}
		if queries.ContentPage == "" || queries.ContentRepresentative == "" {
			return nil, "", fmt.Errorf("mysql.SearchScheduledSessions: backend content search queries are incomplete")
		}
		return s.searchScheduledContentTwoStep(ctx, userID, queryText, taskID, limit, params, queries)
	default:
		return nil, "", model.ErrInvalidScheduledSearchScope
	}
}

func scheduledSearchTitleMySQLArgs(userID, queryText, taskID string, params model.ScheduledSessionSearchParams, limit int) []any {
	args := []any{userID}
	if taskID != "" {
		args = append(args, taskID)
	}
	return append(args, queryText, params.AfterSessionID, params.AfterUpdateTime, params.AfterUpdateTime, params.AfterSessionID, limit+1)
}

func scheduledSearchPGPageArgs(userID, queryText, taskID string, params model.ScheduledSessionSearchParams, limit int) []any {
	afterTime := ""
	if params.AfterSessionID != "" {
		afterTime = params.AfterUpdateTime.UTC().Format(time.RFC3339Nano)
	}
	args := []any{userID}
	if taskID != "" {
		args = append(args, taskID)
	}
	args = append(args, queryText, userID)
	if taskID != "" {
		args = append(args, taskID)
	}
	return append(args, params.AfterSessionID, afterTime, afterTime, params.AfterSessionID, limit+1)
}

func scheduledSearchRepresentativeArgs(userID, queryText, taskID, idsLiteral string) []any {
	args := []any{userID}
	if taskID != "" {
		args = append(args, taskID)
	}
	return append(args, queryText, idsLiteral)
}

func (s *SessionStore) searchScheduledTitlesSingle(ctx context.Context, userID, queryText, taskID string, limit int, params model.ScheduledSessionSearchParams, query string) ([]model.ScheduledSessionSearchResult, string, error) {
	args := scheduledSearchTitleMySQLArgs(userID, queryText, taskID, params, limit)
	logQuery(ctx, "scheduled_session.title_search", query, args...)
	rows := make([]scheduledSessionSearchTitleRow, 0, limit+1)
	if err := s.db.SelectContext(ctx, &rows, query, args...); err != nil {
		return nil, "", err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	results := make([]model.ScheduledSessionSearchResult, 0, len(rows))
	for _, row := range rows {
		results = append(results, scheduledTitleSearchResult(row, queryText))
	}
	if !hasMore {
		return results, "", nil
	}
	last := rows[len(rows)-1]
	next, err := encodeScheduledSessionSearchCursor(queryText, model.ScheduledSessionSearchScopeTitle, taskID, last.UpdateTime, last.SessionID)
	if err != nil {
		return nil, "", fmt.Errorf("mysql.SearchScheduledSessions: encode next cursor: %w", err)
	}
	return results, next, nil
}

func (s *SessionStore) searchScheduledTitlesTwoStep(ctx context.Context, userID, queryText, taskID string, limit int, params model.ScheduledSessionSearchParams, query string) ([]model.ScheduledSessionSearchResult, string, error) {
	args := scheduledSearchPGPageArgs(userID, queryText, taskID, params, limit)
	logQuery(ctx, "scheduled_session.title_search.page", query, args...)
	rows := make([]scheduledSessionSearchTitleRow, 0, limit+1)
	if err := s.db.SelectContext(ctx, &rows, query, args...); err != nil {
		return nil, "", err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	results := make([]model.ScheduledSessionSearchResult, 0, len(rows))
	for _, row := range rows {
		results = append(results, scheduledTitleSearchResult(row, queryText))
	}
	if !hasMore {
		return results, "", nil
	}
	last := rows[len(rows)-1]
	next, err := encodeScheduledSessionSearchCursor(queryText, model.ScheduledSessionSearchScopeTitle, taskID, last.UpdateTime, last.SessionID)
	if err != nil {
		return nil, "", fmt.Errorf("mysql.SearchScheduledSessions: encode next cursor: %w", err)
	}
	return results, next, nil
}

func scheduledTitleSearchResult(row scheduledSessionSearchTitleRow, queryText string) model.ScheduledSessionSearchResult {
	return model.ScheduledSessionSearchResult{
		SessionID:    row.SessionID,
		TaskID:       row.TaskID,
		OccurrenceID: row.OccurrenceID,
		RunID:        row.RunID,
		Title:        row.Title,
		UpdateTime:   row.UpdateTime.UTC(),
		Match:        model.NewScheduledSessionTitleMatch(model.BoundedSearchSnippet(row.Title, queryText)),
	}
}

func (s *SessionStore) searchScheduledContentSingle(ctx context.Context, userID, queryText, taskID string, limit int, params model.ScheduledSessionSearchParams, query string) ([]model.ScheduledSessionSearchResult, string, error) {
	args := []any{userID, queryText}
	if taskID != "" {
		args = append(args, taskID)
	}
	args = append(args, params.AfterSessionID, params.AfterUpdateTime, params.AfterUpdateTime, params.AfterSessionID, limit+1)
	logQuery(ctx, "scheduled_session.content_search", query, args...)
	rows := make([]scheduledSessionSearchContentRow, 0, limit+1)
	if err := s.db.SelectContext(ctx, &rows, query, args...); err != nil {
		return nil, "", err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	results := make([]model.ScheduledSessionSearchResult, 0, len(rows))
	for _, row := range rows {
		results = append(results, scheduledContentSearchResult(row, queryText))
	}
	if !hasMore {
		return results, "", nil
	}
	last := rows[len(rows)-1]
	next, err := encodeScheduledSessionSearchCursor(queryText, model.ScheduledSessionSearchScopeContent, taskID, last.UpdateTime, last.SessionID)
	if err != nil {
		return nil, "", fmt.Errorf("mysql.SearchScheduledSessions: encode next cursor: %w", err)
	}
	return results, next, nil
}

func scheduledContentSearchResult(row scheduledSessionSearchContentRow, queryText string) model.ScheduledSessionSearchResult {
	return model.ScheduledSessionSearchResult{
		SessionID:    row.SessionID,
		TaskID:       row.TaskID,
		OccurrenceID: row.OccurrenceID,
		RunID:        row.RunID,
		Title:        row.Title,
		UpdateTime:   row.UpdateTime.UTC(),
		Match: model.NewScheduledSessionContentMatch(
			row.MessageID, row.TraceID, row.MsgIndex, row.MsgTime, row.Role,
			model.BoundedSearchSnippet(row.Content, queryText),
		),
	}
}

// searchScheduledContentTwoStep implements the PostgreSQL fixed-two-statement
// content search: statement 1 selects the ordered page of matched sessions via
// the message projection BM25 index; statement 2 fetches the latest matching
// message for those session ids in one term-array scan. A read-only
// repeatable-read snapshot keeps both statements consistent.
func (s *SessionStore) searchScheduledContentTwoStep(ctx context.Context, userID, queryText, taskID string, limit int, params model.ScheduledSessionSearchParams, queries dialect.ScheduledSessionSearchQueries) ([]model.ScheduledSessionSearchResult, string, error) {
	tx, err := s.db.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, "", fmt.Errorf("mysql.SearchScheduledSessions: begin read tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	pageArgs := scheduledSearchPGPageArgs(userID, queryText, taskID, params, limit)
	logQuery(ctx, "scheduled_session.content_search.page", queries.ContentPage, pageArgs...)
	pageRows := make([]scheduledSessionSearchTitleRow, 0, limit+1)
	if err := tx.SelectContext(ctx, &pageRows, queries.ContentPage, pageArgs...); err != nil {
		return nil, "", err
	}
	if len(pageRows) == 0 {
		return []model.ScheduledSessionSearchResult{}, "", nil
	}
	hasMore := len(pageRows) > limit
	if hasMore {
		pageRows = pageRows[:limit]
	}

	ids := make([]string, 0, len(pageRows))
	for _, row := range pageRows {
		ids = append(ids, row.SessionID)
	}
	repArgs := scheduledSearchRepresentativeArgs(userID, queryText, taskID, dialect.TextArrayLiteral(ids))
	logQuery(ctx, "scheduled_session.content_search.representatives", queries.ContentRepresentative, repArgs...)
	var repRows []scheduledSessionSearchRepresentativeRow
	if err := tx.SelectContext(ctx, &repRows, queries.ContentRepresentative, repArgs...); err != nil {
		return nil, "", err
	}
	if err := tx.Commit(); err != nil {
		return nil, "", fmt.Errorf("mysql.SearchScheduledSessions: commit read tx: %w", err)
	}

	reps := make(map[string]scheduledSessionSearchRepresentativeRow, len(repRows))
	for _, row := range repRows {
		reps[row.SessionID] = row
	}
	results := make([]model.ScheduledSessionSearchResult, 0, len(pageRows))
	for _, page := range pageRows {
		rep, ok := reps[page.SessionID]
		if !ok {
			continue
		}
		results = append(results, scheduledContentSearchResult(scheduledSessionSearchContentRow{
			SessionID: page.SessionID, TaskID: page.TaskID,
			OccurrenceID: page.OccurrenceID, RunID: page.RunID,
			UpdateTime: page.UpdateTime, Title: page.Title,
			MessageID: rep.MessageID, TraceID: rep.TraceID, MsgIndex: rep.MsgIndex,
			MsgTime: rep.MsgTime, Role: rep.Role, Content: rep.Content,
		}, queryText))
	}
	if !hasMore {
		return results, "", nil
	}

	last := pageRows[len(pageRows)-1]
	next, err := encodeScheduledSessionSearchCursor(queryText, model.ScheduledSessionSearchScopeContent, taskID, last.UpdateTime, last.SessionID)
	if err != nil {
		return nil, "", fmt.Errorf("mysql.SearchScheduledSessions: encode next cursor: %w", err)
	}
	return results, next, nil
}

func encodeScheduledSessionSearchCursor(queryText string, scope model.ScheduledSessionSearchScope, taskID string, updateTime time.Time, sessionID string) (string, error) {
	return cursor.EncodeScheduledSessionSearch(cursor.ScheduledSessionSearchCursor{
		Version:    cursor.ScheduledSessionSearchCursorVersion,
		QueryHash:  cursor.ScheduledSessionSearchQueryHash(queryText, string(scope), taskID),
		Scope:      string(scope),
		TaskID:     taskID,
		UpdateTime: updateTime,
		SessionID:  sessionID,
	})
}
