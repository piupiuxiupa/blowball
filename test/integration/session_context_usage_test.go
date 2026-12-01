package integration

import (
	"encoding/json"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/modelcatalog/modelcatalogtest"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func getContextUsage(env *testEnv, sessionID, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/sessions/"+sessionID+"/context-usage", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	env.engine.ServeHTTP(w, req)
	return w
}

func TestSessionContextUsage_DurableAfterRedisLoss(t *testing.T) {
	llm := newScriptedLLMClient(
		scriptedLLMResponse{
			finishReason: "tool_calls",
			toolCalls: []agent.ToolCall{{ID: "plan-1", Function: agent.ToolCallFunction{
				Name: agent.UpdatePlanTool, Arguments: `{"steps":[{"step":"answer","status":"in_progress"}]}`,
			}}},
			usage: agent.Usage{PromptTokens: 50000, CompletionTokens: 5000, TotalTokens: 55000},
		},
		scriptedLLMResponse{tokens: []string{"answer"}, content: "answer", finishReason: "stop",
			usage: agent.Usage{PromptTokens: 88000, CompletionTokens: 2000, TotalTokens: 90000}},
	)
	cfg := &config.Config{
		OpenAI: config.OpenAIConfig{APIKey: "test"},
		JWT:    config.JWTConfig{Secret: integrationTestSecret, Expire: "1h"}, Agents: agentConfig(),
	}
	snapshot := modelcatalogtest.New(t, []modelcatalog.Entry{
		{Name: "gpt-test", Display: "GPT Test", MaxContextTokens: 200000, MaxCompletionTokens: 36000},
	}, modelcatalog.Settings{TitleModel: "title-model"})
	env := newTestEnvWithConfig(t, llm, cfg, snapshot)
	token := authToken(t, defaultUserID)
	w := env.postMessage(`{"content":"hi"}`, token)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	require.Eventually(t, func() bool { return len(env.mysqlFake.turnUsagesFor(defaultSessionID)) == 1 },
		2*time.Second, 10*time.Millisecond)
	row := env.mysqlFake.turnUsagesFor(defaultSessionID)[0]
	assert.Equal(t, 145000, row.TotalTokens)
	assert.Equal(t, 90000, row.ContextTokens)

	before := getContextUsage(env, defaultSessionID, token)
	require.Equal(t, http.StatusOK, before.Code, "body: %s", before.Body.String())
	var doc map[string]any
	require.NoError(t, json.Unmarshal(before.Body.Bytes(), &doc))
	assert.Equal(t, map[string]any{
		"available": true, "session_id": defaultSessionID, "run_id": row.TraceID, "model": "gpt-test",
		"context_tokens": float64(90000), "max_context_tokens": float64(200000), "input_budget_tokens": float64(159904),
		"remaining_tokens": float64(69904), "measurement_basis": "last_turn_provider_usage",
		"measured_at": row.CreatedAt.UTC().Format(time.RFC3339Nano),
	}, doc)

	env.miniRedis.FlushAll()
	assert.False(t, env.miniRedis.Exists("runtime_status:"+defaultSessionID))
	assert.False(t, env.miniRedis.Exists("msgs:"+defaultSessionID))
	env.miniRedis.SetError("ERR Redis unavailable")
	t.Cleanup(func() { env.miniRedis.SetError("") })
	after := getContextUsage(env, defaultSessionID, token)
	require.Equal(t, http.StatusOK, after.Code)
	assert.JSONEq(t, before.Body.String(), after.Body.String(), "Redis loss must not alter a durable snapshot")
}

func TestSessionContextUsage_RunningTurnReturnsPreviousSnapshot(t *testing.T) {
	gated := newGatedLLM(newScriptedLLMClient(scriptedLLMResponse{
		tokens: []string{"answer"}, content: "answer", finishReason: "stop",
		usage: agent.Usage{PromptTokens: 10, CompletionTokens: 2, TotalTokens: 12},
	}))
	env := newTestEnv(t, gated)
	t.Cleanup(gated.release)
	token := authToken(t, defaultUserID)
	// The same model now has a 128000 window in the catalog; the previous turn's
	// saved 200000/159904 budgets must survive that configuration drift.
	require.NoError(t, env.mysqlFake.SaveTurnUsage(t.Context(), model.TurnUsage{
		SessionID: defaultSessionID, TraceID: "previous-run", UserID: defaultUserID, Model: "gpt-test",
		UsageJSON:   `{"meta":{"context_tokens":90000,"max_context_tokens":200000,"input_budget_tokens":159904}}`,
		TotalTokens: 145000, ContextTokens: 90000,
	}))
	previous := env.mysqlFake.turnUsagesFor(defaultSessionID)[0]
	finished := make(chan *httptest.ResponseRecorder, 1)
	go func() { finished <- env.postMessage(`{"content":"next question"}`, token) }()
	select {
	case <-gated.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("turn did not reach the LLM gate")
	}
	activeRunID := busyRunID(t, env, token)
	assert.NotEqual(t, previous.TraceID, activeRunID)
	w := getContextUsage(env, defaultSessionID, token)
	require.Equal(t, http.StatusOK, w.Code)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &doc))
	assert.Equal(t, "previous-run", doc["run_id"])
	assert.Equal(t, previous.CreatedAt.UTC().Format(time.RFC3339Nano), doc["measured_at"])
	assert.Equal(t, float64(200000), doc["max_context_tokens"])
	assert.Equal(t, float64(159904), doc["input_budget_tokens"])
	assert.Equal(t, float64(69904), doc["remaining_tokens"])

	gated.release()
	select {
	case completed := <-finished:
		require.Equal(t, http.StatusOK, completed.Code)
	case <-time.After(5 * time.Second):
		t.Fatal("turn did not finish after releasing the gate")
	}
	require.Eventually(t, func() bool { return len(env.mysqlFake.turnUsagesFor(defaultSessionID)) == 2 },
		2*time.Second, 10*time.Millisecond)
	w = getContextUsage(env, defaultSessionID, token)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &doc))
	assert.Equal(t, activeRunID, doc["run_id"])
	assert.Equal(t, float64(128000), doc["max_context_tokens"])
	assert.Equal(t, float64(123392), doc["input_budget_tokens"])
	assert.Equal(t, float64(123380), doc["remaining_tokens"])
}

func TestSessionContextUsage_DoesNotFallbackToEarlierSnapshot(t *testing.T) {
	env := newTestEnv(t, newScriptedLLMClient())
	for _, row := range []model.TurnUsage{
		{SessionID: defaultSessionID, TraceID: "valid-run", UserID: defaultUserID, Model: "gpt-test",
			UsageJSON: `{"meta":{"context_tokens":90000,"max_context_tokens":200000,"input_budget_tokens":159904}}`, ContextTokens: 90000},
		{SessionID: defaultSessionID, TraceID: "new-invalid-run", UserID: defaultUserID, Model: "gpt-test",
			UsageJSON: `{"meta":{"max_context_tokens":200000,"input_budget_tokens":159904}}`},
	} {
		require.NoError(t, env.mysqlFake.SaveTurnUsage(t.Context(), row))
	}
	w := getContextUsage(env, defaultSessionID, authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"available":false,"session_id":"sess-int"}`, w.Body.String())
}
