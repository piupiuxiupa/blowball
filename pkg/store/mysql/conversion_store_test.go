package mysql

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/store/testsupport"
)

const (
	conversionUserID      = "10000000-0000-7000-8000-000000000001"
	conversionOtherUserID = "10000000-0000-7000-8000-000000000002"
	conversionSourceID    = "20000000-0000-7000-8000-000000000001"
	conversionTargetID    = "30000000-0000-7000-8000-000000000001"
	conversionTraceID     = "40000000-0000-7000-8000-000000000001"
)

var conversionSchemaFiles = []string{
	"../../../migrations/mysql/001_users.sql",
	"../../../migrations/mysql/002_sessions.sql",
	"../../../migrations/mysql/003_titles.sql",
	"../../../migrations/mysql/004_messages.sql",
	"../../../migrations/mysql/005_messages_event_type.sql",
	"../../../migrations/mysql/006_messages_reasoning.sql",
	"../../../migrations/mysql/008_deletion_archive.sql",
	"../../../migrations/mysql/009_titles_manual.sql",
	"../../../migrations/mysql/010_turn_usage.sql",
	"../../../migrations/mysql/012_client_msg_id.sql",
	"../../../migrations/mysql/013_context_compaction.sql",
	"../../../migrations/mysql/014_subagent_run_id.sql",
	"../../../migrations/mysql/015_turn_usage_model.sql",
	"../../../migrations/mysql/016_dynamic_subagents.sql",
	"../../../migrations/mysql/017_subagent_per_run_deltas.sql",
	"../../../migrations/mysql/020_tool_calls.sql",
	"../../../migrations/mysql/021_image_attachments.sql",
	"../../../migrations/mysql/022_staged_attachments.sql",
	"../../../migrations/mysql/023_context_compaction_budget.sql",
	"../../../migrations/mysql/024_context_compaction_anchor.sql",
	"../../../migrations/mysql/025_context_compaction_tool_activity.sql",
	"../../../migrations/mysql/028_scheduled_session_store.sql",
	"../../../migrations/mysql/031_scheduled_subagent_run_timestamps.sql",
	conversionMigration,
	"../../../migrations/mysql/034_conversion_attachment_archive.sql",
	"../../../migrations/mysql/038_session_turn_selection.sql",
	citeSourcesMigration,
	"../../../migrations/mysql/043_scheduled_session_result_viewed.sql",
}

var conversionTableNames = []string{
	"users", "users_deleted",
	"sessions", "sessions_deleted", "titles", "titles_deleted",
	"messages", "messages_deleted", "tool_calls", "turn_usage",
	"context_compactions", "subagent_instances", "subagent_runs",
	"attachments", "attachments_deleted",
}

func setupConversionStore(t *testing.T) *Store {
	t.Helper()
	dsn := testDSN()
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN not set; skipping MySQL-backed conversion test")
	}
	store, err := openTestStore(t, dsn)
	require.NoError(t, err)
	lockTestSchema(t, store)
	ctx := context.Background()
	if testBackendIsPostgres() {
		testsupport.ResetPostgresSchema(t, dsn)
		_, _ = store.db.ExecContext(ctx, "ALTER TABLE sessions DROP CONSTRAINT IF EXISTS fk_sessions_user")
		t.Cleanup(func() { _ = store.Close() })
		return store
	}
	drop := func() {
		_, _ = store.db.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS=0")
		for _, table := range conversionTableNames {
			_, _ = store.db.ExecContext(ctx, "DROP TABLE IF EXISTS "+table)
		}
		for _, table := range scheduledTableNames {
			_, _ = store.db.ExecContext(ctx, "DROP TABLE IF EXISTS "+table)
		}
		_, _ = store.db.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS=1")
	}
	drop()
	for _, file := range conversionSchemaFiles {
		execSQLFile(t, store, file)
	}
	t.Cleanup(func() {
		drop()
		_ = store.Close()
	})
	return store
}

type conversionHistory struct {
	messageIDs    []int64
	attachmentIDs []string
}

func seedConversionHistory(t *testing.T, store *Store) conversionHistory {
	t.Helper()
	ctx := context.Background()
	for _, userID := range []string{conversionUserID, conversionOtherUserID} {
		_, err := store.db.ExecContext(ctx, "INSERT INTO users (user_id, username, password) VALUES (?, ?, 'not-used')", userID, "user-"+userID)
		require.NoError(t, err)
	}
	_, err := store.db.ExecContext(ctx, "INSERT INTO sessions (session_id, user_id, trace_id) VALUES ('existing-interactive', ?, 'existing-trace')", conversionUserID)
	require.NoError(t, err)
	_, err = store.db.ExecContext(ctx, `INSERT INTO messages
		(id, session_id, msg_time, agent, msg_index, role, event_type, content, trace_id)
		VALUES (1, 'existing-interactive', '2026-01-01 00:00:00.000', 'user', 0, 'user', 'message', 'keep-existing', 'existing-trace')`)
	require.NoError(t, err)
	if testBackendIsPostgres() {
		_, err = store.db.ExecContext(ctx, `SELECT setval(pg_get_serial_sequence('messages', 'id'), (SELECT COALESCE(MAX(id), 0) FROM messages), true)`)
		require.NoError(t, err)
	}
	_, err = store.db.ExecContext(ctx, `INSERT INTO scheduled_sessions
		(session_id, user_id, task_id, occurrence_id, run_id, trace_id, context_compacted)
		VALUES (?, ?, 'task-1', 'occurrence-1', 'scheduled-run-1', 'scheduled-trace-1', TRUE)`, conversionSourceID, conversionUserID)
	require.NoError(t, err)

	base := time.Date(2026, 2, 3, 4, 5, 6, 123000000, time.UTC)
	attachmentID := "60000000-0000-7000-8000-000000000001"
	messages := []model.Message{
		{SessionID: conversionSourceID, MsgTime: base, Agent: model.AgentUser, MsgIndex: 0, Role: model.RoleUser, EventType: model.EventTypeMessage, Content: "question", TraceID: "50000000-0000-7000-8000-000000000001", ClientMsgID: "50000000-0000-7000-8000-000000000001:0", Attachments: []model.MessageAttachmentRef{{ID: attachmentID, Filename: "image.png", MIME: "image/png"}}},
		{SessionID: conversionSourceID, MsgTime: base.Add(time.Second), Agent: model.AgentConfucius, MsgIndex: 1, ToolCallID: "call-1", Role: model.RoleAssistant, EventType: model.EventTypeToolCall, Content: "", TraceID: "50000000-0000-7000-8000-000000000001", ClientMsgID: "50000000-0000-7000-8000-000000000001:1"},
		{SessionID: conversionSourceID, MsgTime: base.Add(time.Second), Agent: model.AgentConfucius, MsgIndex: 1, ToolCallID: "call-2", Role: model.RoleAssistant, EventType: model.EventTypeToolCall, Content: "", TraceID: "50000000-0000-7000-8000-000000000001", ClientMsgID: "50000000-0000-7000-8000-000000000001:2"},
		{SessionID: conversionSourceID, MsgTime: base.Add(2 * time.Second), Agent: model.AgentConfucius, MsgIndex: 2, Role: model.RoleAssistant, EventType: model.EventTypeMessage, Content: "answer [file](blowball://workspace/report.md)", ReasoningContent: "reasoning", TraceID: "50000000-0000-7000-8000-000000000001", ClientMsgID: "50000000-0000-7000-8000-000000000001:3"},
		{SessionID: conversionSourceID, MsgTime: base.Add(2 * time.Second), Agent: "nested-agent", MsgIndex: 2, Role: model.RoleAssistant, EventType: model.EventTypeAgentEnd, Status: model.MessageStatusInterrupted, Content: "nested", TraceID: "50000000-0000-7000-8000-000000000001", ClientMsgID: "50000000-0000-7000-8000-000000000001:4", RunID: "sub-run-1", AgentInstanceID: "parent-instance-1"},
		{SessionID: conversionSourceID, MsgTime: base.Add(3 * time.Second), Agent: model.AgentUser, MsgIndex: 0, Role: model.RoleUser, EventType: model.EventTypeMessage, Content: "follow-up", TraceID: "50000000-0000-7000-8000-000000000002", ClientMsgID: "50000000-0000-7000-8000-000000000002:0"},
	}
	scheduled := store.ForSource(model.SessionSourceScheduled)
	history := conversionHistory{attachmentIDs: []string{attachmentID, "60000000-0000-7000-8000-000000000002"}}
	history.messageIDs, err = scheduled.AppendMessages(ctx, messages)
	require.NoError(t, err)
	require.Equal(t, int64(1), history.messageIDs[0], "fixture must collide with the existing ordinary message id")

	for _, call := range []model.ToolCall{
		{SessionID: conversionSourceID, TurnID: "50000000-0000-7000-8000-000000000001", ToolCallID: "call-1", Name: "read", Arguments: `{"path":"a"}`, Result: `{"status":0,"result":"a"}`, Status: model.ToolCallStatusCompleted, CreateTime: base.Add(time.Second), UpdateTime: base.Add(2 * time.Second)},
		{SessionID: conversionSourceID, TurnID: "50000000-0000-7000-8000-000000000001", ToolCallID: "call-2", Name: "read", Arguments: `{"path":"b"}`, Result: `{"status":1,"error":"failed"}`, Status: model.ToolCallStatusCompleted, CreateTime: base.Add(time.Second), UpdateTime: base.Add(2 * time.Second)},
	} {
		_, err = store.db.ExecContext(ctx, `INSERT INTO scheduled_tool_calls
			(session_id, turn_id, tool_call_id, name, arguments, result, status, create_time, update_time)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, call.SessionID, call.TurnID, call.ToolCallID, call.Name, call.Arguments, call.Result, call.Status, call.CreateTime, call.UpdateTime)
		require.NoError(t, err)
	}
	_, err = store.db.ExecContext(ctx, `INSERT INTO scheduled_titles (session_id, title, trace_id, is_manual, create_time, update_time)
		VALUES (?, 'Converted title', 'title-trace', TRUE, ?, ?)`, conversionSourceID, base, base)
	require.NoError(t, err)
	for i, modelName := range []string{"model-a", "model-b"} {
		_, err = store.db.ExecContext(ctx, `INSERT INTO scheduled_turn_usage
			(session_id, trace_id, user_id, usage_json, total_tokens, model, context_tokens, created_at)
			VALUES (?, ?, ?, '{"total":{"total_tokens":10}}', 10, ?, 20, ?)`, conversionSourceID, messages[0].TraceID, conversionUserID, modelName, base.Add(time.Duration(i)*time.Second))
		require.NoError(t, err)
	}
	insertConversionCompaction(t, store, history.messageIDs[1], 1, messages[1].MsgTime, "first summary")
	insertConversionCompaction(t, store, history.messageIDs[4], 2, messages[4].MsgTime, "latest summary")

	for _, instance := range []model.SubAgentInstance{
		{SessionID: conversionSourceID, AgentInstanceID: "parent-instance-1", Depth: 1, Name: "parent", SystemPrompt: "parent prompt", ToolsJSON: []byte(`["read"]`), LatestRunID: "sub-run-2", CreateTime: base, UpdateTime: base},
		{SessionID: conversionSourceID, AgentInstanceID: "child-instance-1", ParentInstanceID: "parent-instance-1", Depth: 2, Name: "child", SystemPrompt: "child prompt", ToolsJSON: []byte(`[]`), LatestRunID: "sub-run-3", CreateTime: base, UpdateTime: base},
	} {
		_, err = store.db.ExecContext(ctx, `INSERT INTO scheduled_subagent_instances
			(session_id, agent_instance_id, parent_instance_id, depth, name, system_prompt, tools_json, latest_run_id, create_time, update_time)
			VALUES (?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?)`, instance.SessionID, instance.AgentInstanceID, instance.ParentInstanceID, instance.Depth, instance.Name, instance.SystemPrompt, instance.ToolsJSON, instance.LatestRunID, instance.CreateTime, instance.UpdateTime)
		require.NoError(t, err)
	}
	for _, run := range []model.SubAgentRun{
		{SessionID: conversionSourceID, AgentInstanceID: "parent-instance-1", RunID: "sub-run-1", RunNo: 1, Depth: 1, Name: "parent", Status: model.SubAgentStatusCompleted, SnapshotKind: model.SubAgentSnapshotDelta, ResumeEligible: true, MessageCount: 1, ContextMessageCount: 1, ContextBytes: 20, MessagesJSON: []byte(`[{"role":"assistant","content":"one"}]`), StartedAt: base, FinishedAt: base, CreateTime: base, UpdateTime: base},
		{SessionID: conversionSourceID, AgentInstanceID: "parent-instance-1", RunID: "sub-run-2", PreviousRunID: "sub-run-1", RunNo: 2, Depth: 1, Name: "parent", Status: model.SubAgentStatusCompleted, SnapshotKind: model.SubAgentSnapshotDelta, ResumeEligible: true, BaseMessageCount: 1, MessageCount: 1, ContextMessageCount: 2, ContextBytes: 40, MessagesJSON: []byte(`[{"role":"assistant","content":"two"}]`), StartedAt: base, FinishedAt: base, CreateTime: base, UpdateTime: base},
		{SessionID: conversionSourceID, AgentInstanceID: "child-instance-1", RunID: "sub-run-3", RunNo: 1, ParentInstanceID: "parent-instance-1", Depth: 2, Name: "child", Status: model.SubAgentStatusCapped, SnapshotKind: model.SubAgentSnapshotDelta, MessageCount: 1, ContextMessageCount: 1, ContextBytes: 20, MessagesJSON: []byte(`[{"role":"assistant","content":"child"}]`), StartedAt: base, FinishedAt: base, CreateTime: base, UpdateTime: base},
	} {
		_, err = store.db.ExecContext(ctx, `INSERT INTO scheduled_subagent_runs
			(session_id, agent_instance_id, run_id, previous_run_id, run_no, parent_instance_id, depth, name, status, snapshot_kind, resume_eligible, base_message_count, message_count, context_message_count, context_bytes, messages_json, started_at, finished_at, create_time, update_time)
			VALUES (?, ?, ?, NULLIF(?, ''), ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, run.SessionID, run.AgentInstanceID, run.RunID, run.PreviousRunID, run.RunNo, run.ParentInstanceID, run.Depth, run.Name, run.Status, run.SnapshotKind, run.ResumeEligible, run.BaseMessageCount, run.MessageCount, run.ContextMessageCount, run.ContextBytes, run.MessagesJSON, run.StartedAt, run.FinishedAt, run.CreateTime, run.UpdateTime)
		require.NoError(t, err)
	}
	for i, attachmentID := range history.attachmentIDs {
		var messageID any
		if i == 0 {
			messageID = history.messageIDs[0]
		}
		_, err = store.db.ExecContext(ctx, `INSERT INTO scheduled_attachments
			(id, user_id, session_id, filename, mime, size, message_id, create_time) VALUES (?, ?, ?, ?, 'image/png', 123, ?, ?)`, attachmentID, conversionUserID, conversionSourceID, "image.png", messageID, base)
		require.NoError(t, err)
	}
	return history
}

func insertConversionCompaction(t *testing.T, store *Store, boundaryID int64, boundaryIndex int, boundaryTime time.Time, summary string) {
	t.Helper()
	_, err := store.db.ExecContext(context.Background(), `INSERT INTO scheduled_context_compactions
		(session_id, user_id, trace_id, trigger_kind, trigger_tokens, content, boundary_msg_time, boundary_msg_index, boundary_msg_id,
		 anchor_json, anchor_truncated, shadowed_tokens, summary_model, summary_prompt_tokens, summary_completion_tokens,
		 retained_results_json, measurement_basis, pre_compaction_tokens, input_budget_tokens, post_compaction_tokens,
		 retained_tail_messages, summary_strategy, tool_summary_count, tool_activity_count, tool_activity_json)
		VALUES (?, ?, 'compaction-trace', 'mid_turn', 100, ?, ?, ?, ?, '{"role":"user","content":"anchor"}', TRUE, 80,
		 'model-a', 5, 6, '{"call-1":"result summary"}', 'estimated', 90, 1000, 50, 2, 'deterministic', 1, 1, '{"read":1}')`,
		conversionSourceID, conversionUserID, summary, boundaryTime, boundaryIndex, boundaryID)
	require.NoError(t, err)
}

func TestConvertScheduledSession_CopiesAndRemapsCompleteHistory(t *testing.T) {
	store := setupConversionStore(t)
	history := seedConversionHistory(t, store)
	ctx := context.Background()
	result, err := store.ConvertScheduledSession(ctx, ScheduledConversion{
		SourceSessionID: conversionSourceID,
		TargetSessionID: conversionTargetID,
		UserID:          conversionUserID,
		TraceID:         conversionTraceID,
	})
	require.NoError(t, err)
	assert.True(t, result.Created)
	assert.Equal(t, conversionTargetID, result.SessionID)

	target, err := store.GetSessionByID(ctx, conversionTargetID)
	require.NoError(t, err)
	require.NotNil(t, target)
	assert.Equal(t, conversionUserID, target.UserID)
	assert.Equal(t, conversionTraceID, target.TraceID)
	assert.True(t, target.ContextCompacted)
	require.NotNil(t, target.ConvertedFromScheduledSessionID)
	assert.Equal(t, conversionSourceID, *target.ConvertedFromScheduledSessionID)
	assert.Empty(t, target.TaskID)
	assert.Empty(t, target.OccurrenceID)
	assert.Empty(t, target.RunID)
	// A converted copy has not started an interactive turn: nothing is
	// recorded and nothing is inferred from the source or its task.
	assert.Nil(t, target.LastModel)
	assert.Nil(t, target.LastReasoningEffort)
	assert.Nil(t, target.LastOutputFormat)
	var databaseNow time.Time
	require.NoError(t, store.db.GetContext(ctx, &databaseNow, "SELECT NOW()"))
	assert.WithinDuration(t, databaseNow, target.CreateTime, time.Second)
	assert.Equal(t, target.CreateTime, target.UpdateTime)

	sourceMessages, err := store.ForSource(model.SessionSourceScheduled).ListMessages(ctx, conversionSourceID)
	require.NoError(t, err)
	targetMessages, err := store.ListMessages(ctx, conversionTargetID)
	require.NoError(t, err)
	require.Len(t, targetMessages, len(sourceMessages))
	messageIDs := make(map[int64]int64, len(sourceMessages))
	for i := range sourceMessages {
		source := sourceMessages[i]
		actual := targetMessages[i]
		assert.NotEqual(t, source.ID, actual.ID)
		messageIDs[source.ID] = actual.ID
		source.ID = 0
		actual.ID = 0
		source.SessionID = ""
		actual.SessionID = ""
		assert.Equal(t, source, actual, "message %d", i)
	}
	var existingContent string
	require.NoError(t, store.db.GetContext(ctx, &existingContent, "SELECT content FROM messages WHERE id = 1"))
	assert.Equal(t, "keep-existing", existingContent)

	assertConversionRowsEqual(t, store, conversionSourceID, conversionTargetID, messageIDs)
	sourceTitle, err := store.ForSource(model.SessionSourceScheduled).GetTitle(ctx, conversionSourceID)
	require.NoError(t, err)
	targetTitle, err := store.GetTitle(ctx, conversionTargetID)
	require.NoError(t, err)
	require.NotNil(t, sourceTitle)
	require.NotNil(t, targetTitle)
	assert.Equal(t, sourceTitle.Title, targetTitle.Title)
	assert.Equal(t, sourceTitle.TraceID, targetTitle.TraceID)
	assert.Equal(t, sourceTitle.IsManual, targetTitle.IsManual)
	sourceUsage, err := store.ForSource(model.SessionSourceScheduled).LatestTurnUsage(ctx, conversionSourceID)
	require.NoError(t, err)
	targetUsage, err := store.LatestTurnUsage(ctx, conversionTargetID)
	require.NoError(t, err)
	assert.Equal(t, "model-b", sourceUsage.Model)
	assert.Equal(t, sourceUsage.Model, targetUsage.Model)
	assert.Equal(t, sourceUsage.UsageJSON, targetUsage.UsageJSON)

	runs, err := store.ListSubAgentRuns(ctx, conversionTargetID, "parent-instance-1")
	require.NoError(t, err)
	require.Len(t, runs, 2)
	run, ok, err := store.GetSubAgentRun(ctx, conversionTargetID, "parent-instance-1", "sub-run-2")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "sub-run-1", run.PreviousRunID)
	historyRead, ok, err := store.GetSubAgentHistory(ctx, conversionTargetID, "parent-instance-1")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Len(t, historyRead.Runs, 2)
	children, err := store.ListSubAgentChildRuns(ctx, conversionTargetID, "parent-instance-1")
	require.NoError(t, err)
	require.Len(t, children, 1)
	assert.Equal(t, "child-instance-1", children[0].AgentInstanceID)

	page, _, err := store.ListMessagesPaged(ctx, conversionTargetID, "", 100, "asc", model.SubagentContentFull)
	require.NoError(t, err)
	require.Len(t, page, len(sourceMessages))
	calls, err := store.ListToolCalls(ctx, conversionTargetID)
	require.NoError(t, err)
	require.Len(t, calls, 2)
	for _, call := range calls {
		assert.True(t, slices.ContainsFunc(page, func(message model.Message) bool {
			return message.TraceID == call.TurnID && message.ToolCallID == call.ToolCallID
		}), "tool call %s must join its copied placeholder", call.ToolCallID)
	}
	var sourceCount int
	require.NoError(t, store.db.GetContext(ctx, &sourceCount, "SELECT COUNT(*) FROM scheduled_messages WHERE session_id = ?", conversionSourceID))
	assert.Equal(t, len(history.messageIDs), sourceCount, "conversion must retain the source")
}

func assertConversionRowsEqual(t *testing.T, store *Store, sourceID, targetID string, messageIDs map[int64]int64) {
	t.Helper()
	ctx := context.Background()
	var sourceCalls, targetCalls []model.ToolCall
	require.NoError(t, store.db.SelectContext(ctx, &sourceCalls, "SELECT * FROM scheduled_tool_calls WHERE session_id = ? ORDER BY id", sourceID))
	require.NoError(t, store.db.SelectContext(ctx, &targetCalls, "SELECT * FROM tool_calls WHERE session_id = ? ORDER BY id", targetID))
	require.Len(t, targetCalls, len(sourceCalls))
	for i := range sourceCalls {
		assert.Equal(t, sourceCalls[i].ToolCallID, targetCalls[i].ToolCallID)
		sourceCalls[i].ID, targetCalls[i].ID = 0, 0
		sourceCalls[i].SessionID, targetCalls[i].SessionID = "", ""
		assert.Equal(t, sourceCalls[i], targetCalls[i])
	}

	var sourceUsage, targetUsage []model.TurnUsage
	require.NoError(t, store.db.SelectContext(ctx, &sourceUsage, "SELECT * FROM scheduled_turn_usage WHERE session_id = ? ORDER BY id", sourceID))
	require.NoError(t, store.db.SelectContext(ctx, &targetUsage, "SELECT * FROM turn_usage WHERE session_id = ? ORDER BY id", targetID))
	require.Len(t, targetUsage, len(sourceUsage))
	for i := range sourceUsage {
		sourceUsage[i].ID, targetUsage[i].ID = 0, 0
		sourceUsage[i].SessionID, targetUsage[i].SessionID = "", ""
		assert.Equal(t, sourceUsage[i], targetUsage[i])
	}

	var sourceCompactions, targetCompactions []model.ContextCompaction
	require.NoError(t, store.db.SelectContext(ctx, &sourceCompactions, "SELECT * FROM scheduled_context_compactions WHERE session_id = ? ORDER BY id", sourceID))
	require.NoError(t, store.db.SelectContext(ctx, &targetCompactions, "SELECT * FROM context_compactions WHERE session_id = ? ORDER BY id", targetID))
	require.Len(t, targetCompactions, len(sourceCompactions))
	for i := range sourceCompactions {
		sourceCompactions[i].BoundaryMsgID = messageIDs[sourceCompactions[i].BoundaryMsgID]
		sourceCompactions[i].ID, targetCompactions[i].ID = 0, 0
		sourceCompactions[i].SessionID, targetCompactions[i].SessionID = "", ""
		assert.Equal(t, sourceCompactions[i], targetCompactions[i])
	}

	var sourceInstances, targetInstances []model.SubAgentInstance
	instanceColumns := "id, session_id, agent_instance_id, COALESCE(parent_instance_id, '') AS parent_instance_id, depth, name, system_prompt, tools_json, latest_run_id, create_time, update_time"
	require.NoError(t, store.db.SelectContext(ctx, &sourceInstances, "SELECT "+instanceColumns+" FROM scheduled_subagent_instances WHERE session_id = ? ORDER BY id", sourceID))
	require.NoError(t, store.db.SelectContext(ctx, &targetInstances, "SELECT "+instanceColumns+" FROM subagent_instances WHERE session_id = ? ORDER BY id", targetID))
	require.Len(t, targetInstances, len(sourceInstances))
	for i := range sourceInstances {
		sourceInstances[i].ID, targetInstances[i].ID = 0, 0
		sourceInstances[i].SessionID, targetInstances[i].SessionID = "", ""
		assert.Equal(t, sourceInstances[i], targetInstances[i])
	}

	var sourceRuns, targetRuns []model.SubAgentRun
	runColumns := "id, session_id, agent_instance_id, run_id, COALESCE(previous_run_id, '') AS previous_run_id, run_no, COALESCE(parent_instance_id, '') AS parent_instance_id, depth, name, tools_json, status, snapshot_kind, resume_eligible, base_message_count, message_count, context_message_count, context_bytes, messages_json, started_at, finished_at, create_time, update_time"
	require.NoError(t, store.db.SelectContext(ctx, &sourceRuns, "SELECT "+runColumns+" FROM scheduled_subagent_runs WHERE session_id = ? ORDER BY id", sourceID))
	require.NoError(t, store.db.SelectContext(ctx, &targetRuns, "SELECT "+runColumns+" FROM subagent_runs WHERE session_id = ? ORDER BY id", targetID))
	require.Len(t, targetRuns, len(sourceRuns))
	for i := range sourceRuns {
		assert.WithinDuration(t, sourceRuns[i].CreateTime, targetRuns[i].CreateTime, time.Second)
		assert.WithinDuration(t, sourceRuns[i].UpdateTime, targetRuns[i].UpdateTime, time.Second)
		sourceRuns[i].CreateTime, targetRuns[i].CreateTime = time.Time{}, time.Time{}
		sourceRuns[i].UpdateTime, targetRuns[i].UpdateTime = time.Time{}, time.Time{}
		sourceRuns[i].ID, targetRuns[i].ID = 0, 0
		sourceRuns[i].SessionID, targetRuns[i].SessionID = "", ""
		assert.Equal(t, sourceRuns[i], targetRuns[i])
	}

	var sourceAttachments, targetAttachments []model.Attachment
	require.NoError(t, store.db.SelectContext(ctx, &sourceAttachments, "SELECT * FROM scheduled_attachments WHERE session_id = ? ORDER BY create_time, id", sourceID))
	require.NoError(t, store.db.SelectContext(ctx, &targetAttachments, "SELECT * FROM attachments WHERE session_id = ? ORDER BY create_time, id", targetID))
	require.Len(t, targetAttachments, len(sourceAttachments))
	for i := range sourceAttachments {
		assert.Equal(t, sourceAttachments[i].ID, targetAttachments[i].ID)
		if sourceAttachments[i].MessageID != nil {
			require.NotNil(t, targetAttachments[i].MessageID)
			mapped := messageIDs[*sourceAttachments[i].MessageID]
			assert.Equal(t, mapped, *targetAttachments[i].MessageID)
			sourceAttachments[i].MessageID, targetAttachments[i].MessageID = nil, nil
		}
		sourceAttachments[i].SessionID, targetAttachments[i].SessionID = nil, nil
		assert.Equal(t, sourceAttachments[i], targetAttachments[i])
	}
}

func TestScheduledConversionLookup_ValidatesOwnerAndReturnsExisting(t *testing.T) {
	store := setupConversionStore(t)
	seedConversionHistory(t, store)
	ctx := context.Background()

	plan, err := store.LookupScheduledConversion(ctx, conversionSourceID, conversionUserID)
	require.NoError(t, err)
	require.NotNil(t, plan)
	assert.Empty(t, plan.ExistingSessionID)
	assert.Len(t, plan.Attachments, 2)
	for _, sourceID := range []string{conversionSourceID, "missing"} {
		userID := conversionOtherUserID
		if sourceID == "missing" {
			userID = conversionUserID
		}
		_, err = store.LookupScheduledConversion(ctx, sourceID, userID)
		assert.ErrorIs(t, err, ErrScheduledConversionNotFound)
	}

	result, err := store.ConvertScheduledSession(ctx, ScheduledConversion{SourceSessionID: conversionSourceID, TargetSessionID: conversionTargetID, UserID: conversionUserID, TraceID: conversionTraceID})
	require.NoError(t, err)
	assert.True(t, result.Created)
	plan, err = store.LookupScheduledConversion(ctx, conversionSourceID, conversionUserID)
	require.NoError(t, err)
	assert.Equal(t, conversionTargetID, plan.ExistingSessionID)
	assert.Empty(t, plan.Attachments, "an existing mapping needs no file copy")

	_, err = store.db.ExecContext(ctx, "UPDATE sessions SET user_id = ? WHERE session_id = ?", conversionOtherUserID, conversionTargetID)
	require.NoError(t, err)
	_, err = store.LookupScheduledConversion(ctx, conversionSourceID, conversionUserID)
	assert.ErrorIs(t, err, ErrScheduledConversionNotFound, "a foreign owner's mapping must be indistinguishable from missing")
	_, err = store.db.ExecContext(ctx, "UPDATE sessions SET user_id = ? WHERE session_id = ?", conversionUserID, conversionTargetID)
	require.NoError(t, err)

	second, err := store.ConvertScheduledSession(ctx, ScheduledConversion{SourceSessionID: conversionSourceID, TargetSessionID: "30000000-0000-7000-8000-000000000002", UserID: conversionUserID, TraceID: conversionTraceID})
	require.NoError(t, err)
	assert.False(t, second.Created)
	assert.Equal(t, conversionTargetID, second.SessionID)
	var count int
	require.NoError(t, store.db.GetContext(ctx, &count, "SELECT COUNT(*) FROM sessions WHERE converted_from_scheduled_session_id = ?", conversionSourceID))
	assert.Equal(t, 1, count)
}

func TestConvertScheduledSession_RollsBackOnBrokenReferences(t *testing.T) {
	for _, tc := range []struct {
		name      string
		breakRows func(*testing.T, *Store, conversionHistory)
	}{
		{name: "missing compaction boundary", breakRows: func(t *testing.T, store *Store, _ conversionHistory) {
			insertConversionCompaction(t, store, 999999, 1, time.Now(), "broken")
		}},
		{name: "misaligned compaction boundary", breakRows: func(t *testing.T, store *Store, history conversionHistory) {
			insertConversionCompaction(t, store, history.messageIDs[0], 99, time.Now(), "broken")
		}},
		{name: "missing attachment message", breakRows: func(t *testing.T, store *Store, _ conversionHistory) {
			_, err := store.db.ExecContext(context.Background(), `INSERT INTO scheduled_attachments
				(id, user_id, session_id, filename, mime, size, message_id) VALUES
				('60000000-0000-7000-8000-000000000003', ?, ?, 'broken.png', 'image/png', 1, 999999)`, conversionUserID, conversionSourceID)
			require.NoError(t, err)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := setupConversionStore(t)
			history := seedConversionHistory(t, store)
			tc.breakRows(t, store, history)
			_, err := store.ConvertScheduledSession(context.Background(), ScheduledConversion{SourceSessionID: conversionSourceID, TargetSessionID: conversionTargetID, UserID: conversionUserID, TraceID: conversionTraceID})
			require.Error(t, err)
			for _, table := range []string{"sessions", "messages", "tool_calls", "titles", "turn_usage", "context_compactions", "subagent_instances", "subagent_runs", "attachments"} {
				var count int
				require.NoError(t, store.db.GetContext(context.Background(), &count, "SELECT COUNT(*) FROM "+table+" WHERE session_id = ?", conversionTargetID))
				assert.Zero(t, count, table)
			}
			var sourceCount int
			require.NoError(t, store.db.GetContext(context.Background(), &sourceCount, "SELECT COUNT(*) FROM scheduled_messages WHERE session_id = ?", conversionSourceID))
			assert.Equal(t, len(history.messageIDs), sourceCount)
		})
	}
}

func TestConvertScheduledSession_DifferentSourcesDoNotDeadlock(t *testing.T) {
	if testBackendIsPostgres() {
		t.Skip("MySQL gap-lock deadlock fixture; PostgreSQL has no gap locks (concurrent convergence is covered separately)")
	}
	store := setupConversionStore(t)
	seedConversionHistory(t, store)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	const secondSourceID = "20000000-0000-7000-8000-000000000002"
	_, err := store.db.ExecContext(ctx, `INSERT INTO scheduled_sessions
		(session_id, user_id, task_id, occurrence_id, run_id, trace_id)
		VALUES (?, ?, 'task-2', 'occurrence-2', 'scheduled-run-2', 'scheduled-trace-2')`, secondSourceID, conversionUserID)
	require.NoError(t, err)

	// Hold a PRIMARY-key gap covering both targets. The conversions can complete
	// their missing-mapping reads on the secondary index, but neither can INSERT
	// until the guard commits. This makes the old gap-lock deadlock deterministic.
	guard, err := store.db.BeginTxx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = guard.Rollback() }()
	var locked []string
	require.NoError(t, guard.SelectContext(ctx, &locked, `SELECT session_id FROM sessions FORCE INDEX (PRIMARY)
		WHERE session_id >= '30000000-0000-7000-8000-000000000000'
		  AND session_id < '40000000-0000-7000-8000-000000000000' FOR UPDATE`))

	conversions := []ScheduledConversion{
		{SourceSessionID: conversionSourceID, TargetSessionID: conversionTargetID, UserID: conversionUserID, TraceID: conversionTraceID},
		{SourceSessionID: secondSourceID, TargetSessionID: "30000000-0000-7000-8000-000000000002", UserID: conversionUserID, TraceID: "40000000-0000-7000-8000-000000000002"},
	}
	type outcome struct {
		conversion ScheduledConversion
		result     ScheduledConversionResult
		err        error
	}
	outcomes := make(chan outcome, len(conversions))
	for _, conversion := range conversions {
		go func() {
			result, err := store.ConvertScheduledSession(ctx, conversion)
			outcomes <- outcome{conversion: conversion, result: result, err: err}
		}()
	}

	bothInserting := assert.Eventually(t, func() bool {
		var count int
		if err := store.db.GetContext(ctx, &count, `SELECT COUNT(*) FROM performance_schema.data_locks
			WHERE OBJECT_SCHEMA = DATABASE() AND OBJECT_NAME = 'sessions'
			  AND INDEX_NAME = 'PRIMARY' AND LOCK_STATUS = 'WAITING'`); err != nil {
			return false
		}
		return count == len(conversions)
	}, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, guard.Commit())
	for range conversions {
		outcome := <-outcomes
		if assert.NoError(t, outcome.err) {
			assert.Equal(t, outcome.conversion.TargetSessionID, outcome.result.SessionID)
			assert.True(t, outcome.result.Created)
		}
	}
	require.True(t, bothInserting, "the fixture must hold both conversions at their session inserts")
}

func TestConvertScheduledSession_ConcurrentCallsConverge(t *testing.T) {
	store := setupConversionStore(t)
	seedConversionHistory(t, store)
	const callers = 4
	targets := []string{
		"30000000-0000-7000-8000-000000000001",
		"30000000-0000-7000-8000-000000000002",
		"30000000-0000-7000-8000-000000000003",
		"30000000-0000-7000-8000-000000000004",
	}
	type outcome struct {
		result ScheduledConversionResult
		err    error
	}
	outcomes := make(chan outcome, callers)
	var wg sync.WaitGroup
	for _, targetID := range targets {
		wg.Go(func() {
			result, err := store.ConvertScheduledSession(context.Background(), ScheduledConversion{SourceSessionID: conversionSourceID, TargetSessionID: targetID, UserID: conversionUserID, TraceID: conversionTraceID})
			outcomes <- outcome{result: result, err: err}
		})
	}
	wg.Wait()
	close(outcomes)
	var convertedID string
	for outcome := range outcomes {
		require.NoError(t, outcome.err)
		if convertedID == "" {
			convertedID = outcome.result.SessionID
		}
		assert.Equal(t, convertedID, outcome.result.SessionID)
	}
	var count int
	require.NoError(t, store.db.GetContext(context.Background(), &count, "SELECT COUNT(*) FROM sessions WHERE converted_from_scheduled_session_id = ?", conversionSourceID))
	assert.Equal(t, 1, count)
}
