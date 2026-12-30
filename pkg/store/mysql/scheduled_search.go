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
	ResultViewed *bool     `db:"result_viewed"`
}

type scheduledSessionSearchContentRow struct {
	SessionID    string    `db:"session_id"`
	TaskID       string    `db:"task_id"`
	OccurrenceID string    `db:"occurrence_id"`
	RunID        string    `db:"run_id"`
	UpdateTime   time.Time `db:"update_time"`
	Title        string    `db:"title"`
	ResultViewed *bool     `db:"result_viewed"`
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
// values and the returned count is the exact number of distinct matching
// sessions before cursor pagination. The returned next cursor is empty on the
// last page.
func (s *SessionStore) SearchScheduledSessions(ctx context.Context, userID string, params model.ScheduledSessionSearchParams) ([]model.ScheduledSessionSearchResult, int64, string, error) {
	if !s.scheduled() {
		return nil, 0, "", fmt.Errorf("mysql.SearchScheduledSessions: store is not bound to the scheduled source")
	}
	queryText, err := model.NormalizeScheduledSearchQuery(params.Query)
	if err != nil {
		return nil, 0, "", err
	}
	scope, err := model.NormalizeScheduledSessionSearchScope(string(params.Scope))
	if err != nil {
		return nil, 0, "", err
	}
	limit, err := model.NormalizeScheduledSearchLimit(params.Limit)
	if err != nil {
		return nil, 0, "", err
	}
	taskID := model.NormalizeScheduledSessionSearchTaskID(params.TaskID)
	timeField, err := model.NormalizeScheduledSessionSearchTimeField(params.TimeField)
	if err != nil {
		return nil, 0, "", err
	}
	params.TimeField = timeField
	if params.StartTime != nil {
		start := params.StartTime.UTC()
		params.StartTime = &start
	}
	if params.EndTime != nil {
		end := params.EndTime.UTC()
		params.EndTime = &end
	}
	if err := model.ValidateScheduledSessionSearchTimeRange(params.StartTime, params.EndTime); err != nil {
		return nil, 0, "", err
	}
	resultViewed, err := model.ParseResultViewedFilter(string(params.ResultViewed))
	if err != nil {
		return nil, 0, "", err
	}
	params.ResultViewed = resultViewed
	if params.AfterSessionID != "" && params.AfterUpdateTime.IsZero() {
		return nil, 0, "", fmt.Errorf("mysql.SearchScheduledSessions: invalid keyset position")
	}

	taskScoped := taskID != ""
	queries := s.db.d.ScheduledSessionSearch(dialect.ScheduledSessionSearchTables{
		Sessions: s.tables.Sessions, Messages: s.tables.Messages, Titles: s.tables.Titles,
		TitleProjection: s.tables.TitleSearchProjection, MessageProjection: s.tables.MessageSearchProjection,
	}, dialect.ScheduledSessionSearchFilter{
		TaskScoped:   taskScoped,
		TimeField:    timeField,
		StartTime:    params.StartTime != nil,
		EndTime:      params.EndTime != nil,
		ResultViewed: string(resultViewed),
	})

	switch scope {
	case model.ScheduledSessionSearchScopeTitle:
		if queries.TitleSingle != "" {
			if queries.TitleCount == "" {
				return nil, 0, "", fmt.Errorf("mysql.SearchScheduledSessions: backend title count query is missing")
			}
			return s.searchScheduledTitlesSingle(ctx, userID, queryText, taskID, limit, params, queries)
		}
		if queries.TitlePage == "" || queries.TitleCount == "" {
			return nil, 0, "", fmt.Errorf("mysql.SearchScheduledSessions: backend title search queries are incomplete")
		}
		return s.searchScheduledTitlesTwoStep(ctx, userID, queryText, taskID, limit, params, queries)
	case model.ScheduledSessionSearchScopeContent:
		if queries.ContentSingle != "" {
			if queries.ContentCount == "" {
				return nil, 0, "", fmt.Errorf("mysql.SearchScheduledSessions: backend content count query is missing")
			}
			return s.searchScheduledContentSingle(ctx, userID, queryText, taskID, limit, params, queries)
		}
		if queries.ContentPage == "" || queries.ContentRepresentative == "" || queries.ContentCount == "" {
			return nil, 0, "", fmt.Errorf("mysql.SearchScheduledSessions: backend content search queries are incomplete")
		}
		return s.searchScheduledContentTwoStep(ctx, userID, queryText, taskID, limit, params, queries)
	default:
		return nil, 0, "", model.ErrInvalidScheduledSearchScope
	}
}

func scheduledSessionSearchFilterArgs(params model.ScheduledSessionSearchParams) []any {
	var args []any
	if params.StartTime != nil {
		args = append(args, *params.StartTime)
	}
	if params.EndTime != nil {
		args = append(args, *params.EndTime)
	}
	return args
}

func scheduledSearchTitleMySQLArgs(userID, queryText, taskID string, params model.ScheduledSessionSearchParams, limit int) []any {
	args := []any{userID}
	if taskID != "" {
		args = append(args, taskID)
	}
	args = append(args, queryText)
	args = append(args, scheduledSessionSearchFilterArgs(params)...)
	return append(args, params.AfterSessionID, params.AfterUpdateTime, params.AfterUpdateTime, params.AfterSessionID, limit+1)
}

func scheduledSearchTitleMySQLCountArgs(userID, queryText, taskID string, params model.ScheduledSessionSearchParams) []any {
	args := []any{userID}
	if taskID != "" {
		args = append(args, taskID)
	}
	args = append(args, queryText)
	return append(args, scheduledSessionSearchFilterArgs(params)...)
}

func scheduledSearchContentMySQLArgs(userID, queryText, taskID string, params model.ScheduledSessionSearchParams, limit int) []any {
	args := []any{userID, queryText}
	if taskID != "" {
		args = append(args, taskID)
	}
	args = append(args, scheduledSessionSearchFilterArgs(params)...)
	return append(args, params.AfterSessionID, params.AfterUpdateTime, params.AfterUpdateTime, params.AfterSessionID, limit+1)
}

func scheduledSearchContentMySQLCountArgs(userID, queryText, taskID string, params model.ScheduledSessionSearchParams) []any {
	args := []any{userID, queryText}
	if taskID != "" {
		args = append(args, taskID)
	}
	return append(args, scheduledSessionSearchFilterArgs(params)...)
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
	args = append(args, scheduledSessionSearchFilterArgs(params)...)
	return append(args, params.AfterSessionID, afterTime, afterTime, params.AfterSessionID, limit+1)
}

func scheduledSearchPGCountArgs(userID, queryText, taskID string, params model.ScheduledSessionSearchParams) []any {
	args := []any{userID}
	if taskID != "" {
		args = append(args, taskID)
	}
	args = append(args, queryText, userID)
	if taskID != "" {
		args = append(args, taskID)
	}
	return append(args, scheduledSessionSearchFilterArgs(params)...)
}

func scheduledSearchRepresentativeArgs(userID, queryText, taskID, idsLiteral string) []any {
	args := []any{userID}
	if taskID != "" {
		args = append(args, taskID)
	}
	return append(args, queryText, idsLiteral)
}

func (s *SessionStore) searchScheduledTitlesSingle(ctx context.Context, userID, queryText, taskID string, limit int, params model.ScheduledSessionSearchParams, queries dialect.ScheduledSessionSearchQueries) ([]model.ScheduledSessionSearchResult, int64, string, error) {
	tx, err := s.db.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, 0, "", fmt.Errorf("mysql.SearchScheduledSessions: begin read tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	countArgs := scheduledSearchTitleMySQLCountArgs(userID, queryText, taskID, params)
	logQuery(ctx, "scheduled_session.title_search.count", queries.TitleCount, countArgs...)
	var count int64
	if err := tx.GetContext(ctx, &count, queries.TitleCount, countArgs...); err != nil {
		return nil, 0, "", err
	}

	args := scheduledSearchTitleMySQLArgs(userID, queryText, taskID, params, limit)
	logQuery(ctx, "scheduled_session.title_search", queries.TitleSingle, args...)
	rows := make([]scheduledSessionSearchTitleRow, 0, limit+1)
	if err := tx.SelectContext(ctx, &rows, queries.TitleSingle, args...); err != nil {
		return nil, 0, "", err
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, "", fmt.Errorf("mysql.SearchScheduledSessions: commit read tx: %w", err)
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
		return results, count, "", nil
	}
	last := rows[len(rows)-1]
	next, err := encodeScheduledSessionSearchCursor(params, queryText, model.ScheduledSessionSearchScopeTitle, last.UpdateTime, last.SessionID)
	if err != nil {
		return nil, 0, "", fmt.Errorf("mysql.SearchScheduledSessions: encode next cursor: %w", err)
	}
	return results, count, next, nil
}

func (s *SessionStore) searchScheduledTitlesTwoStep(ctx context.Context, userID, queryText, taskID string, limit int, params model.ScheduledSessionSearchParams, queries dialect.ScheduledSessionSearchQueries) ([]model.ScheduledSessionSearchResult, int64, string, error) {
	tx, err := s.db.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, 0, "", fmt.Errorf("mysql.SearchScheduledSessions: begin read tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	countArgs := scheduledSearchPGCountArgs(userID, queryText, taskID, params)
	logQuery(ctx, "scheduled_session.title_search.count", queries.TitleCount, countArgs...)
	var count int64
	if err := tx.GetContext(ctx, &count, queries.TitleCount, countArgs...); err != nil {
		return nil, 0, "", err
	}

	args := scheduledSearchPGPageArgs(userID, queryText, taskID, params, limit)
	logQuery(ctx, "scheduled_session.title_search.page", queries.TitlePage, args...)
	rows := make([]scheduledSessionSearchTitleRow, 0, limit+1)
	if err := tx.SelectContext(ctx, &rows, queries.TitlePage, args...); err != nil {
		return nil, 0, "", err
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, "", fmt.Errorf("mysql.SearchScheduledSessions: commit read tx: %w", err)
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
		return results, count, "", nil
	}
	last := rows[len(rows)-1]
	next, err := encodeScheduledSessionSearchCursor(params, queryText, model.ScheduledSessionSearchScopeTitle, last.UpdateTime, last.SessionID)
	if err != nil {
		return nil, 0, "", fmt.Errorf("mysql.SearchScheduledSessions: encode next cursor: %w", err)
	}
	return results, count, next, nil
}

func scheduledTitleSearchResult(row scheduledSessionSearchTitleRow, queryText string) model.ScheduledSessionSearchResult {
	return model.ScheduledSessionSearchResult{
		SessionID:    row.SessionID,
		TaskID:       row.TaskID,
		OccurrenceID: row.OccurrenceID,
		RunID:        row.RunID,
		Title:        row.Title,
		UpdateTime:   row.UpdateTime.UTC(),
		ResultViewed: row.ResultViewed,
		Match:        model.NewScheduledSessionTitleMatch(model.BoundedSearchSnippet(row.Title, queryText)),
	}
}

func (s *SessionStore) searchScheduledContentSingle(ctx context.Context, userID, queryText, taskID string, limit int, params model.ScheduledSessionSearchParams, queries dialect.ScheduledSessionSearchQueries) ([]model.ScheduledSessionSearchResult, int64, string, error) {
	tx, err := s.db.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, 0, "", fmt.Errorf("mysql.SearchScheduledSessions: begin read tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	countArgs := scheduledSearchContentMySQLCountArgs(userID, queryText, taskID, params)
	logQuery(ctx, "scheduled_session.content_search.count", queries.ContentCount, countArgs...)
	var count int64
	if err := tx.GetContext(ctx, &count, queries.ContentCount, countArgs...); err != nil {
		return nil, 0, "", err
	}

	args := scheduledSearchContentMySQLArgs(userID, queryText, taskID, params, limit)
	logQuery(ctx, "scheduled_session.content_search", queries.ContentSingle, args...)
	rows := make([]scheduledSessionSearchContentRow, 0, limit+1)
	if err := tx.SelectContext(ctx, &rows, queries.ContentSingle, args...); err != nil {
		return nil, 0, "", err
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, "", fmt.Errorf("mysql.SearchScheduledSessions: commit read tx: %w", err)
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
		return results, count, "", nil
	}
	last := rows[len(rows)-1]
	next, err := encodeScheduledSessionSearchCursor(params, queryText, model.ScheduledSessionSearchScopeContent, last.UpdateTime, last.SessionID)
	if err != nil {
		return nil, 0, "", fmt.Errorf("mysql.SearchScheduledSessions: encode next cursor: %w", err)
	}
	return results, count, next, nil
}

func scheduledContentSearchResult(row scheduledSessionSearchContentRow, queryText string) model.ScheduledSessionSearchResult {
	return model.ScheduledSessionSearchResult{
		SessionID:    row.SessionID,
		TaskID:       row.TaskID,
		OccurrenceID: row.OccurrenceID,
		RunID:        row.RunID,
		Title:        row.Title,
		UpdateTime:   row.UpdateTime.UTC(),
		ResultViewed: row.ResultViewed,
		Match: model.NewScheduledSessionContentMatch(
			row.MessageID, row.TraceID, row.MsgIndex, row.MsgTime, row.Role,
			model.BoundedSearchSnippet(row.Content, queryText),
		),
	}
}

// searchScheduledContentTwoStep implements the PostgreSQL fixed-statement
// content search: one count of distinct matching sessions, one ordered page of
// matched sessions via the message projection BM25 index (independent of the
// cursor), and one term-array scan for the latest matching message per page
// session. A read-only repeatable-read snapshot keeps all statements
// consistent.
func (s *SessionStore) searchScheduledContentTwoStep(ctx context.Context, userID, queryText, taskID string, limit int, params model.ScheduledSessionSearchParams, queries dialect.ScheduledSessionSearchQueries) ([]model.ScheduledSessionSearchResult, int64, string, error) {
	tx, err := s.db.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, 0, "", fmt.Errorf("mysql.SearchScheduledSessions: begin read tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	countArgs := scheduledSearchPGCountArgs(userID, queryText, taskID, params)
	logQuery(ctx, "scheduled_session.content_search.count", queries.ContentCount, countArgs...)
	var count int64
	if err := tx.GetContext(ctx, &count, queries.ContentCount, countArgs...); err != nil {
		return nil, 0, "", err
	}

	pageArgs := scheduledSearchPGPageArgs(userID, queryText, taskID, params, limit)
	logQuery(ctx, "scheduled_session.content_search.page", queries.ContentPage, pageArgs...)
	pageRows := make([]scheduledSessionSearchTitleRow, 0, limit+1)
	if err := tx.SelectContext(ctx, &pageRows, queries.ContentPage, pageArgs...); err != nil {
		return nil, 0, "", err
	}
	hasMore := len(pageRows) > limit
	if hasMore {
		pageRows = pageRows[:limit]
	}
	if len(pageRows) == 0 {
		if err := tx.Commit(); err != nil {
			return nil, 0, "", fmt.Errorf("mysql.SearchScheduledSessions: commit read tx: %w", err)
		}
		return []model.ScheduledSessionSearchResult{}, count, "", nil
	}

	ids := make([]string, 0, len(pageRows))
	for _, row := range pageRows {
		ids = append(ids, row.SessionID)
	}
	repArgs := scheduledSearchRepresentativeArgs(userID, queryText, taskID, dialect.TextArrayLiteral(ids))
	logQuery(ctx, "scheduled_session.content_search.representatives", queries.ContentRepresentative, repArgs...)
	var repRows []scheduledSessionSearchRepresentativeRow
	if err := tx.SelectContext(ctx, &repRows, queries.ContentRepresentative, repArgs...); err != nil {
		return nil, 0, "", err
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, "", fmt.Errorf("mysql.SearchScheduledSessions: commit read tx: %w", err)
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
			ResultViewed: page.ResultViewed,
			MessageID:    rep.MessageID, TraceID: rep.TraceID, MsgIndex: rep.MsgIndex,
			MsgTime: rep.MsgTime, Role: rep.Role, Content: rep.Content,
		}, queryText))
	}
	if !hasMore {
		return results, count, "", nil
	}

	last := pageRows[len(pageRows)-1]
	next, err := encodeScheduledSessionSearchCursor(params, queryText, model.ScheduledSessionSearchScopeContent, last.UpdateTime, last.SessionID)
	if err != nil {
		return nil, 0, "", fmt.Errorf("mysql.SearchScheduledSessions: encode next cursor: %w", err)
	}
	return results, count, next, nil
}

func encodeScheduledSessionSearchCursor(params model.ScheduledSessionSearchParams, queryText string, scope model.ScheduledSessionSearchScope, updateTime time.Time, sessionID string) (string, error) {
	filter := cursor.ScheduledSessionSearchFilter{
		TimeField:    params.TimeField,
		StartTime:    params.StartTime,
		EndTime:      params.EndTime,
		ResultViewed: params.ResultViewed,
	}
	timeField, startTime, endTime, resultViewed := filter.Binding()
	return cursor.EncodeScheduledSessionSearch(cursor.ScheduledSessionSearchCursor{
		Version:      cursor.ScheduledSessionSearchCursorVersion,
		QueryHash:    cursor.ScheduledSessionSearchQueryHash(queryText, string(scope), params.TaskID, filter),
		Scope:        string(scope),
		TaskID:       params.TaskID,
		TimeField:    timeField,
		StartTime:    startTime,
		EndTime:      endTime,
		ResultViewed: resultViewed,
		UpdateTime:   updateTime,
		SessionID:    sessionID,
	})
}
