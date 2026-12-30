package mysql

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cursorpkg "github.com/lush/blowball/pkg/cursor"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/store/dialect"
)

func scheduledSearchDialectTables() dialect.ScheduledSessionSearchTables {
	return dialect.ScheduledSessionSearchTables{
		Sessions: scheduledTables.Sessions, Messages: scheduledTables.Messages, Titles: scheduledTables.Titles,
		TitleProjection: scheduledTables.TitleSearchProjection, MessageProjection: scheduledTables.MessageSearchProjection,
	}
}

func TestScheduledSessionSearchSQLShape(t *testing.T) {
	tables := scheduledSearchDialectTables()

	myGlobal := dialect.MySQL().ScheduledSessionSearch(tables, dialect.ScheduledSessionSearchFilter{})
	myScoped := dialect.MySQL().ScheduledSessionSearch(tables, dialect.ScheduledSessionSearchFilter{TaskScoped: true})
	myTitle := strings.Join(strings.Fields(myGlobal.TitleSingle), " ")
	myTitleScoped := strings.Join(strings.Fields(myScoped.TitleSingle), " ")
	myContent := strings.Join(strings.Fields(myGlobal.ContentSingle), " ")
	myContentScoped := strings.Join(strings.Fields(myScoped.ContentSingle), " ")

	assert.Contains(t, myTitle, "MATCH(t.title) AGAINST (? IN NATURAL LANGUAGE MODE)")
	assert.Contains(t, myTitle, "s.user_id = ?")
	assert.Contains(t, myTitle, "s.update_time < ?")
	assert.Contains(t, myTitle, "s.session_id < ?")
	assert.Contains(t, myTitle, "ORDER BY s.update_time DESC, s.session_id DESC")
	assert.Contains(t, myTitle, "LIMIT ?")
	assert.NotContains(t, myTitle, "s.task_id = ?")
	assert.Contains(t, myTitleScoped, "AND s.task_id = ?")
	assert.Contains(t, myTitle, "scheduled_sessions s")
	assert.Contains(t, myTitle, "scheduled_titles t")
	assert.NotContains(t, myTitle, "scheduled_tasks")
	assert.NotContains(t, myTitle, "_deleted")
	assert.NotContains(t, strings.ToUpper(myTitle), "LIKE")

	assert.Contains(t, myContent, "MATCH(m.content) AGAINST (? IN NATURAL LANGUAGE MODE)")
	assert.Contains(t, myContent, "ROW_NUMBER() OVER (PARTITION BY m.session_id ORDER BY m.msg_time DESC, m.id DESC)")
	assert.Contains(t, myContent, "matched.match_rank = 1")
	assert.Contains(t, myContent, "matched.session_id < ?")
	assert.Contains(t, myContent, "s.user_id = ?")
	assert.NotContains(t, myContent, "scheduled_tasks")
	assert.NotContains(t, myContent, "_deleted")
	assert.NotContains(t, strings.ToUpper(myContent), "LIKE")
	assert.NotContains(t, myContent, "s.task_id = ?")
	assert.Contains(t, myContentScoped, "s.task_id = ?")
	window := strings.Index(myContent, "ROW_NUMBER() OVER")
	projection := strings.LastIndex(myContent[:window], "SELECT")
	assert.NotContains(t, myContent[projection:window], "content", "window input must not materialize message bodies")

	pgGlobal := dialect.Postgres().ScheduledSessionSearch(tables, dialect.ScheduledSessionSearchFilter{})
	pgScoped := dialect.Postgres().ScheduledSessionSearch(tables, dialect.ScheduledSessionSearchFilter{TaskScoped: true})
	for name, query := range map[string]string{"title": pgGlobal.TitlePage, "content page": pgGlobal.ContentPage, "representative": pgGlobal.ContentRepresentative} {
		flat := strings.Join(strings.Fields(query), " ")
		assert.Contains(t, flat, "p.user_id === ?", name)
		assert.NotContains(t, flat, "p.task_id === ?", name)
		assert.NotContains(t, flat, "scheduled_tasks", name)
		assert.NotContains(t, flat, "_deleted", name)
		assert.NotContains(t, strings.ToUpper(flat), "LIKE", name)
	}
	assert.Contains(t, pgGlobal.TitlePage, "scheduled_title_search_projection")
	assert.Contains(t, pgGlobal.TitlePage, "p.title ||| ?")
	assert.Contains(t, pgGlobal.TitlePage, "s.update_time < NULLIF(?, '')::timestamptz")
	assert.Contains(t, pgGlobal.ContentPage, "scheduled_message_search_projection")
	assert.Contains(t, pgGlobal.ContentPage, "p.content ||| ?")
	assert.Contains(t, pgGlobal.ContentRepresentative, "WITH page_candidates AS MATERIALIZED")
	assert.Contains(t, pgGlobal.ContentRepresentative, "p.session_id === ?::text[]")
	assert.Contains(t, pgGlobal.ContentRepresentative, "ROW_NUMBER() OVER (PARTITION BY pc.session_id ORDER BY pc.msg_time DESC, pc.message_id DESC)")

	for name, query := range map[string]string{
		"title": pgScoped.TitlePage, "content page": pgScoped.ContentPage, "representative": pgScoped.ContentRepresentative,
	} {
		flat := strings.Join(strings.Fields(query), " ")
		assert.Contains(t, flat, "p.task_id === ?", name)
		assert.Contains(t, flat, "p.user_id === ?", name)
	}
	assert.Contains(t, pgScoped.TitlePage, "s.task_id = ?")
	assert.Contains(t, pgScoped.ContentPage, "s.task_id = ?")

	// Count queries reuse the full-text candidates and session filters but omit
	// the cursor predicate and page limit.
	myTitleCount := strings.Join(strings.Fields(myGlobal.TitleCount), " ")
	myContentCount := strings.Join(strings.Fields(myGlobal.ContentCount), " ")
	assert.Contains(t, myTitleCount, "COUNT(*) AS count")
	assert.Contains(t, myTitleCount, "MATCH(t.title) AGAINST (? IN NATURAL LANGUAGE MODE)")
	assert.Contains(t, myTitleCount, "s.user_id = ?")
	assert.NotContains(t, myTitleCount, "LIMIT ?")
	assert.NotContains(t, myTitleCount, "s.session_id < ?")
	assert.Contains(t, myContentCount, "COUNT(DISTINCT m.session_id) AS count")
	assert.Contains(t, myContentCount, "MATCH(m.content) AGAINST (? IN NATURAL LANGUAGE MODE)")
	assert.NotContains(t, myContentCount, "LIMIT ?")
	assert.NotContains(t, myContentCount, "ROW_NUMBER()")
	for name, query := range map[string]string{"title count": strings.Join(strings.Fields(pgGlobal.TitleCount), " "), "content count": strings.Join(strings.Fields(pgGlobal.ContentCount), " ")} {
		assert.Contains(t, query, "COUNT(*) AS count", name)
		assert.Contains(t, query, "matched_sessions", name)
		assert.Contains(t, query, "p.user_id === ?", name)
		assert.NotContains(t, query, "LIMIT ?", name)
		assert.NotContains(t, query, "s.session_id < ?", name)
	}

	filtered := dialect.ScheduledSessionSearchFilter{
		TaskScoped: true, TimeField: "create_time", StartTime: true, EndTime: true, ResultViewed: "false",
	}
	myFiltered := dialect.MySQL().ScheduledSessionSearch(tables, filtered)
	pgFiltered := dialect.Postgres().ScheduledSessionSearch(tables, filtered)
	for name, query := range map[string]string{
		"mysql title": myFiltered.TitleSingle, "mysql title count": myFiltered.TitleCount,
		"mysql content": myFiltered.ContentSingle, "mysql content count": myFiltered.ContentCount,
		"pg title": pgFiltered.TitlePage, "pg title count": pgFiltered.TitleCount,
		"pg content": pgFiltered.ContentPage, "pg content count": pgFiltered.ContentCount,
	} {
		flat := strings.Join(strings.Fields(query), " ")
		assert.Contains(t, flat, "s.create_time >= ?", name)
		assert.Contains(t, flat, "s.create_time < ?", name)
		assert.Contains(t, flat, "s.result_viewed = FALSE", name)
	}
	for _, resultViewed := range []struct{ value, clause string }{
		{"true", "s.result_viewed = TRUE"},
		{"false", "s.result_viewed = FALSE"},
		{"null", "s.result_viewed IS NULL"},
	} {
		q := dialect.MySQL().ScheduledSessionSearch(tables, dialect.ScheduledSessionSearchFilter{ResultViewed: resultViewed.value})
		assert.Contains(t, q.TitleSingle, resultViewed.clause)
		assert.Contains(t, q.TitleCount, resultViewed.clause)
		assert.Contains(t, q.ContentSingle, resultViewed.clause)
		assert.Contains(t, q.ContentCount, resultViewed.clause)
		pgq := dialect.Postgres().ScheduledSessionSearch(tables, dialect.ScheduledSessionSearchFilter{ResultViewed: resultViewed.value})
		assert.Contains(t, pgq.TitlePage, resultViewed.clause)
		assert.Contains(t, pgq.TitleCount, resultViewed.clause)
		assert.Contains(t, pgq.ContentPage, resultViewed.clause)
		assert.Contains(t, pgq.ContentCount, resultViewed.clause)
	}
}

func setupScheduledSearchStore(t *testing.T) (*Store, *SessionStore, func()) {
	t.Helper()
	store, scheduled, cleanup := setupScheduledStore(t)
	ctx := context.Background()
	wrapped := cleanup
	if !testBackendIsPostgres() {
		_, _ = store.db.ExecContext(ctx, "DROP TABLE IF EXISTS scheduled_tasks")
		_, err := store.db.ExecContext(ctx, `CREATE TABLE scheduled_tasks (
			task_id CHAR(36) NOT NULL PRIMARY KEY,
			user_id CHAR(36) NOT NULL,
			name VARCHAR(255) NOT NULL,
			prompt MEDIUMTEXT NOT NULL,
			schedule_type VARCHAR(8) NOT NULL DEFAULT 'cron',
			timezone VARCHAR(64) NOT NULL DEFAULT 'UTC',
			deleted_at TIMESTAMP NULL,
			update_time TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
		require.NoError(t, err)
		execSQLFile(t, store, "../../../migrations/mysql/042_scheduled_content_search.sql")
		wrapped = func() {
			_, _ = store.db.ExecContext(context.Background(), "DROP TABLE IF EXISTS scheduled_tasks")
			cleanup()
		}
	}
	return store, scheduled, wrapped
}

func insertScheduledSearchSession(t *testing.T, store *Store, sessionID, userID, taskID, occurrenceID, runID string, updateTime time.Time) {
	t.Helper()
	_, err := store.db.ExecContext(context.Background(), `INSERT INTO scheduled_sessions
		(session_id, user_id, task_id, occurrence_id, run_id, trace_id, update_time, create_time)
		VALUES (?, ?, ?, ?, ?, 'trace-search', ?, ?)`,
		sessionID, userID, taskID, occurrenceID, runID, updateTime, updateTime)
	require.NoError(t, err)
}

func insertScheduledSearchTitle(t *testing.T, store *Store, sessionID, title string) {
	t.Helper()
	_, err := store.db.ExecContext(context.Background(), `INSERT INTO scheduled_titles
		(session_id, title, trace_id) VALUES (?, ?, 'trace-search')`, sessionID, title)
	require.NoError(t, err)
}

func insertScheduledSearchMessage(t *testing.T, store *Store, sessionID, agent, role, eventType string, msgTime time.Time, msgIndex int, content, runID, instanceID string) int64 {
	t.Helper()
	id, err := store.db.InsertIDContext(context.Background(), `INSERT INTO scheduled_messages
		(session_id, msg_time, agent, msg_index, role, event_type, content, trace_id, run_id, agent_instance_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'trace-search', ?, ?)`,
		sessionID, msgTime, agent, msgIndex, role, eventType, content, nilIfEmpty(runID), nilIfEmpty(instanceID))
	require.NoError(t, err)
	return id
}

func scheduledSearchParams(scope, query, taskID string, limit int) model.ScheduledSessionSearchParams {
	return model.ScheduledSessionSearchParams{
		Query: query, Scope: model.ScheduledSessionSearchScope(scope), TaskID: taskID, Limit: limit,
	}
}

func TestScheduledSessionSearch_RealBackendTitleAndContentBehavior(t *testing.T) {
	store, scheduled, cleanup := setupScheduledSearchStore(t)
	defer cleanup()
	ctx := context.Background()
	base := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

	// A soft-deleted parent task must not hide its live history sessions.
	_, err := store.db.ExecContext(ctx, `INSERT INTO scheduled_tasks
		(task_id, user_id, name, prompt, schedule_type, timezone, deleted_at)
		VALUES ('task-1', 'user-a', '季度报告 已删除任务', '生成季度报告', 'cron', 'UTC', ?)`, base)
	require.NoError(t, err)

	insertScheduledSearchSession(t, store, "ss-1", "user-a", "task-1", "occ-1", "run-1", base.Add(1000*time.Second))
	insertScheduledSearchSession(t, store, "ss-2", "user-a", "task-1", "occ-2", "run-2", base.Add(1000*time.Second))
	insertScheduledSearchSession(t, store, "ss-3", "user-a", "task-2", "occ-3", "run-3", base.Add(900*time.Second))
	insertScheduledSearchSession(t, store, "ss-4", "user-a", "task-2", "occ-4", "run-4", base.Add(950*time.Second))
	insertScheduledSearchSession(t, store, "ss-excl", "user-a", "task-1", "occ-e", "run-e", base.Add(1200*time.Second))
	insertScheduledSearchSession(t, store, "ss-other", "user-b", "task-other", "occ-o", "run-o", base.Add(1100*time.Second))

	insertScheduledSearchTitle(t, store, "ss-1", "季度报告 标题A")
	insertScheduledSearchTitle(t, store, "ss-2", "季度报告 标题B")
	insertScheduledSearchTitle(t, store, "ss-3", "季度报告 标题C")
	insertScheduledSearchTitle(t, store, "ss-4", "普通标题")
	insertScheduledSearchTitle(t, store, "ss-excl", "季度报告 仅排除正文")
	insertScheduledSearchTitle(t, store, "ss-other", "季度报告 他人")

	// ss-1 has several matching messages; the representative is the latest
	// (msg_time DESC, id DESC) match including the ID tie break.
	insertScheduledSearchMessage(t, store, "ss-1", "user", "user", "message", base.Add(100*time.Second), 0, "季度报告 旧版", "", "")
	insertScheduledSearchMessage(t, store, "ss-1", "Confucius", "assistant", "message", base.Add(300*time.Second), 1, "季度报告 同时间低ID", "", "")
	wantRepID := insertScheduledSearchMessage(t, store, "ss-1", "Confucius", "assistant", "token", base.Add(300*time.Second), 2, "季度报告 同时间高ID", "", "")
	insertScheduledSearchMessage(t, store, "ss-1", "user", "user", "message", base.Add(200*time.Second), 3, "季度报告 中间版", "", "")
	insertScheduledSearchMessage(t, store, "ss-2", "user", "user", "message", base.Add(100*time.Second), 0, "季度报告 第二会话", "", "")
	insertScheduledSearchMessage(t, store, "ss-3", "user", "user", "message", base.Add(100*time.Second), 0, "普通正文", "", "")
	insertScheduledSearchMessage(t, store, "ss-4", "user", "user", "message", base.Add(100*time.Second), 0, "季度报告 第四会话", "", "")
	insertScheduledSearchMessage(t, store, "ss-other", "user", "user", "message", base.Add(100*time.Second), 0, "季度报告 其他用户", "", "")

	// Excluded internal content cannot match; ss-excl has no searchable row.
	insertScheduledSearchMessage(t, store, "ss-excl", "Confucius", "tool", "tool_result", base.Add(100*time.Second), 0, "季度报告 工具", "", "")
	insertScheduledSearchMessage(t, store, "ss-excl", "Confucius", "assistant", "reasoning", base.Add(200*time.Second), 1, "季度报告 推理", "", "")
	insertScheduledSearchMessage(t, store, "ss-excl", "Confucius", "assistant", "agent_start", base.Add(300*time.Second), 2, "季度报告 生命周期", "", "")
	insertScheduledSearchMessage(t, store, "ss-excl", "worker", "assistant", "message", base.Add(400*time.Second), 3, "季度报告 子代理", "run-sub", "inst-sub")

	// Deleted archives and ordinary interactive tables never participate.
	_, err = store.db.ExecContext(ctx, `INSERT INTO scheduled_sessions_deleted
		(session_id, user_id, task_id, occurrence_id, run_id, trace_id, update_time, create_time, deletion_id)
		VALUES ('ss-archived', 'user-a', 'task-1', 'occ-a', 'run-a', 'trace-search', ?, ?, 'del-1')`, base, base)
	require.NoError(t, err)
	_, err = store.db.ExecContext(ctx, `INSERT INTO scheduled_titles_deleted
		(session_id, title, trace_id, deletion_id) VALUES ('ss-archived', '季度报告 归档标题', 'trace-search', 'del-1')`)
	require.NoError(t, err)
	_, err = store.db.ExecContext(ctx, `INSERT INTO scheduled_messages_deleted
		(id, session_id, msg_time, agent, msg_index, role, event_type, content, trace_id, deletion_id)
		VALUES (999991, 'ss-archived', ?, 'user', 0, 'user', 'message', '季度报告 归档正文', 'trace-search', 'del-1')`, base)
	require.NoError(t, err)
	_, err = store.db.ExecContext(ctx, `INSERT INTO sessions (session_id, user_id, trace_id) VALUES ('os-1', 'user-a', 'trace-search')`)
	require.NoError(t, err)
	_, err = store.db.ExecContext(ctx, `INSERT INTO titles (session_id, title, trace_id) VALUES ('os-1', '季度报告 普通会话标题', 'trace-search')`)
	require.NoError(t, err)
	_, err = store.db.ExecContext(ctx, `INSERT INTO messages
		(session_id, msg_time, agent, msg_index, role, event_type, content, trace_id)
		VALUES ('os-1', ?, 'user', 0, 'user', 'message', '季度报告 普通会话正文', 'trace-search')`, base)
	require.NoError(t, err)

	// --- Title search: global page + cursor + tie break + owner/task scope.
	titles, titleCount, next, err := scheduled.SearchScheduledSessions(ctx, "user-a", scheduledSearchParams("title", "季度报告", "", 2))
	require.NoError(t, err)
	assert.Equal(t, int64(4), titleCount, "distinct matching title sessions before cursor pagination")
	require.Len(t, titles, 2)
	assert.Equal(t, "ss-excl", titles[0].SessionID, "latest live session first")
	assert.Equal(t, "ss-2", titles[1].SessionID)
	assert.Equal(t, "title", titles[0].Match.Type)
	assert.Equal(t, "季度报告 仅排除正文", titles[0].Title)
	assert.Nil(t, titles[0].Match.MessageID)
	assert.Nil(t, titles[0].Match.MsgIndex)
	assert.Nil(t, titles[0].Match.MsgTime)
	assert.Empty(t, titles[0].Match.Role)
	assert.NotEmpty(t, next)

	decoded, err := cursorpkg.DecodeScheduledSessionSearch(next, "季度报告", "title", "", cursorpkg.ScheduledSessionSearchFilter{})
	require.NoError(t, err)
	page2Params := scheduledSearchParams("title", "季度报告", "", 2)
	page2Params.AfterUpdateTime = decoded.UpdateTime
	page2Params.AfterSessionID = decoded.SessionID
	page2, page2Count, next, err := scheduled.SearchScheduledSessions(ctx, "user-a", page2Params)
	require.NoError(t, err)
	assert.Equal(t, int64(4), page2Count, "count does not shrink on later cursor pages")
	require.Len(t, page2, 2)
	assert.Equal(t, "ss-1", page2[0].SessionID, "equal update_time breaks ties by session_id descending against ss-1")
	assert.Equal(t, "ss-3", page2[1].SessionID)
	assert.Empty(t, next)

	taskTitles, taskTitleCount, next, err := scheduled.SearchScheduledSessions(ctx, "user-a", scheduledSearchParams("title", "季度报告", "task-2", 20))
	require.NoError(t, err)
	assert.Equal(t, int64(1), taskTitleCount)
	require.Len(t, taskTitles, 1)
	assert.Equal(t, "ss-3", taskTitles[0].SessionID)
	assert.Empty(t, next)

	otherTitles, otherCount, _, err := scheduled.SearchScheduledSessions(ctx, "user-b", scheduledSearchParams("title", "季度报告", "task-1", 20))
	require.NoError(t, err)
	assert.Empty(t, otherTitles, "another owner's task filter yields an empty result")
	assert.Zero(t, otherCount)

	ownerBTitles, ownerBCount, _, err := scheduled.SearchScheduledSessions(ctx, "user-b", scheduledSearchParams("title", "季度报告", "", 20))
	require.NoError(t, err)
	assert.Equal(t, int64(1), ownerBCount)
	require.Len(t, ownerBTitles, 1)
	assert.Equal(t, "ss-other", ownerBTitles[0].SessionID)

	// --- Content search: dedupe, latest representative, excluded content.
	content, contentCount, next, err := scheduled.SearchScheduledSessions(ctx, "user-a", scheduledSearchParams("content", "季度报告", "", 2))
	require.NoError(t, err)
	assert.Equal(t, int64(3), contentCount, "multi-message session ss-1 counts once")
	require.Len(t, content, 2)
	assert.Equal(t, "ss-2", content[0].SessionID)
	assert.Equal(t, "ss-1", content[1].SessionID)
	assert.Equal(t, "content", content[1].Match.Type)
	require.NotNil(t, content[1].Match.MessageID)
	assert.Equal(t, wantRepID, *content[1].Match.MessageID, "latest matching message represents the session")
	require.NotNil(t, content[1].Match.MsgTime)
	assert.Equal(t, base.Add(300*time.Second), content[1].Match.MsgTime.UTC())
	assert.Equal(t, "季度报告 同时间高ID", content[1].Match.Snippet)
	assert.NotEmpty(t, next)

	decodedContent, err := cursorpkg.DecodeScheduledSessionSearch(next, "季度报告", "content", "", cursorpkg.ScheduledSessionSearchFilter{})
	require.NoError(t, err)
	content2Params := scheduledSearchParams("content", "季度报告", "", 2)
	content2Params.AfterUpdateTime = decodedContent.UpdateTime
	content2Params.AfterSessionID = decodedContent.SessionID
	content2, content2Count, next, err := scheduled.SearchScheduledSessions(ctx, "user-a", content2Params)
	require.NoError(t, err)
	assert.Equal(t, int64(3), content2Count, "count is independent of the cursor page")
	require.Len(t, content2, 1)
	assert.Equal(t, "ss-4", content2[0].SessionID)
	assert.Empty(t, next)

	taskContent, taskContentCount, _, err := scheduled.SearchScheduledSessions(ctx, "user-a", scheduledSearchParams("content", "季度报告", "task-2", 20))
	require.NoError(t, err)
	assert.Equal(t, int64(1), taskContentCount)
	require.Len(t, taskContent, 1)
	assert.Equal(t, "ss-4", taskContent[0].SessionID)
	for _, r := range taskContent {
		assert.NotEqual(t, "ss-3", r.SessionID, "title match must not leak into content scope")
		assert.NotEqual(t, "ss-excl", r.SessionID, "excluded content must not match")
	}

	// --- Deleting a session removes it from both searches.
	insertScheduledSearchSession(t, store, "ss-del", "user-a", "task-1", "occ-d", "run-d", base.Add(1300*time.Second))
	insertScheduledSearchTitle(t, store, "ss-del", "季度报告 将删除")
	insertScheduledSearchMessage(t, store, "ss-del", "user", "user", "message", base.Add(100*time.Second), 0, "季度报告 删除前正文", "", "")
	beforeDelete, beforeDeleteCount, _, err := scheduled.SearchScheduledSessions(ctx, "user-a", scheduledSearchParams("content", "季度报告", "", 20))
	require.NoError(t, err)
	assert.Equal(t, int64(4), beforeDeleteCount)
	found := false
	for _, r := range beforeDelete {
		if r.SessionID == "ss-del" {
			found = true
		}
	}
	require.True(t, found)
	require.NoError(t, scheduled.DeleteSession(ctx, "ss-del"))
	afterTitle, afterTitleCount, _, err := scheduled.SearchScheduledSessions(ctx, "user-a", scheduledSearchParams("title", "季度报告", "", 20))
	require.NoError(t, err)
	assert.Equal(t, int64(4), afterTitleCount)
	afterContent, afterContentCount, _, err := scheduled.SearchScheduledSessions(ctx, "user-a", scheduledSearchParams("content", "季度报告", "", 20))
	require.NoError(t, err)
	assert.Equal(t, int64(3), afterContentCount)
	for _, r := range append(afterTitle, afterContent...) {
		assert.NotEqual(t, "ss-del", r.SessionID)
	}

	// --- Real query plans use the dedicated indexes/projections.
	globalFilter := dialect.ScheduledSessionSearchFilter{}
	if testBackendIsPostgres() {
		titleQueries := dialect.Postgres().ScheduledSessionSearch(scheduledSearchDialectTables(), globalFilter)
		titlePlan := explainScheduledPG(t, store, titleQueries.TitlePage, scheduledSearchPGPageArgs("user-a", "季度报告", "", scheduledSearchParams("title", "季度报告", "", 20), 20))
		assert.Contains(t, titlePlan, "idx_sched_title_search_bm25")
		assert.Contains(t, titlePlan, `"field":"user_id"`)
		titleCountPlan := explainScheduledPG(t, store, titleQueries.TitleCount, scheduledSearchPGCountArgs("user-a", "季度报告", "", scheduledSearchParams("title", "季度报告", "", 20)))
		assert.Contains(t, titleCountPlan, "idx_sched_title_search_bm25")
		assert.Contains(t, titleCountPlan, `"field":"user_id"`)

		titleScopedQueries := dialect.Postgres().ScheduledSessionSearch(scheduledSearchDialectTables(), dialect.ScheduledSessionSearchFilter{TaskScoped: true})
		titleScopedPlan := explainScheduledPG(t, store, titleScopedQueries.TitlePage, scheduledSearchPGPageArgs("user-a", "季度报告", "task-2", scheduledSearchParams("title", "季度报告", "task-2", 20), 20))
		assert.Contains(t, titleScopedPlan, "idx_sched_title_search_bm25")
		assert.Contains(t, titleScopedPlan, `"field":"task_id"`)

		contentQueries := dialect.Postgres().ScheduledSessionSearch(scheduledSearchDialectTables(), globalFilter)
		contentPlan := explainScheduledPG(t, store, contentQueries.ContentPage, scheduledSearchPGPageArgs("user-a", "季度报告", "", scheduledSearchParams("content", "季度报告", "", 20), 20))
		assert.Contains(t, contentPlan, "idx_sched_message_search_bm25")
		assert.Contains(t, contentPlan, `"field":"user_id"`)
		contentCountPlan := explainScheduledPG(t, store, contentQueries.ContentCount, scheduledSearchPGCountArgs("user-a", "季度报告", "", scheduledSearchParams("content", "季度报告", "", 20)))
		assert.Contains(t, contentCountPlan, "idx_sched_message_search_bm25")
		assert.Contains(t, contentCountPlan, `"field":"user_id"`)

		scopedQueries := dialect.Postgres().ScheduledSessionSearch(scheduledSearchDialectTables(), dialect.ScheduledSessionSearchFilter{TaskScoped: true})
		scopedPlan := explainScheduledPG(t, store, scopedQueries.ContentPage, scheduledSearchPGPageArgs("user-a", "季度报告", "task-2", scheduledSearchParams("content", "季度报告", "task-2", 20), 20))
		assert.Contains(t, scopedPlan, "idx_sched_message_search_bm25")
		assert.Contains(t, scopedPlan, `"field":"task_id"`)

		repPlan := explainScheduledPG(t, store, contentQueries.ContentRepresentative,
			scheduledSearchRepresentativeArgs("user-a", "季度报告", "", dialect.TextArrayLiteral([]string{"ss-1", "ss-2"})))
		assert.Contains(t, repPlan, "idx_sched_message_search_bm25")
		assert.Contains(t, repPlan, `"field":"session_id"`)
	} else {
		myQueries := dialect.MySQL().ScheduledSessionSearch(scheduledSearchDialectTables(), globalFilter)
		var plan string
		require.NoError(t, store.db.GetContext(ctx, &plan, "EXPLAIN ANALYZE "+myQueries.TitleSingle,
			scheduledSearchTitleMySQLArgs("user-a", "季度报告", "", scheduledSearchParams("title", "季度报告", "", 20), 20)...))
		assert.Contains(t, plan, "idx_scheduled_titles_title_ngram")
		require.NoError(t, store.db.GetContext(ctx, &plan, "EXPLAIN ANALYZE "+myQueries.TitleCount,
			scheduledSearchTitleMySQLCountArgs("user-a", "季度报告", "", scheduledSearchParams("title", "季度报告", "", 20))...))
		assert.Contains(t, plan, "idx_scheduled_titles_title_ngram")

		require.NoError(t, store.db.GetContext(ctx, &plan, "EXPLAIN ANALYZE "+myQueries.ContentSingle,
			scheduledSearchContentMySQLArgs("user-a", "季度报告", "", scheduledSearchParams("content", "季度报告", "", 20), 20)...))
		assert.Contains(t, plan, "idx_scheduled_messages_content_ngram")
		require.NoError(t, store.db.GetContext(ctx, &plan, "EXPLAIN ANALYZE "+myQueries.ContentCount,
			scheduledSearchContentMySQLCountArgs("user-a", "季度报告", "", scheduledSearchParams("content", "季度报告", "", 20))...))
		assert.Contains(t, plan, "idx_scheduled_messages_content_ngram")
	}
}

func explainScheduledPG(t *testing.T, store *Store, query string, args []any) string {
	t.Helper()
	var rows []string
	require.NoError(t, store.db.SelectContext(context.Background(), &rows, "EXPLAIN (ANALYZE, FORMAT TEXT) "+query, args...))
	return strings.Join(rows, "\n")
}

func TestScheduledSessionSearch_ValidationAndSourceGuard(t *testing.T) {
	interactive := &SessionStore{tables: interactiveTables, source: model.SessionSourceInteractive}
	_, _, _, err := interactive.SearchScheduledSessions(context.Background(), "user-a", scheduledSearchParams("title", "报告", "", 20))
	assert.Error(t, err, "interactive store view must not run scheduled search")

	st := &SessionStore{tables: scheduledTables, source: model.SessionSourceScheduled}
	_, _, _, err = st.SearchScheduledSessions(context.Background(), "user-a", scheduledSearchParams("title", "x", "", 20))
	assert.ErrorIs(t, err, model.ErrInvalidScheduledSearchQuery)
	_, _, _, err = st.SearchScheduledSessions(context.Background(), "user-a", scheduledSearchParams("all", "report", "", 20))
	assert.ErrorIs(t, err, model.ErrInvalidScheduledSearchScope)
	_, _, _, err = st.SearchScheduledSessions(context.Background(), "user-a", scheduledSearchParams("content", "report", "", 101))
	assert.ErrorIs(t, err, model.ErrInvalidScheduledSearchLimit)
	badTime := scheduledSearchParams("title", "report", "", 20)
	badTime.TimeField = "scheduled_for"
	_, _, _, err = st.SearchScheduledSessions(context.Background(), "user-a", badTime)
	assert.ErrorIs(t, err, model.ErrInvalidScheduledSearchTimeField)
	start, end := time.Unix(200, 0).UTC(), time.Unix(100, 0).UTC()
	badRange := scheduledSearchParams("title", "report", "", 20)
	badRange.StartTime, badRange.EndTime = &start, &end
	_, _, _, err = st.SearchScheduledSessions(context.Background(), "user-a", badRange)
	assert.ErrorIs(t, err, model.ErrInvalidScheduledSearchTimeRange)
	badViewed := scheduledSearchParams("title", "report", "", 20)
	badViewed.ResultViewed = model.ResultViewedFilter("maybe")
	_, _, _, err = st.SearchScheduledSessions(context.Background(), "user-a", badViewed)
	assert.ErrorIs(t, err, model.ErrInvalidResultViewed)
	bad := scheduledSearchParams("title", "report", "", 20)
	bad.AfterSessionID = "ss-1"
	_, _, _, err = st.SearchScheduledSessions(context.Background(), "user-a", bad)
	assert.Error(t, err)
}

func TestScheduledSessionSearch_FiltersAndDistinctCount(t *testing.T) {
	store, scheduled, cleanup := setupScheduledSearchStore(t)
	defer cleanup()
	ctx := context.Background()
	base := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	falseValue, trueValue := false, true

	seed := func(sessionID, userID, taskID string, create, update time.Time, viewed *bool) {
		t.Helper()
		insertScheduledSearchSession(t, store, sessionID, userID, taskID, "occ-"+sessionID, "run-"+sessionID, update)
		// Move update_time to a placeholder while other columns change so the
		// PostgreSQL touch trigger does not replace the intended timestamp.
		_, err := store.db.ExecContext(ctx, `UPDATE scheduled_sessions
			SET create_time = ?, update_time = ?, result_viewed = ? WHERE session_id = ?`,
			create, update.Add(-time.Hour), viewed, sessionID)
		require.NoError(t, err)
		_, err = store.db.ExecContext(ctx, `UPDATE scheduled_sessions SET update_time = ? WHERE session_id = ?`, update, sessionID)
		require.NoError(t, err)
		insertScheduledSearchTitle(t, store, sessionID, "季度报告 标题 "+sessionID)
	}
	seed("ss-null", "user-a", "task-1", base.Add(1000*time.Second), base.Add(2000*time.Second), nil)
	seed("ss-false", "user-a", "task-1", base.Add(2000*time.Second), base.Add(3000*time.Second), &falseValue)
	seed("ss-false-2", "user-a", "task-1", base.Add(3000*time.Second), base.Add(1000*time.Second), &falseValue)
	seed("ss-true", "user-a", "task-1", base.Add(4000*time.Second), base.Add(4000*time.Second), &trueValue)
	seed("ss-task2", "user-a", "task-2", base.Add(2500*time.Second), base.Add(3500*time.Second), &falseValue)
	seed("ss-other", "user-b", "task-1", base.Add(2500*time.Second), base.Add(2500*time.Second), &falseValue)

	insertScheduledSearchMessage(t, store, "ss-null", "user", "user", "message", base.Add(10*time.Second), 0, "季度报告 null", "", "")
	insertScheduledSearchMessage(t, store, "ss-false", "user", "user", "message", base.Add(10*time.Second), 0, "季度报告 false", "", "")
	insertScheduledSearchMessage(t, store, "ss-false-2", "user", "user", "message", base.Add(10*time.Second), 0, "季度报告 false 旧", "", "")
	insertScheduledSearchMessage(t, store, "ss-false-2", "user", "user", "message", base.Add(20*time.Second), 1, "季度报告 false 新", "", "")
	insertScheduledSearchMessage(t, store, "ss-true", "user", "user", "message", base.Add(10*time.Second), 0, "季度报告 true", "", "")
	insertScheduledSearchMessage(t, store, "ss-task2", "user", "user", "message", base.Add(10*time.Second), 0, "季度报告 task2", "", "")
	insertScheduledSearchMessage(t, store, "ss-other", "user", "user", "message", base.Add(10*time.Second), 0, "季度报告 other", "", "")

	ids := func(rows []model.ScheduledSessionSearchResult) []string {
		out := make([]string, 0, len(rows))
		for _, row := range rows {
			out = append(out, row.SessionID)
		}
		return out
	}
	search := func(userID, scope string, mutate func(*model.ScheduledSessionSearchParams)) ([]model.ScheduledSessionSearchResult, int64, string) {
		t.Helper()
		params := scheduledSearchParams(scope, "季度报告", "task-1", 20)
		if mutate != nil {
			mutate(&params)
		}
		rows, count, next, err := scheduled.SearchScheduledSessions(ctx, userID, params)
		require.NoError(t, err)
		return rows, count, next
	}
	viewedState := func(t *testing.T, got *bool, want *bool) {
		t.Helper()
		if want == nil {
			assert.Nil(t, got)
			return
		}
		require.NotNil(t, got)
		assert.Equal(t, *want, *got)
	}

	// Default title page: owner/task scoped, update_time ordering, independent count.
	page, count, next := search("user-a", "title", func(p *model.ScheduledSessionSearchParams) { p.Limit = 2 })
	assert.Equal(t, int64(4), count)
	assert.Equal(t, []string{"ss-true", "ss-false"}, ids(page))
	viewedState(t, page[0].ResultViewed, &trueValue)
	viewedState(t, page[1].ResultViewed, &falseValue)
	require.NotEmpty(t, next)
	decoded, err := cursorpkg.DecodeScheduledSessionSearch(next, "季度报告", "title", "task-1", cursorpkg.ScheduledSessionSearchFilter{})
	require.NoError(t, err)
	page2, count, next := search("user-a", "title", func(p *model.ScheduledSessionSearchParams) {
		p.Limit = 2
		p.AfterUpdateTime, p.AfterSessionID = decoded.UpdateTime, decoded.SessionID
	})
	assert.Equal(t, int64(4), count, "count must not depend on the cursor page")
	assert.Equal(t, []string{"ss-null", "ss-false-2"}, ids(page2))
	viewedState(t, page2[0].ResultViewed, nil)
	viewedState(t, page2[1].ResultViewed, &falseValue)
	assert.Empty(t, next)

	// Tri-state result_viewed filtering and response state.
	rows, count, _ := search("user-a", "title", func(p *model.ScheduledSessionSearchParams) { p.ResultViewed = model.ResultViewedTrue })
	assert.Equal(t, int64(1), count)
	assert.Equal(t, []string{"ss-true"}, ids(rows))
	rows, count, _ = search("user-a", "title", func(p *model.ScheduledSessionSearchParams) { p.ResultViewed = model.ResultViewedFalse })
	assert.Equal(t, int64(2), count)
	assert.Equal(t, []string{"ss-false", "ss-false-2"}, ids(rows))
	for _, row := range rows {
		viewedState(t, row.ResultViewed, &falseValue)
	}
	rows, count, _ = search("user-a", "title", func(p *model.ScheduledSessionSearchParams) { p.ResultViewed = model.ResultViewedNull })
	assert.Equal(t, int64(1), count)
	assert.Equal(t, []string{"ss-null"}, ids(rows))
	viewedState(t, rows[0].ResultViewed, nil)
	rows, count, _ = search("user-a", "title", nil)
	assert.Equal(t, int64(4), count, "omitted filter leaves all three states eligible")
	assert.Len(t, rows, 4)

	// Half-open date bounds on the selected field; search ordering stays update_time.
	start, end := base.Add(2000*time.Second), base.Add(4000*time.Second)
	rows, count, _ = search("user-a", "title", func(p *model.ScheduledSessionSearchParams) {
		p.TimeField = "create_time"
		p.StartTime, p.EndTime = &start, &end
	})
	assert.Equal(t, int64(2), count, "create_time start is inclusive and end is exclusive")
	assert.Equal(t, []string{"ss-false", "ss-false-2"}, ids(rows), "ordering stays update_time DESC")
	rows, count, _ = search("user-a", "title", func(p *model.ScheduledSessionSearchParams) {
		p.TimeField = "create_time"
		p.StartTime = new(base.Add(3000 * time.Second))
	})
	assert.Equal(t, int64(2), count)
	assert.Equal(t, []string{"ss-true", "ss-false-2"}, ids(rows))
	rows, count, _ = search("user-a", "title", func(p *model.ScheduledSessionSearchParams) {
		p.TimeField = "create_time"
		p.EndTime = new(base.Add(2000 * time.Second))
	})
	assert.Equal(t, int64(1), count)
	assert.Equal(t, []string{"ss-null"}, ids(rows))
	rows, count, _ = search("user-a", "title", func(p *model.ScheduledSessionSearchParams) {
		p.StartTime = new(base.Add(1000 * time.Second))
		p.EndTime = new(base.Add(3000 * time.Second))
	})
	assert.Equal(t, int64(2), count, "update_time bounds [1000,3000)")
	assert.Equal(t, []string{"ss-null", "ss-false-2"}, ids(rows))
	rows, count, _ = search("user-a", "title", func(p *model.ScheduledSessionSearchParams) {
		p.ResultViewed = model.ResultViewedFalse
		p.TimeField = "create_time"
		p.StartTime = new(base.Add(1000 * time.Second))
		p.EndTime = new(base.Add(3000 * time.Second))
	})
	assert.Equal(t, int64(1), count, "task, date, viewed and owner conditions combine")
	assert.Equal(t, []string{"ss-false"}, ids(rows))

	// Owner isolation keeps another user's matching false session out.
	rows, count, _ = search("user-b", "title", func(p *model.ScheduledSessionSearchParams) { p.ResultViewed = model.ResultViewedFalse })
	assert.Equal(t, int64(1), count)
	assert.Equal(t, []string{"ss-other"}, ids(rows))

	// Content search filters and distinct-session count across cursor pages.
	contentFilter := cursorpkg.ScheduledSessionSearchFilter{
		TimeField: "update_time", ResultViewed: model.ResultViewedFalse,
	}
	contentPage, count, next := search("user-a", "content", func(p *model.ScheduledSessionSearchParams) {
		p.ResultViewed = model.ResultViewedFalse
		p.Limit = 1
	})
	assert.Equal(t, int64(2), count, "ss-false-2 has two matching messages but counts once")
	assert.Equal(t, []string{"ss-false"}, ids(contentPage))
	require.NotEmpty(t, next)
	decodedContent, err := cursorpkg.DecodeScheduledSessionSearch(next, "季度报告", "content", "task-1", contentFilter)
	require.NoError(t, err)
	contentPage2, count, next := search("user-a", "content", func(p *model.ScheduledSessionSearchParams) {
		p.ResultViewed = model.ResultViewedFalse
		p.Limit = 1
		p.AfterUpdateTime, p.AfterSessionID = decodedContent.UpdateTime, decodedContent.SessionID
	})
	assert.Equal(t, int64(2), count, "content count stays the same on the second page")
	assert.Equal(t, []string{"ss-false-2"}, ids(contentPage2))
	assert.Empty(t, next)
	assert.NotNil(t, contentPage2[0].Match.MessageID)
	assert.Equal(t, "季度报告 false 新", contentPage2[0].Match.Snippet)

	contentCreate, count, _ := search("user-a", "content", func(p *model.ScheduledSessionSearchParams) {
		p.TimeField = "create_time"
		p.StartTime, p.EndTime = &start, &end
	})
	assert.Equal(t, int64(2), count)
	assert.Equal(t, []string{"ss-false", "ss-false-2"}, ids(contentCreate))
}
