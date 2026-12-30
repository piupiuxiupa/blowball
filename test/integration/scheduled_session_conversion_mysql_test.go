package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/modelcatalog/modelcatalogtest"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/handler"
	"github.com/lush/blowball/pkg/middleware"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/run"
	"github.com/lush/blowball/pkg/service"
	"github.com/lush/blowball/pkg/store/dialect"
	"github.com/lush/blowball/pkg/store/fs"
	mysqlstore "github.com/lush/blowball/pkg/store/mysql"
	redisstore "github.com/lush/blowball/pkg/store/redis"
	"github.com/lush/blowball/pkg/store/testsupport"
	"github.com/lush/blowball/pkg/stream"
	"github.com/lush/blowball/pkg/tool/skill"
)

const (
	conversionIntegrationUserID   = "10000000-0000-7000-8000-000000000001"
	conversionIntegrationSourceID = "20000000-0000-7000-8000-000000000001"
)

var conversionIntegrationSchema = []string{
	"001_users.sql", "002_sessions.sql", "003_titles.sql", "004_messages.sql",
	"005_messages_event_type.sql", "006_messages_reasoning.sql", "008_deletion_archive.sql",
	"009_titles_manual.sql", "010_turn_usage.sql", "012_client_msg_id.sql",
	"013_context_compaction.sql", "014_subagent_run_id.sql", "015_turn_usage_model.sql",
	"016_dynamic_subagents.sql", "017_subagent_per_run_deltas.sql", "019_file_versions.sql",
	"020_tool_calls.sql", "021_image_attachments.sql", "022_staged_attachments.sql",
	"023_context_compaction_budget.sql", "024_context_compaction_anchor.sql",
	"025_context_compaction_tool_activity.sql", "026_scheduled_agent_tasks.sql", "027_scheduled_service_fields.sql",
	"028_scheduled_session_store.sql", "029_scheduled_execution_control.sql",
	"031_scheduled_subagent_run_timestamps.sql", "032_scheduled_session_conversion.sql",
	"034_conversion_attachment_archive.sql", "035_time_filtered_list_pagination.sql",
	"038_session_turn_selection.sql", "040_session_cite_sources.sql",
	"042_scheduled_content_search.sql", "043_scheduled_session_result_viewed.sql",
}

var conversionIntegrationTables = []string{
	"users", "users_deleted", "sessions", "sessions_deleted", "titles", "titles_deleted",
	"messages", "messages_deleted", "tool_calls", "turn_usage", "context_compactions",
	"subagent_instances", "subagent_runs", "attachments", "attachments_deleted", "file_versions",
	"scheduled_sessions", "scheduled_sessions_deleted", "scheduled_messages", "scheduled_messages_deleted",
	"scheduled_titles", "scheduled_titles_deleted", "scheduled_tool_calls", "scheduled_turn_usage",
	"scheduled_context_compactions", "scheduled_subagent_instances", "scheduled_subagent_runs",
	"scheduled_attachments", "scheduled_attachments_deleted", "scheduled_task_runs", "scheduled_tasks",
	"scheduled_execution_receipts", "scheduled_resource_drafts", "scheduled_resource_versions",
}

type conversionMySQLEnv struct {
	store             *mysqlstore.Store
	scheduledStore    *mysqlstore.SessionStore
	redis             *redisstore.Store
	miniRedis         *miniredis.Miniredis
	fs                *fs.Store
	engine            *gin.Engine
	llm               *scriptedLLMClient
	converter         *service.ScheduledSessionConverter
	sessions          *service.SessionService
	messages          *service.MessageService
	compaction        *service.CompactionService
	scheduledSessions *service.ScheduledSessions
}

func newConversionMySQLEnv(t *testing.T, llm *scriptedLLMClient) *conversionMySQLEnv {
	t.Helper()
	t.Cleanup(func() { goleak.VerifyNone(t) })
	dsn := testsupport.TestDSN("integration_conversion")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN/PG_TEST_DSN not set; skipping real-database conversion integration test")
	}
	backend := dialect.MySQLBackend
	if testsupport.IsPostgres() {
		backend = dialect.PostgresBackend
	}
	store, err := mysqlstore.NewForBackend(backend, dsn)
	require.NoError(t, err)
	ctx := context.Background()
	conn, err := store.DB().Connx(ctx)
	require.NoError(t, err)
	require.NoError(t, store.Dialect().AcquireNamedLock(ctx, conn, "blowball_test_store_schema", 60*time.Second))
	drop := func() {
		_, _ = conn.ExecContext(context.Background(), "SET FOREIGN_KEY_CHECKS=0")
		for _, table := range conversionIntegrationTables {
			_, _ = conn.ExecContext(context.Background(), "DROP TABLE IF EXISTS "+table)
		}
		_, _ = conn.ExecContext(context.Background(), "SET FOREIGN_KEY_CHECKS=1")
	}
	t.Cleanup(func() {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = store.Dialect().ReleaseNamedLock(releaseCtx, conn, "blowball_test_store_schema")
		_ = conn.Close()
		_ = store.Close()
	})
	if testsupport.IsPostgres() {
		testsupport.ResetPostgresSchema(t, dsn)
	} else {
		drop()
		t.Cleanup(drop)
		for _, file := range conversionIntegrationSchema {
			applyConversionIntegrationSQL(t, store, "../../migrations/mysql/"+file)
		}
	}
	_, err = store.DB().ExecContext(ctx, "INSERT INTO users (user_id, username, password) VALUES (?, 'conversion-user', 'not-used')", conversionIntegrationUserID)
	require.NoError(t, err)

	dataDir := t.TempDir()
	fsStore, err := fs.New(dataDir)
	require.NoError(t, err)
	mini := miniredis.RunT(t)
	redisStore, err := redisstore.New(mini.Addr(), "", 0, time.Hour)
	require.NoError(t, err)
	t.Cleanup(func() { _ = redisStore.Close() })

	deps := service.SessionDeps{MySQL: store, Redis: redisStore, FS: fsStore}
	sessions := service.NewSessionService(deps).WithAttachmentDir(fsStore.UserAttachmentDir)
	messages := service.NewMessageService(deps, sessions.SaveMessage)
	titles := service.NewTitleService(llm, store, scriptedTitleModel)
	compaction := service.NewCompactionService(deps, llm, "model-b", 128000)
	snapshot := modelcatalogtest.New(t, []modelcatalog.Entry{
		{Name: "model-b", Display: "Model B", SortOrder: 0, MaxContextTokens: 128000, MaxCompletionTokens: 512},
		{Name: "model-a", Display: "Model A", SortOrder: 10, MaxContextTokens: 128000, MaxCompletionTokens: 512},
	}, modelcatalog.Settings{TitleModel: scriptedTitleModel})
	cfg := &config.Config{
		OpenAI: config.OpenAIConfig{APIKey: "test"},
		JWT:    config.JWTConfig{Secret: integrationTestSecret, Expire: "1h"},
		Agents: agentConfigWithTools([]string{"echo"}),
	}
	orch, err := agent.NewOrchestrator(llm, cfg, echoTool(t), nil, skill.NewLoader("", nil), nil, store)
	require.NoError(t, err)
	orch.WithModelCatalog(snapshot)
	runs := run.NewManager(redisStore.RunStore(), run.NewRegistry())
	streamHandler := handler.NewMessageStreamHandler(sessions, messages, titles, compaction, nil,
		handler.NewOrchestratorAdapter(orch), dataDir, runs, handler.NewModelSelectionConfig(snapshot, cfg.OpenAI.AnyOutputSchema || cfg.Agents.HasOutputSchema()), 0).
		WithRuntimeStatusStore(redisStore).WithAttachmentStore(store)
	engine := gin.New()
	engine.Use(middleware.TraceMiddleware())
	authed := engine.Group("/api/v1", middleware.AuthMiddleware(integrationTestSecret))
	authed.POST("/sessions/:session_id/messages", streamHandler.SendMessage)

	scheduledStore := store.ForSource(model.SessionSourceScheduled)
	return &conversionMySQLEnv{
		store: store, scheduledStore: scheduledStore, redis: redisStore, miniRedis: mini,
		fs: fsStore, engine: engine, llm: llm,
		converter: service.NewScheduledSessionConverter(store, fsStore),
		sessions:  sessions, messages: messages, compaction: compaction,
		scheduledSessions: service.NewScheduledSessions(scheduledStore, redisStore),
	}
}

func applyConversionIntegrationSQL(t *testing.T, store *mysqlstore.Store, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var statement strings.Builder
	for line := range strings.SplitSeq(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		statement.WriteString(line)
		statement.WriteString("\n")
		if strings.HasSuffix(trimmed, ";") {
			_, err := store.DB().ExecContext(context.Background(), statement.String())
			require.NoError(t, err, path)
			statement.Reset()
		}
	}
	require.Empty(t, strings.TrimSpace(statement.String()), path)
}

func seedConversionIntegrationSource(t *testing.T, env *conversionMySQLEnv, withAttachment bool) []int64 {
	t.Helper()
	ctx := context.Background()
	_, err := env.store.DB().ExecContext(ctx, `INSERT INTO scheduled_sessions
		(session_id, user_id, task_id, occurrence_id, run_id, trace_id, context_compacted)
		VALUES (?, ?, 'task-1', 'occurrence-1', 'scheduled-run-1', 'scheduled-trace', TRUE)`, conversionIntegrationSourceID, conversionIntegrationUserID)
	require.NoError(t, err)
	base := time.Date(2026, 3, 4, 5, 6, 7, 123000000, time.UTC)
	trace1 := "50000000-0000-7000-8000-000000000001"
	trace2 := "50000000-0000-7000-8000-000000000002"
	messages := []model.Message{
		{SessionID: conversionIntegrationSourceID, MsgTime: base, Agent: model.AgentUser, MsgIndex: 0, Role: model.RoleUser, EventType: model.EventTypeMessage, Content: "anchor question", TraceID: trace1, ClientMsgID: trace1 + ":0"},
		{SessionID: conversionIntegrationSourceID, MsgTime: base.Add(time.Second), Agent: model.AgentConfucius, MsgIndex: 1, Role: model.RoleAssistant, EventType: model.EventTypeMessage, Content: "shadowed old answer", TraceID: trace1, ClientMsgID: trace1 + ":1"},
		{SessionID: conversionIntegrationSourceID, MsgTime: base.Add(2 * time.Second), Agent: model.AgentUser, MsgIndex: 0, Role: model.RoleUser, EventType: model.EventTypeMessage, Content: "retained second question", TraceID: trace2, ClientMsgID: trace2 + ":0"},
		{SessionID: conversionIntegrationSourceID, MsgTime: base.Add(3 * time.Second), Agent: model.AgentConfucius, MsgIndex: 1, ToolCallID: "old-call", Role: model.RoleAssistant, EventType: model.EventTypeToolCall, TraceID: trace2, ClientMsgID: trace2 + ":1"},
		{SessionID: conversionIntegrationSourceID, MsgTime: base.Add(4 * time.Second), Agent: model.AgentConfucius, MsgIndex: 2, Role: model.RoleAssistant, EventType: model.EventTypeMessage, Content: "see [report](blowball://workspace/report.md)", TraceID: trace2, ClientMsgID: trace2 + ":2"},
	}
	ids, err := env.scheduledStore.AppendMessages(ctx, messages)
	require.NoError(t, err)
	_, err = env.store.DB().ExecContext(ctx, `INSERT INTO scheduled_tool_calls
		(session_id, turn_id, tool_call_id, name, arguments, result, status, create_time, update_time)
		VALUES (?, ?, 'old-call', 'echo', '{"input":"old"}', '{"status":0,"result":"full old tool result"}', 'completed', ?, ?)`,
		conversionIntegrationSourceID, trace2, base, base)
	require.NoError(t, err)
	_, err = env.store.DB().ExecContext(ctx, `INSERT INTO scheduled_context_compactions
		(session_id, user_id, trace_id, trigger_kind, trigger_tokens, content, boundary_msg_time, boundary_msg_index,
		 boundary_msg_id, shadowed_tokens, summary_model, retained_results_json, create_time)
		VALUES (?, ?, 'compaction-trace', 'mid_turn', 100, 'SOURCE CHECKPOINT', ?, 1, ?, 80, 'model-a', '{"old-call":"condensed old tool"}', ?)`,
		conversionIntegrationSourceID, conversionIntegrationUserID, messages[1].MsgTime, ids[1], base)
	require.NoError(t, err)
	_, err = env.store.DB().ExecContext(ctx, `INSERT INTO scheduled_turn_usage
		(session_id, trace_id, user_id, usage_json, total_tokens, model, context_tokens, created_at)
		VALUES (?, ?, ?, '{"total":{"total_tokens":10}}', 10, 'model-a', 20, ?)`, conversionIntegrationSourceID, trace1, conversionIntegrationUserID, base)
	require.NoError(t, err)
	_, err = env.store.DB().ExecContext(ctx, "INSERT INTO scheduled_titles (session_id, title, trace_id) VALUES (?, 'source title', 'title-trace')", conversionIntegrationSourceID)
	require.NoError(t, err)
	if withAttachment {
		attachmentID := "60000000-0000-7000-8000-000000000001"
		dir := env.fs.UserAttachmentDir(conversionIntegrationUserID, conversionIntegrationSourceID)
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, attachmentID+".png"), []byte("png!"), 0o644))
		_, err = env.store.DB().ExecContext(ctx, `INSERT INTO scheduled_attachments
			(id, user_id, session_id, filename, mime, size, message_id) VALUES (?, ?, ?, 'image.png', 'image/png', 4, ?)`,
			attachmentID, conversionIntegrationUserID, conversionIntegrationSourceID, ids[0])
		require.NoError(t, err)
		_, err = env.store.DB().ExecContext(ctx, "UPDATE scheduled_messages SET attachments_json = ? WHERE id = ?", `[{"id":"`+attachmentID+`","filename":"image.png","mime":"image/png"}]`, ids[0])
		require.NoError(t, err)
	}
	return ids
}

func TestScheduledSessionHistoryListMountedRoute(t *testing.T) {
	env := newConversionMySQLEnv(t, newScriptedLLMClient())
	listHandler := handler.NewScheduledSessionHandler(env.scheduledSessions, nil, "model-default")
	authed := env.engine.Group("/api/v1", middleware.AuthMiddleware(integrationTestSecret))
	authed.GET("/scheduled-sessions", listHandler.List)

	base := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	ctx := context.Background()
	for i := range 25 {
		id := fmt.Sprintf("scheduled-%02d", i)
		taskID := "task-1"
		if i == 15 {
			taskID = "task-2"
		}
		_, err := env.store.DB().ExecContext(ctx, `INSERT INTO scheduled_sessions
			(session_id, user_id, task_id, occurrence_id, run_id, trace_id, create_time, update_time)
			VALUES (?, ?, ?, ?, ?, 'scheduled-trace', ?, ?)`,
			id, conversionIntegrationUserID, taskID, "occurrence-"+id, "run-"+id,
			base.Add(time.Duration(i)*time.Hour), base.Add(time.Duration(i)*time.Hour))
		require.NoError(t, err)
	}
	_, err := env.store.DB().ExecContext(ctx, `INSERT INTO scheduled_sessions
		(session_id, user_id, task_id, occurrence_id, run_id, trace_id, create_time, update_time)
		VALUES ('scheduled-other', 'other-user', 'task-1', 'occurrence-other', 'run-other', 'scheduled-trace', ?, ?)`,
		base.Add(48*time.Hour), base.Add(48*time.Hour))
	require.NoError(t, err)
	_, err = env.store.DB().ExecContext(ctx, `INSERT INTO sessions (session_id, user_id, trace_id, create_time, update_time)
		VALUES ('ordinary-history-decoy', ?, 'ordinary-trace', ?, ?)`, conversionIntegrationUserID, base.Add(72*time.Hour), base.Add(72*time.Hour))
	require.NoError(t, err)

	type response struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
			TaskID    string `json:"task_id"`
		} `json:"sessions"`
		Count  int64 `json:"count"`
		Limit  int   `json:"limit"`
		Offset int   `json:"offset"`
	}
	get := func(target, token string) (int, response) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		env.engine.ServeHTTP(w, req)
		var body response
		if w.Code == http.StatusOK {
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		}
		return w.Code, body
	}

	status, body := get("/api/v1/scheduled-sessions", authToken(t, conversionIntegrationUserID))
	require.Equal(t, http.StatusOK, status)
	require.Len(t, body.Sessions, 20)
	require.Equal(t, int64(25), body.Count, "ordinary rows never join the scheduled count")
	require.Equal(t, 20, body.Limit)
	require.Zero(t, body.Offset)
	require.Equal(t, "scheduled-24", body.Sessions[0].SessionID)

	filtered := "/api/v1/scheduled-sessions?task_id=task-1&time_field=create_time&start_time=2026-01-01T18:00:00%2B08:00&end_time=2026-01-02T04:00:00%2B08:00&limit=3"
	status, body = get(filtered, authToken(t, conversionIntegrationUserID))
	require.Equal(t, http.StatusOK, status)
	require.Len(t, body.Sessions, 3)
	require.Equal(t, int64(9), body.Count, "other task and other owner are excluded")
	require.Equal(t, "scheduled-19", body.Sessions[0].SessionID)
	require.Equal(t, "scheduled-18", body.Sessions[1].SessionID)
	require.Equal(t, "scheduled-17", body.Sessions[2].SessionID)

	status, body = get(filtered+"&offset=9", authToken(t, conversionIntegrationUserID))
	require.Equal(t, http.StatusOK, status)
	require.NotNil(t, body.Sessions)
	require.Empty(t, body.Sessions)
	require.Equal(t, int64(9), body.Count)
	require.Equal(t, 9, body.Offset)

	status, body = get("/api/v1/scheduled-sessions?time_field=update_time&start_time=2026-01-01T22:00:00Z", authToken(t, conversionIntegrationUserID))
	require.Equal(t, http.StatusOK, status)
	require.Len(t, body.Sessions, 3)
	require.Equal(t, int64(3), body.Count)
	require.Equal(t, "scheduled-24", body.Sessions[0].SessionID)

	status, body = get("/api/v1/scheduled-sessions", authToken(t, "other-user"))
	require.Equal(t, http.StatusOK, status)
	require.Len(t, body.Sessions, 1)
	require.Equal(t, "scheduled-other", body.Sessions[0].SessionID)
	require.Equal(t, int64(1), body.Count)

	status, _ = get("/api/v1/scheduled-sessions", "")
	require.Equal(t, http.StatusUnauthorized, status)
}

func TestScheduledSessionConversion_MySQLContinueAfterCompaction(t *testing.T) {
	llm := newScriptedLLMClient(
		scriptedLLMResponse{finishReason: "tool_calls", toolCalls: []agent.ToolCall{{ID: "new-call", Function: agent.ToolCallFunction{Name: "echo", Arguments: `{"input":"new tool"}`}}}, usage: agent.Usage{PromptTokens: 10, CompletionTokens: 1, TotalTokens: 11}},
		scriptedLLMResponse{content: "continued final", finishReason: "stop", usage: agent.Usage{PromptTokens: 20, CompletionTokens: 2, TotalTokens: 22}},
	)
	env := newConversionMySQLEnv(t, llm)
	seedConversionIntegrationSource(t, env, false)
	targetID, err := env.converter.Convert(context.Background(), conversionIntegrationUserID, conversionIntegrationSourceID)
	require.NoError(t, err)
	parsedID, err := uuid.Parse(targetID)
	require.NoError(t, err)
	assert.Equal(t, uuid.Version(7), parsedID.Version())
	assert.NotEqual(t, conversionIntegrationSourceID, targetID)
	converted, err := env.store.GetSessionByID(context.Background(), targetID)
	require.NoError(t, err)
	require.NotNil(t, converted)
	assert.False(t, converted.LastCiteSources, "a scheduled-session copy starts with provenance disabled")

	token := authToken(t, conversionIntegrationUserID)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/"+targetID+"/messages", bytes.NewBufferString(`{"content":"continue after conversion"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	env.engine.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	types, _ := parseSSEBody(t, w.Body.String())
	requireEventPresent(t, types, stream.EventDone)
	newRunID := w.Header().Get("X-Run-Id")
	require.NotEmpty(t, newRunID)

	requests := llm.turnRequests()
	require.Len(t, requests, 2)
	first := requests[0]
	assert.Equal(t, "model-b", first.Model, "the new turn must use the current default, not historical model-a")
	var rendered []string
	for _, message := range first.Messages {
		rendered = append(rendered, message.Content)
	}
	joined := strings.Join(rendered, "\n")
	assert.Contains(t, joined, "anchor question")
	assert.Contains(t, joined, "SOURCE CHECKPOINT")
	assert.Contains(t, joined, "retained second question")
	assert.Contains(t, joined, "condensed old tool")
	assert.Contains(t, joined, "continue after conversion")
	assert.NotContains(t, joined, "shadowed old answer")
	assert.NotContains(t, joined, "full old tool result")

	ctx := context.Background()
	var sourceMessages, targetMessages int
	require.NoError(t, env.store.DB().GetContext(ctx, &sourceMessages, "SELECT COUNT(*) FROM scheduled_messages WHERE session_id = ?", conversionIntegrationSourceID))
	require.NoError(t, env.store.DB().GetContext(ctx, &targetMessages, "SELECT COUNT(*) FROM messages WHERE session_id = ?", targetID))
	assert.Equal(t, 5, sourceMessages)
	assert.Greater(t, targetMessages, 5)
	var newUserTrace string
	require.NoError(t, env.store.DB().GetContext(ctx, &newUserTrace, "SELECT trace_id FROM messages WHERE session_id = ? AND content = 'continue after conversion'", targetID))
	assert.Equal(t, newRunID, newUserTrace)
	assert.NotEqual(t, "50000000-0000-7000-8000-000000000001", newUserTrace)
	assert.NotEqual(t, "50000000-0000-7000-8000-000000000002", newUserTrace)
	var newToolTurn string
	require.NoError(t, env.store.DB().GetContext(ctx, &newToolTurn, "SELECT turn_id FROM tool_calls WHERE session_id = ? AND tool_call_id = 'new-call'", targetID))
	assert.Equal(t, newUserTrace, newToolTurn)
	var sourceCalls, targetCalls int
	require.NoError(t, env.store.DB().GetContext(ctx, &sourceCalls, "SELECT COUNT(*) FROM scheduled_tool_calls WHERE session_id = ?", conversionIntegrationSourceID))
	require.NoError(t, env.store.DB().GetContext(ctx, &targetCalls, "SELECT COUNT(*) FROM tool_calls WHERE session_id = ?", targetID))
	assert.Equal(t, 1, sourceCalls)
	assert.Equal(t, 2, targetCalls)
	latest, err := env.store.LatestTurnUsage(ctx, targetID)
	require.NoError(t, err)
	assert.Equal(t, "model-b", latest.Model)

	beforeCalls := llm.callCount()
	sourceReq := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/"+conversionIntegrationSourceID+"/messages", bytes.NewBufferString(`{"content":"must not run"}`))
	sourceReq.Header.Set("Authorization", "Bearer "+token)
	sourceResponse := httptest.NewRecorder()
	env.engine.ServeHTTP(sourceResponse, sourceReq)
	assert.Equal(t, http.StatusNotFound, sourceResponse.Code)
	assert.Equal(t, beforeCalls, llm.callCount())
}

func TestScheduledSessionConversion_MySQLCacheAndLifecycle(t *testing.T) {
	env := newConversionMySQLEnv(t, newScriptedLLMClient())
	seedConversionIntegrationSource(t, env, true)
	workspace := env.fs.UserWorkspace(conversionIntegrationUserID)
	require.NoError(t, os.MkdirAll(workspace, 0o755))
	workspaceFile := filepath.Join(workspace, "report.md")
	require.NoError(t, os.WriteFile(workspaceFile, []byte("shared workspace"), 0o644))
	_, err := env.store.DB().ExecContext(context.Background(), `INSERT INTO file_versions
		(user_id, path, version_id, size, sha256) VALUES (?, 'report.md', 'version-1', 16, 'abc')`, conversionIntegrationUserID)
	require.NoError(t, err)

	for key, value := range map[string]string{
		"msgs:" + conversionIntegrationSourceID:             "source-messages",
		"compaction:" + conversionIntegrationSourceID:       "source-compaction",
		"session:" + conversionIntegrationSourceID:          "source-session",
		"session:" + conversionIntegrationSourceID + ":run": "scheduled-run-1",
		"queue:" + conversionIntegrationSourceID:            "source-queue",
		"run:scheduled-run-1:events":                        "source-events",
		"runtime_status:" + conversionIntegrationSourceID:   "source-status",
	} {
		require.NoError(t, env.miniRedis.Set(key, value))
	}
	beforeKeys := env.miniRedis.Keys()
	slices.Sort(beforeKeys)
	targetID, err := env.converter.Convert(context.Background(), conversionIntegrationUserID, conversionIntegrationSourceID)
	require.NoError(t, err)
	afterKeys := env.miniRedis.Keys()
	slices.Sort(afterKeys)
	assert.Equal(t, beforeKeys, afterKeys, "conversion must not read, move, or create cache/run keys")
	active, err := env.redis.RunStore().ActiveRuns(context.Background(), []string{targetID})
	require.NoError(t, err)
	assert.Empty(t, active)

	recovered, err := env.messages.RecoverMessages(context.Background(), conversionIntegrationUserID, targetID)
	require.NoError(t, err)
	require.Len(t, recovered, 5)
	record := env.compaction.LatestCompactionRecord(context.Background(), targetID)
	require.NotNil(t, record)
	assert.Equal(t, recovered[1].ID, record.BoundaryMsgID, "the boundary must identify the copied second message")
	var boundaryIndex int
	var boundaryTime time.Time
	require.NoError(t, env.store.DB().QueryRowxContext(context.Background(), "SELECT msg_index, msg_time FROM messages WHERE id = ?", record.BoundaryMsgID).Scan(&boundaryIndex, &boundaryTime))
	assert.Equal(t, record.BoundaryMsgIndex, boundaryIndex)
	assert.True(t, record.BoundaryMsgTime.Equal(boundaryTime))
	sourceCache, err := env.miniRedis.Get("msgs:" + conversionIntegrationSourceID)
	require.NoError(t, err)
	assert.Equal(t, "source-messages", sourceCache)
	exists := env.miniRedis.Exists("msgs:" + targetID)
	assert.True(t, exists, "the first target read must rebuild its own cache")
	exists = env.miniRedis.Exists("compaction:" + targetID)
	assert.True(t, exists)
	for _, key := range []string{"session:" + targetID + ":run", "queue:" + targetID, "runtime_status:" + targetID, "run:scheduled-run-1:events"} {
		if strings.Contains(key, targetID) {
			assert.False(t, env.miniRedis.Exists(key), key)
		}
	}

	attachmentID := "60000000-0000-7000-8000-000000000001"
	sourceAttachment := filepath.Join(env.fs.UserAttachmentDir(conversionIntegrationUserID, conversionIntegrationSourceID), attachmentID+".png")
	targetAttachment := filepath.Join(env.fs.UserAttachmentDir(conversionIntegrationUserID, targetID), attachmentID+".png")
	for _, path := range []string{sourceAttachment, targetAttachment} {
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, []byte("png!"), content)
	}
	attachment, err := env.store.GetAttachment(context.Background(), attachmentID, conversionIntegrationUserID, targetID)
	require.NoError(t, err)
	require.NotNil(t, attachment)
	require.NotNil(t, attachment.MessageID)
	assert.Equal(t, recovered[0].ID, *attachment.MessageID, "the attachment must reference the copied source message")
	assert.Contains(t, recovered[4].Content, "blowball://workspace/report.md")
	var versionCount int
	require.NoError(t, env.store.DB().GetContext(context.Background(), &versionCount, "SELECT COUNT(*) FROM file_versions"))
	assert.Equal(t, 1, versionCount)
	content, err := os.ReadFile(workspaceFile)
	require.NoError(t, err)
	assert.Equal(t, []byte("shared workspace"), content)

	require.NoError(t, env.sessions.DeleteSession(context.Background(), conversionIntegrationUserID, targetID))
	source, err := env.scheduledStore.GetScheduledSessionByID(context.Background(), conversionIntegrationSourceID)
	require.NoError(t, err)
	assert.NotNil(t, source)
	_, err = os.Stat(sourceAttachment)
	assert.NoError(t, err)
	_, err = os.Stat(targetAttachment)
	assert.True(t, os.IsNotExist(err))
	sourceCache, err = env.miniRedis.Get("msgs:" + conversionIntegrationSourceID)
	require.NoError(t, err)
	assert.Equal(t, "source-messages", sourceCache)
	var archivedSource *string
	require.NoError(t, env.store.DB().GetContext(context.Background(), &archivedSource, "SELECT converted_from_scheduled_session_id FROM sessions_deleted WHERE session_id = ?", targetID))
	require.NotNil(t, archivedSource)
	assert.Equal(t, conversionIntegrationSourceID, *archivedSource)

	secondTarget, err := env.converter.Convert(context.Background(), conversionIntegrationUserID, conversionIntegrationSourceID)
	require.NoError(t, err)
	assert.NotEqual(t, targetID, secondTarget)
	secondAttachment := filepath.Join(env.fs.UserAttachmentDir(conversionIntegrationUserID, secondTarget), attachmentID+".png")
	_, err = os.Stat(secondAttachment)
	require.NoError(t, err)
	require.NoError(t, env.scheduledSessions.Delete(context.Background(), conversionIntegrationUserID, conversionIntegrationSourceID))
	second, err := env.store.GetSessionByID(context.Background(), secondTarget)
	require.NoError(t, err)
	assert.NotNil(t, second)
	_, err = os.Stat(secondAttachment)
	assert.NoError(t, err)
	require.NoError(t, env.store.DB().GetContext(context.Background(), &versionCount, "SELECT COUNT(*) FROM file_versions"))
	assert.Equal(t, 1, versionCount)

	// Conversion deliberately reuses attachment IDs. Deleting the second copy
	// must therefore create a second archive batch instead of colliding with the
	// first copy's attachments_deleted primary key.
	require.NoError(t, env.sessions.DeleteSession(context.Background(), conversionIntegrationUserID, secondTarget))
	var archives []struct {
		SessionID  string `db:"session_id"`
		DeletionID string `db:"deletion_id"`
	}
	require.NoError(t, env.store.DB().SelectContext(context.Background(), &archives,
		"SELECT session_id, deletion_id FROM attachments_deleted WHERE id = ?", attachmentID))
	require.Len(t, archives, 2)
	assert.ElementsMatch(t, []string{targetID, secondTarget}, []string{archives[0].SessionID, archives[1].SessionID})
	assert.NotEqual(t, archives[0].DeletionID, archives[1].DeletionID)
	_, err = os.Stat(secondAttachment)
	assert.True(t, os.IsNotExist(err))
}
