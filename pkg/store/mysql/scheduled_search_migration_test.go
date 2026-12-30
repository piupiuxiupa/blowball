package mysql

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScheduledContentSearchMigration_ExistingRowsOperatorsAndRollback(t *testing.T) {
	if testBackendIsPostgres() {
		t.Skip("MySQL ngram migration test; PostgreSQL uses migration 042 projections")
	}
	store, _, cleanup := setupScheduledStore(t)
	defer cleanup()
	ctx := context.Background()
	execSQLFile(t, store, "../../../migrations/mysql/026_scheduled_agent_tasks.sql")
	defer func() {
		_, _ = store.db.ExecContext(context.Background(), "DROP TABLE IF EXISTS scheduled_task_runs")
		_, _ = store.db.ExecContext(context.Background(), "DROP TABLE IF EXISTS scheduled_tasks")
	}()

	base := time.Unix(1_700_000_000, 0).UTC()
	sess := scheduledTestSession("existing-session", "existing-occurrence", "existing-run")
	sess.UserID = "user-a"
	_, err := store.db.ExecContext(ctx, `INSERT INTO scheduled_sessions
		(session_id, user_id, task_id, occurrence_id, run_id, trace_id, update_time, create_time)
		VALUES (?, ?, ?, ?, ?, 'trace-search', ?, ?)`,
		sess.SessionID, sess.UserID, sess.TaskID, sess.OccurrenceID, sess.RunID, base, base)
	require.NoError(t, err)
	_, err = store.db.ExecContext(ctx, `INSERT INTO scheduled_tasks
		(task_id, user_id, name, prompt, schedule_type, timezone, enabled, update_time, create_time)
		VALUES ('existing-task', 'user-a', '季度报告 任务', '生成季度报告', 'cron', 'UTC', 1, ?, ?)`, base, base)
	require.NoError(t, err)
	_, err = store.db.ExecContext(ctx, `INSERT INTO scheduled_titles
		(session_id, title, trace_id) VALUES ('existing-session', '季度报告 标题', 'trace-search')`)
	require.NoError(t, err)
	_, err = store.db.ExecContext(ctx, `INSERT INTO scheduled_messages
		(session_id, msg_time, agent, msg_index, role, event_type, content, trace_id)
		VALUES ('existing-session', ?, 'user', 0, 'user', 'message', '季度报告 正文', 'trace-search')`, base)
	require.NoError(t, err)

	execSQLFile(t, store, "../../../migrations/mysql/042_scheduled_content_search.sql")

	for _, tc := range []struct {
		table string
		index string
	}{
		{"scheduled_tasks", "idx_scheduled_tasks_name_prompt_ngram"},
		{"scheduled_titles", "idx_scheduled_titles_title_ngram"},
		{"scheduled_messages", "idx_scheduled_messages_content_ngram"},
	} {
		var count int
		require.NoError(t, store.db.GetContext(ctx, &count, `SELECT COUNT(DISTINCT index_name) FROM information_schema.statistics
			WHERE table_schema = DATABASE() AND table_name = ? AND index_name = ?`, tc.table, tc.index))
		assert.Equal(t, 1, count, "%s.%s", tc.table, tc.index)
	}

	var taskMatches int
	require.NoError(t, store.db.GetContext(ctx, &taskMatches, `SELECT COUNT(*) FROM scheduled_tasks
		WHERE MATCH(name, prompt) AGAINST (? IN NATURAL LANGUAGE MODE)`, "季度报告"))
	assert.Equal(t, 1, taskMatches, "existing task rows need no backfill")

	var titleMatches int
	require.NoError(t, store.db.GetContext(ctx, &titleMatches, `SELECT COUNT(*) FROM scheduled_titles
		WHERE MATCH(title) AGAINST (? IN NATURAL LANGUAGE MODE)`, "季度报告"))
	assert.Equal(t, 1, titleMatches)

	var messageMatches int
	require.NoError(t, store.db.GetContext(ctx, &messageMatches, `SELECT COUNT(*) FROM scheduled_messages
		WHERE MATCH(content) AGAINST (? IN NATURAL LANGUAGE MODE)`, "季度报告"))
	assert.Equal(t, 1, messageMatches)

	// Natural-language mode treats boolean/field/SQL metacharacters as literal
	// input. The query remains a bound parameter and the schema is untouched.
	for _, operatorQuery := range []string{"+季度* -报告", "(季度) \"报告\"", "'; DROP TABLE scheduled_messages; -- 季度"} {
		var n int
		require.NoError(t, store.db.GetContext(ctx, &n, `SELECT COUNT(*) FROM scheduled_messages
			WHERE MATCH(content) AGAINST (? IN NATURAL LANGUAGE MODE)`, operatorQuery), operatorQuery)
		var exists int
		require.NoError(t, store.db.GetContext(ctx, &exists, `SELECT COUNT(*) FROM information_schema.tables
			WHERE table_schema = DATABASE() AND table_name = 'scheduled_messages'`))
		assert.Equal(t, 1, exists)
	}

	for _, stmt := range []string{
		"ALTER TABLE scheduled_tasks DROP INDEX idx_scheduled_tasks_name_prompt_ngram",
		"ALTER TABLE scheduled_titles DROP INDEX idx_scheduled_titles_title_ngram",
		"ALTER TABLE scheduled_messages DROP INDEX idx_scheduled_messages_content_ngram",
	} {
		_, err = store.db.ExecContext(ctx, stmt)
		require.NoError(t, err)
	}
	var remaining int
	require.NoError(t, store.db.GetContext(ctx, &remaining, `SELECT COUNT(*) FROM information_schema.statistics
		WHERE table_schema = DATABASE() AND index_type = 'FULLTEXT'
		  AND table_name IN ('scheduled_tasks', 'scheduled_titles', 'scheduled_messages')`))
	assert.Zero(t, remaining, "rollback removes only the new FULLTEXT indexes")
}