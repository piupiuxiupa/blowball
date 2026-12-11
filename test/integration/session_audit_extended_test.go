package integration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/model"
	localstore "github.com/lush/blowball/pkg/store/local"
)

func auditParallelSpawnBody() string {
	calls := []any{
		map[string]any{"index": 0, "id": "spawn-a", "type": "function", "function": map[string]any{
			"name": "spawn_subagent", "arguments": `{"task":"draft the intro","name":"Writer"}`,
		}},
		map[string]any{"index": 1, "id": "spawn-b", "type": "function", "function": map[string]any{
			"name": "spawn_subagent", "arguments": `{"task":"draft the outro","name":"Writer"}`,
		}},
	}
	frame := auditJSON(map[string]any{
		"id": "chatcmpl-spawn", "created": 1700000000, "model": "gpt-5",
		"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": calls}, "finish_reason": nil}},
	})
	last := `{"id":"chatcmpl-spawn","created":1700000000,"model":"gpt-5","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":8,"completion_tokens":2,"total_tokens":10}}`
	return "data: " + frame + "\n\ndata: " + last + "\n\ndata: [DONE]\n\n"
}

func TestSessionAuditParallelSubagentsIntegration(t *testing.T) {
	gateway := newAuditGatewayWithResponder(t, func(text string) string {
		if internal, ok := auditInternalResponse(text); ok {
			return internal
		}
		switch {
		case strings.Contains(text, "subagent_result"):
			return auditDirectBody("merged answer")
		case strings.Contains(text, "draft the intro"), strings.Contains(text, "draft the outro"):
			return auditDirectBody("child draft")
		default:
			return auditParallelSpawnBody()
		}
	})
	cfg := modelCatalogConfig()
	cfg.Agents = agentConfig()
	env := newTestEnvWithConfig(t, newRealAuditLLM(gateway), cfg, testCatalogSnapshot(t))
	t.Cleanup(gateway.close)
	writer, err := localstore.NewSessionLogWriter(env.dataDir)
	require.NoError(t, err)
	writer.Start()
	defer writer.Close()
	env.streamH.WithSessionLogSink(writer)

	response := env.postMessage(`{"content":"write both halves"}`, authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Eventually(t, func() bool {
		files, _ := filepath.Glob(filepath.Join(env.dataDir, "logs", "sessions", defaultUserID, defaultSessionID, "*.jsonl"))
		return len(files) == 1 && requireEventType(readAuditEvents(t, files[0]), model.SessionLogEventTurnFinished).EventID != ""
	}, 10*time.Second, 20*time.Millisecond)
	writer.Close()

	files, _ := filepath.Glob(filepath.Join(env.dataDir, "logs", "sessions", defaultUserID, defaultSessionID, "*.jsonl"))
	require.Len(t, files, 1)
	events := readAuditEvents(t, files[0])
	children := make(map[string]bool)
	for _, event := range events {
		if event.EventType == model.SessionLogEventLLMResponse && event.AgentRunID != "" && event.AgentRunID != "root" && event.Content == "child draft" {
			children[event.AgentRunID] = true
		}
	}
	if len(children) != 2 {
		for _, event := range events {
			t.Logf("audit event type=%s agent=%q run=%q purpose=%q content=%q tool=%q", event.EventType, event.Agent, event.AgentRunID, event.Purpose, event.Content, event.ToolCallID)
		}
	}
	require.Len(t, children, 2, "parallel children need distinct agent_run_id values")
	for _, id := range []string{"spawn-a", "spawn-b"} {
		found := false
		for _, event := range events {
			if event.EventType == model.SessionLogEventToolCall && event.ToolCallID == id {
				found = true
				assert.Contains(t, event.ToolInputJSON, "draft the")
			}
		}
		assert.True(t, found, id)
	}
	assert.Contains(t, response.Body.String(), "merged answer")
}

func TestSessionAuditMemoryRecallIntegration(t *testing.T) {
	memoryServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/search/find" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok", "result": map[string]any{
					"memories": []map[string]any{{
						"uri":      "viking://user/alice/memories/preferences/shell",
						"abstract": "User runs fish shell on macOS.", "score": 0.87,
					}},
					"total": 1,
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "result": map[string]any{}})
	}))
	cfg := modelCatalogConfig()
	cfg.Memory = config.MemoryConfig{
		Enabled: true, BaseURL: memoryServer.URL, APIKey: "test", Account: "blowball",
		RecallLimit: 6, RecallTokenBudget: 2000, RecallTimeout: 2 * time.Second,
		CaptureTimeout: 5 * time.Second, MaxCaptureBytes: 256 << 10,
	}
	gateway := newAuditGateway(t, false)
	env := newTestEnvWithConfig(t, newRealAuditLLM(gateway), cfg, testCatalogSnapshot(t))
	t.Cleanup(gateway.close)
	t.Cleanup(memoryServer.Close)
	writer, err := localstore.NewSessionLogWriter(env.dataDir)
	require.NoError(t, err)
	writer.Start()
	defer writer.Close()
	env.streamH.WithSessionLogSink(writer)

	response := env.postMessage(`{"content":"which shell do I use?"}`, authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Eventually(t, func() bool {
		files, _ := filepath.Glob(filepath.Join(env.dataDir, "logs", "sessions", defaultUserID, defaultSessionID, "*.jsonl"))
		if len(files) != 1 {
			return false
		}
		for _, event := range readAuditEvents(t, files[0]) {
			if event.EventType == model.SessionLogEventContextInjected && strings.Contains(event.PayloadJSON, "memory_recall") {
				return strings.Contains(event.PayloadJSON, "fish shell on macOS")
			}
		}
		return false
	}, 10*time.Second, 20*time.Millisecond)
	writer.Close()
	memoryServer.Close()
}

func TestSessionAuditMidTurnCompactionIntegration(t *testing.T) {
	gateway := newAuditGatewayWithResponder(t, func(text string) string {
		if internal, ok := auditInternalResponse(text); ok {
			return internal
		}
		switch {
		case strings.Contains(text, "maintaining the checkpoint"):
			return auditDirectBody("CHECKPOINT: full task history")
		case strings.Contains(text, "<compacted-summary>"):
			return auditDirectBody("all done")
		default:
			return `data: {"id":"chatcmpl-compaction","created":1700000000,"model":"gpt-test","choices":[{"index":0,"delta":{"content":"checking","tool_calls":[{"index":0,"id":"tc-1","type":"function","function":{"name":"echo","arguments":"{\"input\":\"hello\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":900,"completion_tokens":10,"total_tokens":910}}

data: [DONE]

`
		}
	})
	env := newCompactionTestEnv(t, newRealAuditLLM(gateway), echoTool(t), []string{"echo"}, 1000, 0)
	t.Cleanup(gateway.close)
	seedHistory(t, env.mysqlFake, defaultSessionID, 8)
	writer, err := localstore.NewSessionLogWriter(env.dataDir)
	require.NoError(t, err)
	writer.Start()
	defer writer.Close()
	env.streamH.WithSessionLogSink(writer)

	response := env.postMessage(`{"content":"current task"}`, authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Eventually(t, func() bool {
		files, _ := filepath.Glob(filepath.Join(env.dataDir, "logs", "sessions", defaultUserID, defaultSessionID, "*.jsonl"))
		if len(files) != 1 {
			return false
		}
		for _, event := range readAuditEvents(t, files[0]) {
			if event.EventType == model.SessionLogEventContextCompacted {
				return strings.Contains(event.PayloadJSON, "CHECKPOINT: full task history")
			}
		}
		return false
	}, 10*time.Second, 20*time.Millisecond)
	writer.Close()

	records := env.mysqlFake.compactionsFor(defaultSessionID)
	require.Len(t, records, 1)
	assert.Equal(t, "CHECKPOINT: full task history", records[0].Content)
	assert.Contains(t, response.Body.String(), "all done")
}
