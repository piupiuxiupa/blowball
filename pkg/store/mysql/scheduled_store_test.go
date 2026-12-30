package mysql

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/store/testsupport"
)

// scheduledSchemaFiles are the production migrations that define the task
// table group and its execution-control tables. Applying the real files in
// tests keeps fixtures and production schema from drifting apart.
var scheduledSchemaFiles = []string{
	"../../../migrations/mysql/028_scheduled_session_store.sql",
	"../../../migrations/mysql/029_scheduled_execution_control.sql",
	"../../../migrations/mysql/031_scheduled_subagent_run_timestamps.sql",
	"../../../migrations/mysql/043_scheduled_session_result_viewed.sql",
}

var scheduledTableNames = []string{
	"scheduled_attachments_deleted", "scheduled_attachments",
	"scheduled_titles_deleted", "scheduled_titles",
	"scheduled_turn_usage", "scheduled_context_compactions",
	"scheduled_subagent_runs", "scheduled_subagent_instances",
	"scheduled_tool_calls", "scheduled_messages_deleted", "scheduled_messages",
	"scheduled_sessions_deleted", "scheduled_sessions",
	"scheduled_execution_receipts", "scheduled_resource_drafts", "scheduled_resource_versions",
}

func setupScheduledStore(t *testing.T) (*Store, *SessionStore, func()) {
	t.Helper()
	dsn := testDSN()
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN not set; skipping MySQL-backed store test")
	}
	store, err := openTestStore(t, dsn)
	require.NoError(t, err)
	lockTestSchema(t, store)
	ctx := context.Background()

	if testBackendIsPostgres() {
		testsupport.ResetPostgresSchema(t, dsn)
		_, _ = store.db.ExecContext(ctx, "ALTER TABLE sessions DROP CONSTRAINT IF EXISTS fk_sessions_user")
		return store, store.ForSource(model.SessionSourceScheduled), func() { _ = store.Close() }
	}

	if _, err := store.db.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS=0"); err != nil {
		require.NoError(t, err)
	}
	for _, tbl := range scheduledTableNames {
		_, _ = store.db.ExecContext(ctx, "DROP TABLE IF EXISTS "+tbl)
	}
	_, _ = store.db.ExecContext(ctx, "DROP TABLE IF EXISTS sessions")
	_, _ = store.db.ExecContext(ctx, "DROP TABLE IF EXISTS messages")
	_, _ = store.db.ExecContext(ctx, "DROP TABLE IF EXISTS tool_calls")
	_, _ = store.db.ExecContext(ctx, "DROP TABLE IF EXISTS titles")
	_, _ = store.db.ExecContext(ctx, "DROP TABLE IF EXISTS turn_usage")
	_, _ = store.db.ExecContext(ctx, "DROP TABLE IF EXISTS attachments")
	_, _ = store.db.ExecContext(ctx, "DROP TABLE IF EXISTS attachments_deleted")
	if _, err := store.db.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS=1"); err != nil {
		require.NoError(t, err)
	}

	for _, file := range scheduledSchemaFiles {
		execSQLFile(t, store, file)
	}
	// Match the scheduled-session portion of 035 without requiring unrelated tables.
	_, err = store.db.ExecContext(ctx, `ALTER TABLE scheduled_sessions
		DROP INDEX idx_scheduled_sessions_user_update,
		DROP INDEX idx_scheduled_sessions_task_created,
		ADD INDEX idx_scheduled_sessions_user_update (user_id, update_time DESC, session_id DESC),
		ADD INDEX idx_scheduled_sessions_user_create (user_id, create_time DESC, session_id DESC),
		ADD INDEX idx_scheduled_sessions_task_created (task_id, user_id, create_time DESC, session_id DESC),
		ADD INDEX idx_scheduled_sessions_task_updated (task_id, user_id, update_time DESC, session_id DESC)`)
	require.NoError(t, err)

	// Minimal ordinary tables used only to prove scheduled writes never touch
	// them.
	for _, q := range []string{
		`CREATE TABLE sessions (
			session_id CHAR(36) NOT NULL PRIMARY KEY,
			user_id CHAR(36) NOT NULL,
			trace_id CHAR(36) NOT NULL,
			context_compacted TINYINT(1) NOT NULL DEFAULT 0,
			converted_from_scheduled_session_id CHAR(36) NULL DEFAULT NULL,
			last_model VARCHAR(128) NULL DEFAULT NULL,
			last_reasoning_effort VARCHAR(16) NULL DEFAULT NULL,
			last_output_format VARCHAR(8) NULL DEFAULT NULL,
			last_cite_sources TINYINT(1) NOT NULL DEFAULT 0,
			update_time TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
			create_time TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE messages (
			id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
			session_id CHAR(36) NOT NULL,
			msg_time TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
			agent VARCHAR(32) NOT NULL,
			msg_index INT NOT NULL,
			role VARCHAR(16) NULL,
			event_type VARCHAR(16) NOT NULL DEFAULT 'token',
			content MEDIUMTEXT NOT NULL,
			trace_id CHAR(36) NOT NULL,
			update_time TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE tool_calls (
			id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
			session_id CHAR(36) NOT NULL,
			turn_id CHAR(36) NOT NULL,
			tool_call_id VARCHAR(64) NOT NULL,
			name VARCHAR(128) NOT NULL,
			arguments MEDIUMTEXT NOT NULL,
			result MEDIUMTEXT NULL,
			status VARCHAR(16) NOT NULL DEFAULT 'pending',
			create_time TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
			update_time TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
			UNIQUE KEY uk_tool_calls_session_call (session_id, tool_call_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE titles (
			session_id CHAR(36) NOT NULL PRIMARY KEY,
			title VARCHAR(128) NOT NULL,
			trace_id CHAR(36) NOT NULL,
			is_manual TINYINT(1) NOT NULL DEFAULT 0,
			update_time TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
			create_time TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE turn_usage (
			id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
			session_id CHAR(36) NOT NULL,
			trace_id CHAR(36) NOT NULL,
			user_id CHAR(36) NOT NULL,
			usage_json MEDIUMTEXT NOT NULL,
			total_tokens INT NOT NULL,
			model VARCHAR(64) NULL,
			context_tokens INT NOT NULL DEFAULT 0,
			created_at TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE attachments (
			id CHAR(36) NOT NULL PRIMARY KEY,
			user_id CHAR(36) NOT NULL,
			session_id CHAR(36) NULL,
			filename VARCHAR(255) NOT NULL,
			mime VARCHAR(64) NOT NULL,
			size BIGINT NOT NULL,
			message_id BIGINT NULL,
			create_time TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	} {
		_, err := store.db.ExecContext(ctx, q)
		require.NoError(t, err)
	}

	cleanup := func() {
		_, _ = store.db.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS=0")
		for _, tbl := range scheduledTableNames {
			_, _ = store.db.ExecContext(ctx, "DROP TABLE IF EXISTS "+tbl)
		}
		for _, tbl := range []string{"sessions", "messages", "tool_calls", "titles", "turn_usage", "attachments"} {
			_, _ = store.db.ExecContext(ctx, "DROP TABLE IF EXISTS "+tbl)
		}
		_, _ = store.db.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS=1")
		_ = store.Close()
	}
	return store, store.ForSource(model.SessionSourceScheduled), cleanup
}

// execSQLFile applies a migration file statement by statement, skipping
// comment lines (which may themselves contain semicolons) and accumulating
// lines until one ends with a semicolon. The migration files contain no
// semicolons inside string literals, so this is sufficient.
func execSQLFile(t *testing.T, store *Store, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var stmt strings.Builder
	for line := range strings.SplitSeq(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		stmt.WriteString(line)
		stmt.WriteString("\n")
		if strings.HasSuffix(trimmed, ";") {
			if _, err := store.db.ExecContext(context.Background(), stmt.String()); err != nil {
				t.Fatalf("apply %s: %v\nstatement: %s", path, err, stmt.String())
			}
			stmt.Reset()
		}
	}
	if strings.TrimSpace(stmt.String()) != "" {
		t.Fatalf("apply %s: trailing statement without semicolon: %s", path, stmt.String())
	}
}

func scheduledTestSession(sessionID, occurrenceID, runID string) model.Session {
	return model.Session{
		SessionID:    sessionID,
		UserID:       "user-1",
		TaskID:       "task-1",
		OccurrenceID: occurrenceID,
		RunID:        runID,
		TraceID:      "trace-1",
	}
}

func TestScheduledSessionCreateIsIdempotent(t *testing.T) {
	store, scheduled, cleanup := setupScheduledStore(t)
	defer cleanup()
	ctx := context.Background()

	sess := scheduledTestSession("ss-1", "occ-1", "run-1")
	first, err := scheduled.CreateScheduledSession(ctx, sess)
	require.NoError(t, err)
	second, err := scheduled.CreateScheduledSession(ctx, sess)
	require.NoError(t, err)
	assert.Equal(t, first.SessionID, second.SessionID)
	assert.Equal(t, model.SessionSourceScheduled, second.Source)

	var count int
	require.NoError(t, store.db.GetContext(ctx, &count, "SELECT COUNT(*) FROM scheduled_sessions"))
	assert.Equal(t, 1, count)

	// Same session identity but a different occurrence identity is a hard
	// conflict, never a second session or a silent rewrite.
	conflict := sess
	conflict.OccurrenceID = "occ-2"
	_, err = scheduled.CreateScheduledSession(ctx, conflict)
	assert.ErrorIs(t, err, ErrScheduledSessionConflict)
}

func TestListScheduledSessions_TimeTaskPaginationAndCount(t *testing.T) {
	store, scheduled, cleanup := setupScheduledStore(t)
	defer cleanup()
	ctx := context.Background()

	fixtures := []struct {
		sessionID string
		userID    string
		taskID    string
		created   int64
		updated   int64
	}{
		{sessionID: "ss-a", userID: "user-1", taskID: "task-1", created: 100, updated: 500},
		{sessionID: "ss-b", userID: "user-1", taskID: "task-1", created: 400, updated: 400},
		{sessionID: "ss-c", userID: "user-1", taskID: "task-1", created: 300, updated: 300},
		{sessionID: "ss-d", userID: "user-1", taskID: "task-2", created: 200, updated: 300},
		{sessionID: "ss-e", userID: "user-1", taskID: "task-1", created: 450, updated: 100},
		{sessionID: "ss-other", userID: "user-2", taskID: "task-1", created: 475, updated: 550},
	}
	for _, fixture := range fixtures {
		sess := scheduledTestSession(fixture.sessionID, "occ-"+fixture.sessionID, "run-"+fixture.sessionID)
		sess.UserID, sess.TaskID = fixture.userID, fixture.taskID
		_, err := scheduled.CreateScheduledSession(ctx, sess)
		require.NoError(t, err)
		_, err = store.db.ExecContext(ctx, `UPDATE scheduled_sessions SET create_time = ?, update_time = ? WHERE session_id = ?`,
			time.Unix(fixture.created, 0).UTC(), time.Unix(fixture.updated, 0).UTC(), fixture.sessionID)
		require.NoError(t, err)
	}
	_, err := store.db.ExecContext(ctx, `INSERT INTO scheduled_titles (session_id, title, trace_id) VALUES ('ss-b', 'Bravo', 'trace-list')`)
	require.NoError(t, err)
	_, err = store.db.ExecContext(ctx, `INSERT INTO sessions (session_id, user_id, trace_id, create_time, update_time)
		VALUES ('ordinary-decoy', 'user-1', 'trace-list', '1970-01-01 00:06:40', '1970-01-01 00:09:10')`)
	require.NoError(t, err)

	list := func(taskID string, filter model.HistoryListFilter) ([]SessionWithTitle, int64) {
		t.Helper()
		rows, count, err := scheduled.ListScheduledSessions(ctx, "user-1", taskID, filter)
		require.NoError(t, err)
		return rows, count
	}
	ids := func(rows []SessionWithTitle) []string {
		out := make([]string, 0, len(rows))
		for _, row := range rows {
			out = append(out, row.SessionID)
		}
		return out
	}

	rows, count := list("", model.HistoryListFilter{Limit: 4})
	assert.Equal(t, []string{"ss-a", "ss-b", "ss-d", "ss-c"}, ids(rows))
	assert.Equal(t, int64(5), count)
	assert.Equal(t, "Bravo", rows[1].Title)

	rows, count = list("task-1", model.HistoryListFilter{Limit: 2})
	assert.Equal(t, []string{"ss-a", "ss-b"}, ids(rows))
	assert.Equal(t, int64(4), count)

	start, end := new(time.Unix(200, 0).UTC()), new(time.Unix(450, 0).UTC())
	rows, count = list("task-1", model.HistoryListFilter{TimeField: "create_time", StartTime: start, EndTime: end, Limit: 1})
	assert.Equal(t, []string{"ss-b"}, ids(rows))
	assert.Equal(t, int64(2), count, "task, owner and half-open time conditions all apply to count")

	rows, count = list("task-1", model.HistoryListFilter{TimeField: "create_time", StartTime: start, EndTime: end, Limit: 1, Offset: 2})
	assert.Empty(t, rows)
	assert.Equal(t, int64(2), count)

	rows, count = list("task-1", model.HistoryListFilter{TimeField: "create_time", StartTime: new(time.Unix(300, 0).UTC()), Limit: 20})
	assert.Equal(t, []string{"ss-e", "ss-b", "ss-c"}, ids(rows))
	assert.Equal(t, int64(3), count)

	rows, count = list("", model.HistoryListFilter{TimeField: "create_time", EndTime: new(time.Unix(300, 0).UTC()), Limit: 20})
	assert.Equal(t, []string{"ss-d", "ss-a"}, ids(rows))
	assert.Equal(t, int64(2), count, "ordinary sessions never contribute to scheduled count")
}

func TestSessionSourceViewsDoNotFallBack(t *testing.T) {
	store, scheduled, cleanup := setupScheduledStore(t)
	defer cleanup()
	ctx := context.Background()

	_, err := scheduled.CreateScheduledSession(ctx, scheduledTestSession("ss-2", "occ-2", "run-2"))
	require.NoError(t, err)

	interactive := store.ForSource(model.SessionSourceInteractive)
	got, err := interactive.GetSessionByID(ctx, "ss-2")
	require.NoError(t, err)
	assert.Nil(t, got, "interactive view must not see a scheduled session")

	// The converse: an ordinary session is invisible to the scheduled view.
	_, err = store.db.ExecContext(ctx, "INSERT INTO sessions (session_id, user_id, trace_id) VALUES ('os-1','user-1','t')")
	require.NoError(t, err)
	got, err = scheduled.GetScheduledSessionByID(ctx, "os-1")
	require.NoError(t, err)
	assert.Nil(t, got, "scheduled view must not see an ordinary session")
}

func TestInteractiveCreateRejectsScheduledIdentity(t *testing.T) {
	store, _, cleanup := setupScheduledStore(t)
	defer cleanup()
	ctx := context.Background()

	interactive := store.ForSource(model.SessionSourceInteractive)
	err := interactive.CreateSession(ctx, scheduledTestSession("ss-3", "occ-3", "run-3"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot carry task identity")
}

func TestScheduledWritesStayInScheduledTables(t *testing.T) {
	store, scheduled, cleanup := setupScheduledStore(t)
	defer cleanup()
	ctx := context.Background()

	sess := scheduledTestSession("ss-4", "occ-4", "run-4")
	_, err := scheduled.CreateScheduledSession(ctx, sess)
	require.NoError(t, err)

	msgs := []model.Message{
		{SessionID: sess.SessionID, MsgTime: time.Unix(1_700_000_000, 0).UTC(), Agent: model.AgentUser, MsgIndex: 0, Role: model.RoleUser, EventType: model.EventTypeMessage, Content: "hi", TraceID: "trace-1", ClientMsgID: "trace-1:0"},
		{SessionID: sess.SessionID, MsgTime: time.Unix(1_700_000_001, 0).UTC(), Agent: model.AgentConfucius, MsgIndex: 1, Role: model.RoleAssistant, EventType: model.EventTypeMessage, Content: "hello", TraceID: "trace-1", ClientMsgID: "trace-1:1"},
	}
	calls := []model.ToolCall{
		{SessionID: sess.SessionID, TurnID: "trace-1", ToolCallID: "call-1", Name: "xizhi_read_file", Arguments: "{}", Result: "ok", Status: "completed"},
		{SessionID: sess.SessionID, TurnID: "trace-1", ToolCallID: "call-2", Name: "xizhi_list_files", Arguments: "{}", Result: "ok", Status: "completed"},
		{SessionID: sess.SessionID, TurnID: "trace-1", ToolCallID: "call-3", Name: "xizhi_grep", Arguments: "{}", Result: "ok", Status: "completed"},
	}
	require.NoError(t, scheduled.AppendFinalBatch(ctx, msgs, calls))
	require.NoError(t, scheduled.UpsertTitle(ctx, model.Title{SessionID: sess.SessionID, Title: "t", TraceID: "trace-1"}))
	require.NoError(t, scheduled.SaveTurnUsage(ctx, model.TurnUsage{SessionID: sess.SessionID, TraceID: "trace-1", UserID: "user-1", UsageJSON: "{}", TotalTokens: 3, ContextTokens: 2}))
	require.NoError(t, scheduled.InsertCompaction(ctx, model.ContextCompaction{
		SessionID: sess.SessionID, UserID: "user-1", TraceID: "trace-1", TriggerKind: "mid_turn",
		TriggerTokens: 10, Content: "summary", BoundaryMsgTime: time.Unix(1_700_000_001, 0).UTC(),
		BoundaryMsgIndex: 1, BoundaryMsgID: 2, ShadowedTokens: 5, SummaryModel: "m",
	}))
	instance := model.SubAgentInstance{SessionID: sess.SessionID, AgentInstanceID: "w-1", Depth: 1, Name: "w", SystemPrompt: "s"}
	require.NoError(t, scheduled.AppendSubAgentRun(ctx, instance, model.SubAgentRun{
		SessionID: sess.SessionID, AgentInstanceID: "w-1", RunID: "run-child", RunNo: 1,
		Depth: 1, Name: "w", Status: "completed", SnapshotKind: "delta", ResumeEligible: true,
		MessagesJSON: []byte(`[]`), StartedAt: time.Now().UTC(), FinishedAt: time.Now().UTC(),
	}))
	attachmentSession := sess.SessionID
	require.NoError(t, scheduled.InsertAttachment(ctx, model.Attachment{
		ID: "att-1", UserID: "user-1", SessionID: &attachmentSession,
		Filename: "a.png", MIME: "image/png", Size: 1,
	}))

	var scheduledMsgs, ordinaryMsgs, ordinaryCalls, ordinaryTitles, ordinaryUsage, ordinaryAttachments int
	require.NoError(t, store.db.GetContext(ctx, &scheduledMsgs, "SELECT COUNT(*) FROM scheduled_messages"))
	require.NoError(t, store.db.GetContext(ctx, &ordinaryMsgs, "SELECT COUNT(*) FROM messages"))
	require.NoError(t, store.db.GetContext(ctx, &ordinaryCalls, "SELECT COUNT(*) FROM tool_calls"))
	require.NoError(t, store.db.GetContext(ctx, &ordinaryTitles, "SELECT COUNT(*) FROM titles"))
	require.NoError(t, store.db.GetContext(ctx, &ordinaryUsage, "SELECT COUNT(*) FROM turn_usage"))
	require.NoError(t, store.db.GetContext(ctx, &ordinaryAttachments, "SELECT COUNT(*) FROM attachments"))
	assert.Equal(t, 2, scheduledMsgs)
	assert.Zero(t, ordinaryMsgs)
	assert.Zero(t, ordinaryCalls)
	assert.Zero(t, ordinaryTitles)
	assert.Zero(t, ordinaryUsage)
	assert.Zero(t, ordinaryAttachments)

	// Reading back through the scheduled view returns the rows.
	recovered, err := scheduled.ListMessages(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.Len(t, recovered, 2)
	gotCalls, err := scheduled.ListToolCalls(ctx, sess.SessionID)
	require.NoError(t, err)
	require.Len(t, gotCalls, 3)
	assert.Equal(t, []string{"call-1", "call-2", "call-3"}, []string{gotCalls[0].ToolCallID, gotCalls[1].ToolCallID, gotCalls[2].ToolCallID},
		"tool interactions keep response order")

	// No chunk/event rows are produced by the final-batch path: the scheduled
	// message table holds only finals and structural rows.
	var chunkRows int
	require.NoError(t, store.db.GetContext(ctx, &chunkRows,
		"SELECT COUNT(*) FROM scheduled_messages WHERE event_type IN ('token','reasoning','tool_result','agent_start','agent_end')"))
	assert.Zero(t, chunkRows, "new persistence writes finals, never the retired chunk stream")
}

func TestScheduledDeleteArchivesAndCascades(t *testing.T) {
	store, scheduled, cleanup := setupScheduledStore(t)
	defer cleanup()
	ctx := context.Background()

	sess := scheduledTestSession("ss-5", "occ-5", "run-5")
	_, err := scheduled.CreateScheduledSession(ctx, sess)
	require.NoError(t, err)
	require.NoError(t, scheduled.AppendFinalBatch(ctx, []model.Message{{
		SessionID: sess.SessionID, MsgTime: time.Now().UTC(), Agent: model.AgentUser, MsgIndex: 0,
		Role: model.RoleUser, EventType: model.EventTypeMessage, Content: "hi", TraceID: "trace-1",
	}}, nil))

	require.NoError(t, scheduled.DeleteSession(ctx, sess.SessionID))

	var archived, live int
	require.NoError(t, store.db.GetContext(ctx, &archived, "SELECT COUNT(*) FROM scheduled_messages_deleted"))
	require.NoError(t, store.db.GetContext(ctx, &live, "SELECT COUNT(*) FROM scheduled_messages"))
	assert.Equal(t, 1, archived)
	assert.Zero(t, live, "cascading delete clears the live child rows")
	var sessionArchived int
	require.NoError(t, store.db.GetContext(ctx, &sessionArchived, "SELECT COUNT(*) FROM scheduled_sessions_deleted WHERE task_id='task-1'"))
	assert.Equal(t, 1, sessionArchived)
}

func TestListScheduledSessionsOwnerScoped(t *testing.T) {
	store, scheduled, cleanup := setupScheduledStore(t)
	defer cleanup()
	ctx := context.Background()

	_, err := scheduled.CreateScheduledSession(ctx, scheduledTestSession("ss-6", "occ-6", "run-6"))
	require.NoError(t, err)
	other := scheduledTestSession("ss-7", "occ-7", "run-7")
	other.UserID = "user-2"
	other.TaskID = "task-2"
	_, err = scheduled.CreateScheduledSession(ctx, other)
	require.NoError(t, err)

	rows, _, err := scheduled.ListScheduledSessions(ctx, "user-1", "", model.HistoryListFilter{Limit: 20})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "ss-6", rows[0].SessionID)
	assert.Equal(t, "task-1", rows[0].TaskID)

	filtered, _, err := scheduled.ListScheduledSessions(ctx, "user-2", "task-1", model.HistoryListFilter{Limit: 20})
	require.NoError(t, err)
	assert.Empty(t, filtered)
	_ = store
}

func TestScheduledSubAgentRunTimestampsMigration_UpgradesExistingRows(t *testing.T) {
	if testBackendIsPostgres() {
		t.Skip("MySQL migration file test; PostgreSQL migration track is applied by testsupport")
	}
	store, scheduled, cleanup := setupScheduledStore(t)
	defer cleanup()
	ctx := t.Context()

	// Recreate the run table from the original deployed schema, even after the
	// shared fresh fixture starts applying migration 031.
	_, err := store.db.ExecContext(ctx, "DROP TABLE scheduled_subagent_runs")
	require.NoError(t, err)
	execSQLFile(t, store, "../../../migrations/mysql/028_scheduled_session_store.sql")
	session := scheduledTestSession("ss-subagent-upgrade", "occ-subagent-upgrade", "root-run-upgrade")
	_, err = scheduled.CreateScheduledSession(ctx, session)
	require.NoError(t, err)
	instance := testSubAgentInstance(session.SessionID, "w-before-upgrade")
	run := testSubAgentRun(instance, "child-before-upgrade", "", 1)
	run.StartedAt = time.Date(2024, time.January, 2, 3, 4, 5, 123_000_000, time.UTC)
	run.FinishedAt = run.StartedAt.Add(7*time.Second + 456*time.Millisecond)
	require.NoError(t, scheduled.AppendSubAgentRun(ctx, instance, run))

	_, err = scheduled.ListSubAgentRuns(ctx, session.SessionID, instance.AgentInstanceID)
	require.ErrorContains(t, err, "Unknown column 'create_time'")
	execSQLFile(t, store, "../../../migrations/mysql/031_scheduled_subagent_run_timestamps.sql")
	got, ok, err := scheduled.GetSubAgentRun(ctx, session.SessionID, instance.AgentInstanceID, run.RunID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, run.StartedAt.Equal(got.CreateTime), "backfill preserves the original start time")
	assert.True(t, run.FinishedAt.Equal(got.UpdateTime), "backfill preserves the original finish time")
	assert.True(t, run.StartedAt.Equal(got.StartedAt))
	assert.True(t, run.FinishedAt.Equal(got.FinishedAt))
	assert.Equal(t, run.Status, got.Status)
	assert.JSONEq(t, string(run.MessagesJSON), string(got.MessagesJSON))

	var columns int
	require.NoError(t, store.db.GetContext(ctx, &columns, `
		SELECT COUNT(*) FROM information_schema.columns
		WHERE table_schema = DATABASE() AND table_name = 'scheduled_subagent_runs'
		  AND column_name IN ('create_time', 'update_time')
		  AND column_type = 'timestamp(3)' AND is_nullable = 'NO'
		  AND LOWER(column_default) = 'current_timestamp(3)'
	`))
	assert.Equal(t, 2, columns, "both columns match ordinary run precision, nullability and defaults")

	_, err = store.db.ExecContext(ctx, `
		UPDATE scheduled_subagent_runs SET status = ? WHERE session_id = ? AND run_id = ?
	`, model.SubAgentStatusError, session.SessionID, run.RunID)
	require.NoError(t, err)
	updated, ok, err := scheduled.GetSubAgentRun(ctx, session.SessionID, instance.AgentInstanceID, run.RunID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, run.StartedAt.Equal(updated.CreateTime), "ordinary updates preserve create_time")
	assert.True(t, updated.UpdateTime.After(got.UpdateTime), "update_time advances automatically")
	assert.True(t, run.StartedAt.Equal(updated.StartedAt))
	assert.True(t, run.FinishedAt.Equal(updated.FinishedAt))
}
