package mysql

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/store/dialect"
	"github.com/lush/blowball/pkg/store/testsupport"
)

func openPGScheduledSearchStore(t *testing.T, key string) (*Store, string) {
	t.Helper()
	dsn := testsupport.PostgresTestDSN(key)
	if dsn == "" {
		t.Skip("PG_TEST_DSN not set; skipping PostgreSQL scheduled search test")
	}
	store, err := NewForBackend(dialect.PostgresBackend, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	testsupport.ResetPostgresSchema(t, dsn)
	return store, dsn
}

func pgExecFile(t *testing.T, dsn, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	ctx := context.Background()
	cfg, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	conn, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.PgConn().Exec(ctx, string(raw)).ReadAll(); err != nil {
		t.Fatalf("apply %s: %v", path, err)
	}
}

func pgExec(t *testing.T, store *Store, query string, args ...any) {
	t.Helper()
	_, err := store.db.ExecContext(context.Background(), query, args...)
	require.NoError(t, err, query)
}

func TestPostgresScheduledSearchMigration_BackfillsExistingRows(t *testing.T) {
	store, dsn := openPGScheduledSearchStore(t, "sched_search_backfill")
	ctx := context.Background()

	// Remove the 042 objects so authoritative rows can be seeded in the
	// pre-migration state; the real migration file then backfills them.
	for _, stmt := range []string{
		"DROP TRIGGER IF EXISTS trg_scheduled_tasks_search_projection_write ON scheduled_tasks",
		"DROP TRIGGER IF EXISTS trg_scheduled_tasks_search_projection_delete ON scheduled_tasks",
		"DROP TRIGGER IF EXISTS trg_scheduled_titles_search_projection_write ON scheduled_titles",
		"DROP TRIGGER IF EXISTS trg_scheduled_titles_search_projection_delete ON scheduled_titles",
		"DROP TRIGGER IF EXISTS trg_scheduled_messages_search_projection_write ON scheduled_messages",
		"DROP TRIGGER IF EXISTS trg_scheduled_messages_search_projection_delete ON scheduled_messages",
		"DROP TRIGGER IF EXISTS trg_scheduled_sessions_search_projection_delete ON scheduled_sessions",
		"DROP TABLE IF EXISTS scheduled_task_search_projection",
		"DROP TABLE IF EXISTS scheduled_title_search_projection",
		"DROP TABLE IF EXISTS scheduled_message_search_projection",
	} {
		pgExec(t, store, stmt)
	}

	pgExec(t, store, `INSERT INTO scheduled_tasks
		(task_id, user_id, name, prompt, schedule_type, timezone, deleted_at, update_time)
		VALUES ('t-live', 'u1', '季度报告 任务', '生成季度报告', 'cron', 'UTC', NULL, '2026-01-01T00:00:00Z'),
		       ('t-deleted', 'u1', '季度报告 已删除', '生成季度报告', 'cron', 'UTC', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`)
	pgExec(t, store, `INSERT INTO scheduled_sessions
		(session_id, user_id, task_id, occurrence_id, run_id, trace_id)
		VALUES ('s-existing', 'u1', 't-live', 'occ-existing', 'run-existing', 'trace-existing')`)
	pgExec(t, store, `INSERT INTO scheduled_titles (session_id, title, trace_id)
		VALUES ('s-existing', '季度报告 标题', 'trace-existing')`)
	pgExec(t, store, `INSERT INTO scheduled_messages
		(session_id, msg_time, agent, msg_index, role, event_type, content, trace_id)
		VALUES ('s-existing', '2026-01-01T00:00:01Z', 'user', 0, 'user', 'message', '季度报告 既有正文', 'trace-existing'),
		       ('s-existing', '2026-01-01T00:00:02Z', 'Confucius', 1, 'tool', 'tool_result', '季度报告 工具', 'trace-existing')`)

	pgExecFile(t, dsn, "../../../migrations/postgres/042_scheduled_content_search.sql")

	var taskCount, titleCount, messageCount int
	require.NoError(t, store.db.GetContext(ctx, &taskCount, `SELECT COUNT(*) FROM scheduled_task_search_projection`))
	require.NoError(t, store.db.GetContext(ctx, &titleCount, `SELECT COUNT(*) FROM scheduled_title_search_projection`))
	require.NoError(t, store.db.GetContext(ctx, &messageCount, `SELECT COUNT(*) FROM scheduled_message_search_projection`))
	assert.Equal(t, 1, taskCount, "live existing task backfilled; deleted task excluded")
	assert.Equal(t, 1, titleCount)
	assert.Equal(t, 1, messageCount, "only searchable existing message backfilled")

	var taskUser, taskName string
	require.NoError(t, store.db.QueryRowxContext(ctx, `SELECT user_id, name FROM scheduled_task_search_projection
		WHERE task_id = 't-live'`).Scan(&taskUser, &taskName))
	assert.Equal(t, "u1", taskUser)
	assert.Equal(t, "季度报告 任务", taskName)

	for _, index := range []string{"idx_sched_task_search_bm25", "idx_sched_title_search_bm25", "idx_sched_message_search_bm25"} {
		var n int
		require.NoError(t, store.db.GetContext(ctx, &n, `SELECT COUNT(*) FROM pg_indexes
			WHERE schemaname = 'public' AND indexname = ?`, index))
		assert.Equal(t, 1, n, index)
	}

	// Triggers installed by the migration keep subsequent writes synchronized.
	pgExec(t, store, `UPDATE scheduled_titles SET title = '更新后的标题' WHERE session_id = 's-existing'`)
	var title string
	require.NoError(t, store.db.GetContext(ctx, &title, `SELECT title FROM scheduled_title_search_projection WHERE session_id = 's-existing'`))
	assert.Equal(t, "更新后的标题", title)
}

func TestPostgresScheduledSearchProjections_SyncLifecycleAndExclusions(t *testing.T) {
	store, _ := openPGScheduledSearchStore(t, "sched_search_projections")
	ctx := context.Background()
	require.NoError(t, store.CreateUser(ctx, userForTest("u1", "u1")))

	pgExec(t, store, `INSERT INTO scheduled_tasks
		(task_id, user_id, name, prompt, schedule_type, timezone)
		VALUES ('t-1', 'u1', '日报任务', '生成季度报告', 'cron', 'UTC')`)
	pgExec(t, store, `INSERT INTO scheduled_sessions
		(session_id, user_id, task_id, occurrence_id, run_id, trace_id)
		VALUES ('s-1', 'u1', 't-1', 'occ-1', 'run-1', 'trace-1'),
		       ('s-2', 'u2', 't-2', 'occ-2', 'run-2', 'trace-2')`)
	pgExec(t, store, `INSERT INTO scheduled_titles (session_id, title, trace_id)
		VALUES ('s-1', '季度报告 标题', 'trace-1'), ('s-2', '其他标题', 'trace-2')`)
	pgExec(t, store, `INSERT INTO scheduled_messages
		(session_id, msg_time, agent, msg_index, role, event_type, content, trace_id)
		VALUES
		('s-1', '2026-01-01T00:00:01Z', 'user', 0, 'user', 'message', '季度报告 用户正文', 'trace-1'),
		('s-1', '2026-01-01T00:00:02Z', 'Confucius', 1, 'assistant', 'message', '季度报告 最终回复', 'trace-1'),
		('s-1', '2026-01-01T00:00:03Z', 'Confucius', 2, 'assistant', 'token', '季度报告 遗留正文', 'trace-1'),
		('s-1', '2026-01-01T00:00:04Z', 'Confucius', 3, 'tool', 'tool_result', '季度报告 工具', 'trace-1'),
		('s-1', '2026-01-01T00:00:05Z', 'Confucius', 4, 'assistant', 'reasoning', '季度报告 推理', 'trace-1'),
		('s-1', '2026-01-01T00:00:06Z', 'Confucius', 5, 'assistant', 'agent_start', '季度报告 生命周期', 'trace-1')`)
	pgExec(t, store, `INSERT INTO scheduled_messages
		(session_id, msg_time, agent, msg_index, role, event_type, content, trace_id, run_id, agent_instance_id)
		VALUES ('s-1', '2026-01-01T00:00:07Z', 'worker', 6, 'assistant', 'message', '季度报告 子代理', 'trace-1', 'run-sub', 'inst-sub')`)

	var titleCount, messageCount int
	require.NoError(t, store.db.GetContext(ctx, &titleCount, `SELECT COUNT(*) FROM scheduled_title_search_projection`))
	require.NoError(t, store.db.GetContext(ctx, &messageCount, `SELECT COUNT(*) FROM scheduled_message_search_projection`))
	assert.Equal(t, 2, titleCount)
	assert.Equal(t, 3, messageCount, "only user/root-final/token rows enter the projection")

	// Ordinary message tables never enter scheduled projections.
	pgExec(t, store, `INSERT INTO sessions (session_id, user_id, trace_id) VALUES ('os-1', 'u1', 'trace-o')`)
	pgExec(t, store, `INSERT INTO messages (session_id, agent, msg_index, role, event_type, content, trace_id)
		VALUES ('os-1', 'user', 0, 'user', 'message', '季度报告 普通会话', 'trace-o')`)
	require.NoError(t, store.db.GetContext(ctx, &messageCount, `SELECT COUNT(*) FROM scheduled_message_search_projection`))
	assert.Equal(t, 3, messageCount)

	// Title update replaces the projection title.
	pgExec(t, store, `UPDATE scheduled_titles SET title = '新标题 季度报告' WHERE session_id = 's-1'`)
	var projectedTitle string
	require.NoError(t, store.db.GetContext(ctx, &projectedTitle, `SELECT title FROM scheduled_title_search_projection WHERE session_id = 's-1'`))
	assert.Equal(t, "新标题 季度报告", projectedTitle)

	// Message content update is reflected; switching to non-searchable removes it.
	pgExec(t, store, `UPDATE scheduled_messages SET content = '更新正文 季度报告' WHERE session_id = 's-1' AND msg_index = 0`)
	var projectedContent string
	require.NoError(t, store.db.GetContext(ctx, &projectedContent, `SELECT content FROM scheduled_message_search_projection WHERE session_id = 's-1' AND message_id =
		(SELECT id FROM scheduled_messages WHERE session_id = 's-1' AND msg_index = 0)`))
	assert.Equal(t, "更新正文 季度报告", projectedContent)

	pgExec(t, store, `UPDATE scheduled_messages SET event_type = 'reasoning' WHERE session_id = 's-1' AND msg_index = 2`)
	require.NoError(t, store.db.GetContext(ctx, &messageCount, `SELECT COUNT(*) FROM scheduled_message_search_projection`))
	assert.Equal(t, 2, messageCount)

	// Deleting a message removes its projection row.
	pgExec(t, store, `DELETE FROM scheduled_messages WHERE session_id = 's-1' AND msg_index = 0`)
	require.NoError(t, store.db.GetContext(ctx, &messageCount, `SELECT COUNT(*) FROM scheduled_message_search_projection`))
	assert.Equal(t, 1, messageCount)

	// Task soft delete removes the projection; restore re-inserts it; update
	// and hard delete stay synchronized.
	pgExec(t, store, `UPDATE scheduled_tasks SET deleted_at = NOW() WHERE task_id = 't-1'`)
	var n int
	require.NoError(t, store.db.GetContext(ctx, &n, `SELECT COUNT(*) FROM scheduled_task_search_projection WHERE task_id = 't-1'`))
	assert.Zero(t, n)

	pgExec(t, store, `UPDATE scheduled_tasks SET deleted_at = NULL, update_time = NOW() WHERE task_id = 't-1'`)
	require.NoError(t, store.db.GetContext(ctx, &n, `SELECT COUNT(*) FROM scheduled_task_search_projection WHERE task_id = 't-1'`))
	assert.Equal(t, 1, n)

	pgExec(t, store, `UPDATE scheduled_tasks SET name = '更新任务名', prompt = '更新指令 季度报告' WHERE task_id = 't-1'`)
	var name, prompt string
	require.NoError(t, store.db.QueryRowxContext(ctx, `SELECT name, prompt FROM scheduled_task_search_projection WHERE task_id = 't-1'`).Scan(&name, &prompt))
	assert.Equal(t, "更新任务名", name)
	assert.Equal(t, "更新指令 季度报告", prompt)

	// Session deletion removes its title and message projections.
	pgExec(t, store, `DELETE FROM scheduled_sessions WHERE session_id = 's-1'`)
	require.NoError(t, store.db.GetContext(ctx, &titleCount, `SELECT COUNT(*) FROM scheduled_title_search_projection WHERE session_id = 's-1'`))
	require.NoError(t, store.db.GetContext(ctx, &messageCount, `SELECT COUNT(*) FROM scheduled_message_search_projection WHERE session_id = 's-1'`))
	assert.Zero(t, titleCount)
	assert.Zero(t, messageCount)

	pgExec(t, store, `DELETE FROM scheduled_tasks WHERE task_id = 't-1'`)
	require.NoError(t, store.db.GetContext(ctx, &n, `SELECT COUNT(*) FROM scheduled_task_search_projection WHERE task_id = 't-1'`))
	assert.Zero(t, n)
}
func pgBackfillSQL(t *testing.T, marker string) string {
	t.Helper()
	raw, err := os.ReadFile("../../../migrations/postgres/042_scheduled_content_search.sql")
	require.NoError(t, err)
	text := string(raw)
	start := strings.Index(text, marker)
	require.GreaterOrEqual(t, start, 0, marker)
	if text[start] == '\n' {
		start++
	}
	end := strings.Index(text[start:], ";")
	require.Greater(t, end, 0, marker)
	return text[start : start+end]
}

func runBackfillWithConcurrentMutation(t *testing.T, dsn, marker string, mutate func(context.Context, pgx.Tx)) {
	t.Helper()
	ctx := context.Background()
	cfg, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	connA, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer func() { _ = connA.Close(ctx) }()
	connB, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer func() { _ = connB.Close(ctx) }()

	tx, err := connB.Begin(ctx)
	require.NoError(t, err)
	mutate(ctx, tx)

	backfill := pgBackfillSQL(t, marker)
	errCh := make(chan error, 1)
	go func() {
		_, err := connA.Exec(ctx, backfill)
		errCh <- err
	}()
	select {
	case err := <-errCh:
		_ = tx.Rollback(ctx)
		t.Fatalf("backfill completed while a concurrent mutation still held its row lock (err=%v)", err)
	case <-time.After(250 * time.Millisecond):
	}
	require.NoError(t, tx.Commit(ctx))
	select {
	case err := <-errCh:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("backfill did not finish after concurrent mutation committed")
	}
}

func TestPostgresScheduledSearchMigration_BackfillSerializesConcurrentWrites(t *testing.T) {
	store, dsn := openPGScheduledSearchStore(t, "sched_search_backfill_race")
	ctx := context.Background()

	t.Run("message updated to excluded type", func(t *testing.T) {
		pgExec(t, store, `INSERT INTO scheduled_sessions
			(session_id, user_id, task_id, occurrence_id, run_id, trace_id)
			VALUES ('race-s-msg', 'race-user', 'race-task', 'occ-msg', 'run-msg', 'trace-msg')`)
		pgExec(t, store, `INSERT INTO scheduled_messages
			(session_id, agent, msg_index, role, event_type, content, trace_id)
			VALUES ('race-s-msg', 'user', 0, 'user', 'message', '竞态报告 正文', 'trace-msg')`)
		var msgID int64
		require.NoError(t, store.db.GetContext(ctx, &msgID, `SELECT id FROM scheduled_messages WHERE session_id = 'race-s-msg'`))
		pgExec(t, store, `DELETE FROM scheduled_message_search_projection WHERE message_id = ?`, msgID)

		runBackfillWithConcurrentMutation(t, dsn, "\nINSERT INTO scheduled_message_search_projection\n", func(ctx context.Context, tx pgx.Tx) {
			_, err := tx.Exec(ctx, `UPDATE scheduled_messages SET event_type = 'reasoning' WHERE id = $1`, msgID)
			require.NoError(t, err)
		})

		var projected int
		require.NoError(t, store.db.GetContext(ctx, &projected, `SELECT COUNT(*) FROM scheduled_message_search_projection WHERE message_id = ?`, msgID))
		assert.Zero(t, projected, "stale backfill snapshot must not reinsert excluded content")
		rows, count, _, err := store.ForSource(model.SessionSourceScheduled).SearchScheduledSessions(ctx, "race-user", model.ScheduledSessionSearchParams{
			Query: "竞态报告", Scope: model.ScheduledSessionSearchScopeContent, Limit: 20,
		})
		require.NoError(t, err)
		assert.Empty(t, rows, "excluded content must not become searchable after backfill")
		assert.Zero(t, count, "excluded stale projection content must not be counted")
	})

	t.Run("task soft deleted", func(t *testing.T) {
		pgExec(t, store, `INSERT INTO scheduled_tasks
			(task_id, user_id, name, prompt, schedule_type, timezone)
			VALUES ('race-task-del', 'race-user', '竞态任务', '竞态任务 指令', 'cron', 'UTC')`)
		pgExec(t, store, `DELETE FROM scheduled_task_search_projection WHERE task_id = 'race-task-del'`)

		runBackfillWithConcurrentMutation(t, dsn, "\nINSERT INTO scheduled_task_search_projection (", func(ctx context.Context, tx pgx.Tx) {
			_, err := tx.Exec(ctx, `UPDATE scheduled_tasks SET deleted_at = NOW() WHERE task_id = $1`, "race-task-del")
			require.NoError(t, err)
		})

		var projected int
		require.NoError(t, store.db.GetContext(ctx, &projected, `SELECT COUNT(*) FROM scheduled_task_search_projection WHERE task_id = 'race-task-del'`))
		assert.Zero(t, projected, "soft-deleted task must not be reinserted by stale backfill")
	})

	t.Run("title deleted", func(t *testing.T) {
		pgExec(t, store, `INSERT INTO scheduled_sessions
			(session_id, user_id, task_id, occurrence_id, run_id, trace_id)
			VALUES ('race-s-title', 'race-user', 'race-task', 'occ-title', 'run-title', 'trace-title')`)
		pgExec(t, store, `INSERT INTO scheduled_titles (session_id, title, trace_id)
			VALUES ('race-s-title', '竞态标题', 'trace-title')`)
		pgExec(t, store, `DELETE FROM scheduled_title_search_projection WHERE session_id = 'race-s-title'`)

		runBackfillWithConcurrentMutation(t, dsn, "\nINSERT INTO scheduled_title_search_projection (", func(ctx context.Context, tx pgx.Tx) {
			_, err := tx.Exec(ctx, `DELETE FROM scheduled_titles WHERE session_id = $1`, "race-s-title")
			require.NoError(t, err)
		})

		var projected int
		require.NoError(t, store.db.GetContext(ctx, &projected, `SELECT COUNT(*) FROM scheduled_title_search_projection WHERE session_id = 'race-s-title'`))
		assert.Zero(t, projected, "deleted title must not be reinserted by stale backfill")
	})
}

func TestPostgresScheduledSearch_StaleProjectionCannotLeakExcludedRepresentative(t *testing.T) {
	store, _ := openPGScheduledSearchStore(t, "sched_search_stale_rep")
	ctx := context.Background()
	pgExec(t, store, `INSERT INTO scheduled_sessions
		(session_id, user_id, task_id, occurrence_id, run_id, trace_id)
		VALUES ('stale-s', 'stale-user', 'stale-task', 'occ-stale', 'run-stale', 'trace-stale')`)
	pgExec(t, store, `INSERT INTO scheduled_messages
		(session_id, agent, msg_index, role, event_type, content, trace_id)
		VALUES ('stale-s', 'Confucius', 0, 'assistant', 'reasoning', '竞态报告 泄漏正文', 'trace-stale')`)
	var msgID int64
	require.NoError(t, store.db.GetContext(ctx, &msgID, `SELECT id FROM scheduled_messages WHERE session_id = 'stale-s'`))
	// Simulate a stale projection row left by an inconsistent backfill; the
	// representative join must re-check authoritative searchable eligibility.
	pgExec(t, store, `INSERT INTO scheduled_message_search_projection
		(message_id, session_id, user_id, task_id, msg_time, content)
		SELECT id, session_id, 'stale-user', 'stale-task', msg_time, content
		FROM scheduled_messages WHERE id = ?`, msgID)

	rows, count, _, err := store.ForSource(model.SessionSourceScheduled).SearchScheduledSessions(ctx, "stale-user", model.ScheduledSessionSearchParams{
		Query: "竞态报告", Scope: model.ScheduledSessionSearchScopeContent, Limit: 20,
	})
	require.NoError(t, err)
	assert.Empty(t, rows, "representative query must not return excluded content from a stale projection")
	assert.Zero(t, count, "stale excluded projection content must not be counted")
}

func TestPostgresScheduledSearch_StaleProjectionDoesNotShadowOlderValidRepresentative(t *testing.T) {
	store, _ := openPGScheduledSearchStore(t, "sched_search_stale_shadow")
	ctx := context.Background()
	pgExec(t, store, `INSERT INTO scheduled_sessions
		(session_id, user_id, task_id, occurrence_id, run_id, trace_id)
		VALUES ('shadow-s', 'shadow-user', 'shadow-task', 'occ-shadow', 'run-shadow', 'trace-shadow')`)
	pgExec(t, store, `INSERT INTO scheduled_messages
		(session_id, msg_time, agent, msg_index, role, event_type, content, trace_id)
		VALUES ('shadow-s', '2026-01-01T00:00:01Z', 'user', 0, 'user', 'message', '季度报告 合法正文', 'trace-shadow')`)
	var validID int64
	require.NoError(t, store.db.GetContext(ctx, &validID, `SELECT id FROM scheduled_messages
		WHERE session_id = 'shadow-s' AND role = 'user'`))
	pgExec(t, store, `INSERT INTO scheduled_messages
		(session_id, msg_time, agent, msg_index, role, event_type, content, trace_id)
		VALUES ('shadow-s', '2026-01-01T00:00:02Z', 'Confucius', 1, 'assistant', 'reasoning', '季度报告 推理泄漏', 'trace-shadow')`)
	var reasoningID int64
	require.NoError(t, store.db.GetContext(ctx, &reasoningID, `SELECT id FROM scheduled_messages
		WHERE session_id = 'shadow-s' AND event_type = 'reasoning'`))
	// Stale projection for the newer excluded message; the valid row's
	// projection was populated by the normal trigger. Ranking must ignore the
	// stale reasoning row before choosing the representative message.
	pgExec(t, store, `INSERT INTO scheduled_message_search_projection
		(message_id, session_id, user_id, task_id, msg_time, content)
		SELECT id, session_id, 'shadow-user', 'shadow-task', msg_time, content
		FROM scheduled_messages WHERE id = ?`, reasoningID)

	rows, count, _, err := store.ForSource(model.SessionSourceScheduled).SearchScheduledSessions(ctx, "shadow-user", model.ScheduledSessionSearchParams{
		Query: "季度报告", Scope: model.ScheduledSessionSearchScopeContent, Limit: 20,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), count)
	require.Len(t, rows, 1, "older valid representative must not be shadowed by newer excluded stale row")
	assert.Equal(t, "shadow-s", rows[0].SessionID)
	require.NotNil(t, rows[0].Match.MessageID)
	assert.Equal(t, validID, *rows[0].Match.MessageID)
	assert.Contains(t, rows[0].Match.Snippet, "合法正文")
}
