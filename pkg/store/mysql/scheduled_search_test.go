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

	myGlobal := dialect.MySQL().ScheduledSessionSearch(tables, false)
	myScoped := dialect.MySQL().ScheduledSessionSearch(tables, true)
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

	pgGlobal := dialect.Postgres().ScheduledSessionSearch(tables, false)
	pgScoped := dialect.Postgres().ScheduledSessionSearch(tables, true)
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
	assert.Contains(t, pgGlobal.ContentRepresentative, "p.session_id === ?::text[]")
	assert.Contains(t, pgGlobal.ContentRepresentative, "ROW_NUMBER() OVER (PARTITION BY p.session_id ORDER BY p.msg_time DESC, p.message_id DESC)")

	for name, query := range map[string]string{
		"title": pgScoped.TitlePage, "content page": pgScoped.ContentPage, "representative": pgScoped.ContentRepresentative,
	} {
		flat := strings.Join(strings.Fields(query), " ")
		assert.Contains(t, flat, "p.task_id === ?", name)
		assert.Contains(t, flat, "p.user_id === ?", name)
	}
	assert.Contains(t, pgScoped.TitlePage, "s.task_id = ?")
	assert.Contains(t, pgScoped.ContentPage, "s.task_id = ?")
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
		execSQLFile(t, store, "../../../migrations/042_scheduled_content_search.sql")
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
	titles, next, err := scheduled.SearchScheduledSessions(ctx, "user-a", scheduledSearchParams("title", "季度报告", "", 2))
	require.NoError(t, err)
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

	decoded, err := cursorpkg.DecodeScheduledSessionSearch(next, "季度报告", "title", "")
	require.NoError(t, err)
	page2Params := scheduledSearchParams("title", "季度报告", "", 2)
	page2Params.AfterUpdateTime = decoded.UpdateTime
	page2Params.AfterSessionID = decoded.SessionID
	page2, next, err := scheduled.SearchScheduledSessions(ctx, "user-a", page2Params)
	require.NoError(t, err)
	require.Len(t, page2, 2)
	assert.Equal(t, "ss-1", page2[0].SessionID, "equal update_time breaks ties by session_id descending against ss-1")
	assert.Equal(t, "ss-3", page2[1].SessionID)
	assert.Empty(t, next)

	taskTitles, next, err := scheduled.SearchScheduledSessions(ctx, "user-a", scheduledSearchParams("title", "季度报告", "task-2", 20))
	require.NoError(t, err)
	require.Len(t, taskTitles, 1)
	assert.Equal(t, "ss-3", taskTitles[0].SessionID)
	assert.Empty(t, next)

	otherTitles, _, err := scheduled.SearchScheduledSessions(ctx, "user-b", scheduledSearchParams("title", "季度报告", "task-1", 20))
	require.NoError(t, err)
	assert.Empty(t, otherTitles, "another owner's task filter yields an empty result")

	ownerBTitles, _, err := scheduled.SearchScheduledSessions(ctx, "user-b", scheduledSearchParams("title", "季度报告", "", 20))
	require.NoError(t, err)
	require.Len(t, ownerBTitles, 1)
	assert.Equal(t, "ss-other", ownerBTitles[0].SessionID)

	// --- Content search: dedupe, latest representative, excluded content.
	content, next, err := scheduled.SearchScheduledSessions(ctx, "user-a", scheduledSearchParams("content", "季度报告", "", 2))
	require.NoError(t, err)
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

	decodedContent, err := cursorpkg.DecodeScheduledSessionSearch(next, "季度报告", "content", "")
	require.NoError(t, err)
	content2Params := scheduledSearchParams("content", "季度报告", "", 2)
	content2Params.AfterUpdateTime = decodedContent.UpdateTime
	content2Params.AfterSessionID = decodedContent.SessionID
	content2, next, err := scheduled.SearchScheduledSessions(ctx, "user-a", content2Params)
	require.NoError(t, err)
	require.Len(t, content2, 1)
	assert.Equal(t, "ss-4", content2[0].SessionID)
	assert.Empty(t, next)

	taskContent, _, err := scheduled.SearchScheduledSessions(ctx, "user-a", scheduledSearchParams("content", "季度报告", "task-2", 20))
	require.NoError(t, err)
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
	beforeDelete, _, err := scheduled.SearchScheduledSessions(ctx, "user-a", scheduledSearchParams("content", "季度报告", "", 20))
	require.NoError(t, err)
	found := false
	for _, r := range beforeDelete {
		if r.SessionID == "ss-del" {
			found = true
		}
	}
	require.True(t, found)
	require.NoError(t, scheduled.DeleteSession(ctx, "ss-del"))
	afterTitle, _, err := scheduled.SearchScheduledSessions(ctx, "user-a", scheduledSearchParams("title", "季度报告", "", 20))
	require.NoError(t, err)
	afterContent, _, err := scheduled.SearchScheduledSessions(ctx, "user-a", scheduledSearchParams("content", "季度报告", "", 20))
	require.NoError(t, err)
	for _, r := range append(afterTitle, afterContent...) {
		assert.NotEqual(t, "ss-del", r.SessionID)
	}

	// --- Real query plans use the dedicated indexes/projections.
	if testBackendIsPostgres() {
		titleQuery := dialect.Postgres().ScheduledSessionSearch(scheduledSearchDialectTables(), false).TitlePage
		titlePlan := explainScheduledPG(t, store, titleQuery, scheduledSearchPGPageArgs("user-a", "季度报告", "", scheduledSearchParams("title", "季度报告", "", 20), 20))
		assert.Contains(t, titlePlan, "idx_sched_title_search_bm25")
		assert.Contains(t, titlePlan, `"field":"user_id"`)

		titleScopedQuery := dialect.Postgres().ScheduledSessionSearch(scheduledSearchDialectTables(), true).TitlePage
		titleScopedPlan := explainScheduledPG(t, store, titleScopedQuery, scheduledSearchPGPageArgs("user-a", "季度报告", "task-2", scheduledSearchParams("title", "季度报告", "task-2", 20), 20))
		assert.Contains(t, titleScopedPlan, "idx_sched_title_search_bm25")
		assert.Contains(t, titleScopedPlan, `"field":"task_id"`)

		contentQueries := dialect.Postgres().ScheduledSessionSearch(scheduledSearchDialectTables(), false)
		contentPlan := explainScheduledPG(t, store, contentQueries.ContentPage, scheduledSearchPGPageArgs("user-a", "季度报告", "", scheduledSearchParams("content", "季度报告", "", 20), 20))
		assert.Contains(t, contentPlan, "idx_sched_message_search_bm25")
		assert.Contains(t, contentPlan, `"field":"user_id"`)

		scopedQueries := dialect.Postgres().ScheduledSessionSearch(scheduledSearchDialectTables(), true)
		scopedPlan := explainScheduledPG(t, store, scopedQueries.ContentPage, scheduledSearchPGPageArgs("user-a", "季度报告", "task-2", scheduledSearchParams("content", "季度报告", "task-2", 20), 20))
		assert.Contains(t, scopedPlan, "idx_sched_message_search_bm25")
		assert.Contains(t, scopedPlan, `"field":"task_id"`)

		repPlan := explainScheduledPG(t, store, contentQueries.ContentRepresentative,
			scheduledSearchRepresentativeArgs("user-a", "季度报告", "", dialect.TextArrayLiteral([]string{"ss-1", "ss-2"})))
		assert.Contains(t, repPlan, "idx_sched_message_search_bm25")
		assert.Contains(t, repPlan, `"field":"session_id"`)
	} else {
		myTitle := dialect.MySQL().ScheduledSessionSearch(scheduledSearchDialectTables(), false).TitleSingle
		var plan string
		require.NoError(t, store.db.GetContext(ctx, &plan, "EXPLAIN ANALYZE "+myTitle,
			scheduledSearchTitleMySQLArgs("user-a", "季度报告", "", scheduledSearchParams("title", "季度报告", "", 20), 20)...))
		assert.Contains(t, plan, "idx_scheduled_titles_title_ngram")

		myContent := dialect.MySQL().ScheduledSessionSearch(scheduledSearchDialectTables(), false).ContentSingle
		require.NoError(t, store.db.GetContext(ctx, &plan, "EXPLAIN ANALYZE "+myContent,
			scheduledSearchTitleMySQLArgs("user-a", "季度报告", "", scheduledSearchParams("content", "季度报告", "", 20), 20)...))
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
	_, _, err := interactive.SearchScheduledSessions(context.Background(), "user-a", scheduledSearchParams("title", "报告", "", 20))
	assert.Error(t, err, "interactive store view must not run scheduled search")

	st := &SessionStore{tables: scheduledTables, source: model.SessionSourceScheduled}
	_, _, err = st.SearchScheduledSessions(context.Background(), "user-a", scheduledSearchParams("title", "x", "", 20))
	assert.ErrorIs(t, err, model.ErrInvalidScheduledSearchQuery)
	_, _, err = st.SearchScheduledSessions(context.Background(), "user-a", scheduledSearchParams("all", "report", "", 20))
	assert.ErrorIs(t, err, model.ErrInvalidScheduledSearchScope)
	_, _, err = st.SearchScheduledSessions(context.Background(), "user-a", scheduledSearchParams("content", "report", "", 101))
	assert.ErrorIs(t, err, model.ErrInvalidScheduledSearchLimit)
	bad := scheduledSearchParams("title", "report", "", 20)
	bad.AfterSessionID = "ss-1"
	_, _, err = st.SearchScheduledSessions(context.Background(), "user-a", bad)
	assert.Error(t, err)
}
