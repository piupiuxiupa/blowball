package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/run"
	"github.com/lush/blowball/pkg/stream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClarificationTurn_TerminalResumeAndOrdinaryAnswer(t *testing.T) {
	llm := newScriptedLLMClient(
		scriptedLLMResponse{
			finishReason: "tool_calls",
			toolCalls: []agent.ToolCall{{
				ID: "clarify-1",
				Function: agent.ToolCallFunction{
					Name:      agent.ClarificationTool,
					Arguments: `{"question":" Which range? ","options":[" 7 days ","30 days"]}`,
				},
			}},
			usage: agent.Usage{PromptTokens: 8, CompletionTokens: 2, TotalTokens: 10},
		},
		scriptedLLMResponse{tokens: []string{"Using 7 days"}, content: "Using 7 days", finishReason: "stop"},
	)
	env := newTestEnv(t, llm)
	token := authToken(t, defaultUserID)

	first := env.postMessage(`{"content":"Summarize activity"}`, token)
	require.Equal(t, http.StatusOK, first.Code, "body: %s", first.Body.String())
	runID := first.Header().Get("X-Run-Id")
	require.NotEmpty(t, runID)
	// The clarification tool pair is internal: it is recorded, never sent.
	types, payloads := parseSSEBody(t, first.Body.String())
	assert.Equal(t, []string{
		stream.EventAgentStart, stream.EventClarification, stream.EventAgentEnd, stream.EventDone,
	}, types)
	assert.Equal(t, `{"question":"Which range?","options":["7 days","30 days"]}`, payloads[1]["content"])
	doneMeta, ok := payloads[len(payloads)-1]["meta"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, true, doneMeta[stream.MetaAwaitingClarification])
	usage, ok := doneMeta[stream.MetaUsage].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, usage["meta"], "awaiting_clarification")

	// The terminal batch contains only the user row and the ordinary tool pair.
	env.waitForPersistedTurn(t, defaultSessionID, 3)
	rows, err := env.mysqlFake.ListMessages(context.Background(), defaultSessionID)
	require.NoError(t, err)
	require.Len(t, rows, 3)
	assert.Equal(t, model.RoleUser, rows[0].Role)
	assert.Equal(t, model.RoleAssistant, rows[1].Role)
	assert.Equal(t, model.EventTypeMessage, rows[1].EventType)
	assert.Equal(t, model.EventTypeToolCall, rows[2].EventType)
	assert.Equal(t, "clarify-1", rows[2].ToolCallID)
	calls, err := env.mysqlFake.ListToolCalls(context.Background(), defaultSessionID)
	require.NoError(t, err)
	require.Len(t, calls, 1)
	assert.Equal(t, agent.ClarificationTool, calls[0].Name)
	assert.JSONEq(t, `{"status":"awaiting_user","question":"Which range?","options":["7 days","30 days"]}`, calls[0].Result)

	store := env.redisSvc.RunStore()
	active, err := store.ActiveRuns(context.Background(), []string{defaultSessionID})
	require.NoError(t, err)
	assert.Empty(t, active[defaultSessionID], "clarification must release the session claim")

	// The run event log still holds every entry, the internal ones included.
	entries, err := store.ReadEvents(context.Background(), runID, "", 0)
	require.NoError(t, err)
	require.Len(t, entries, 6)
	require.Equal(t, stream.EventToolCall, entries[1].Event.Type)
	require.Equal(t, stream.EventToolResult, entries[3].Event.Type)
	assert.True(t, stream.IsInternal(entries[1].Event))
	assert.True(t, stream.IsInternal(entries[3].Event))
	assert.False(t, stream.IsInternal(entries[2].Event))

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/sessions/"+defaultSessionID+"/turns/"+runID+"/events", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Last-Event-ID", entries[1].ID)
	resumed := httptest.NewRecorder()
	env.engine.ServeHTTP(resumed, req)
	require.Equal(t, http.StatusOK, resumed.Code, "body: %s", resumed.Body.String())
	resumeTypes, resumePayloads := parseSSEBody(t, resumed.Body.String())
	assert.Equal(t, []string{
		stream.EventClarification, stream.EventAgentEnd, stream.EventDone,
	}, resumeTypes)
	assert.Equal(t, payloads[1]["content"], resumePayloads[0]["content"])
	resumeDoneMeta, ok := resumePayloads[len(resumePayloads)-1]["meta"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, true, resumeDoneMeta[stream.MetaAwaitingClarification])

	// The selected option is an ordinary new message; no callback or pending run.
	second := env.postMessage(`{"content":"7 days"}`, token)
	require.Equal(t, http.StatusOK, second.Code, "body: %s", second.Body.String())
	secondTypes, _ := parseSSEBody(t, second.Body.String())
	assert.Equal(t, stream.EventDone, secondTypes[len(secondTypes)-1])

	turnRequests := llm.turnRequests()
	require.Len(t, turnRequests, 2, "clarification must not add a model round")
	history := turnRequests[1].Messages
	clarificationIndex := -1
	for i, message := range history {
		for _, call := range message.ToolCalls {
			if call.ID == "clarify-1" {
				clarificationIndex = i
			}
		}
	}
	require.GreaterOrEqual(t, clarificationIndex, 1)
	require.Equal(t, model.RoleAssistant, history[clarificationIndex].Role)
	require.Equal(t, model.RoleTool, history[clarificationIndex+1].Role)
	assert.Equal(t, calls[0].Result, history[clarificationIndex+1].Content)
	require.Equal(t, model.RoleUser, history[clarificationIndex+2].Role)
	assert.Equal(t, "7 days", history[clarificationIndex+2].Content)
	for _, message := range history {
		if message.Role == model.RoleUser || message.Role == model.RoleAssistant {
			assert.NotContains(t, message.Content, `"status":"awaiting_user"`)
			assert.NotContains(t, message.Content, `"questions":`)
		}
	}
}

func TestClarificationTurn_QueuePumpsAnswerAfterTerminalPersistence(t *testing.T) {
	llm := newScriptedLLMClient(
		scriptedLLMResponse{
			finishReason: "tool_calls",
			toolCalls: []agent.ToolCall{{
				ID: "clarify-queue",
				Function: agent.ToolCallFunction{
					Name: agent.ClarificationTool, Arguments: `{"question":"Pick","options":["A","B"]}`,
				},
			}},
		},
		scriptedLLMResponse{tokens: []string{"answer B"}, content: "answer B", finishReason: "stop"},
	)
	gated := newGatedLLM(llm)
	env := newQueueEnv(t, gated, queueCatalogConfig(), 8)
	token := authToken(t, "")

	first := env.postMessageAsync(`{"content":"question A","model":"gpt-5"}`, token)
	select {
	case <-gated.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first turn never reached the model")
	}
	second := env.postMessageAsync(`{"content":"A","model":"gpt-5"}`, token)
	require.Eventually(t, func() bool {
		_, entries := env.getQueue(token)
		return len(entries) == 1
	}, 2*time.Second, 20*time.Millisecond)

	gated.release()
	var recA, recB *httptest.ResponseRecorder
	select {
	case recA = <-first:
	case <-time.After(5 * time.Second):
		t.Fatal("clarification turn never completed")
	}
	select {
	case recB = <-second:
	case <-time.After(5 * time.Second):
		t.Fatal("queued answer never completed")
	}
	require.Equal(t, http.StatusOK, recA.Code, "body: %s", recA.Body.String())
	require.Equal(t, http.StatusOK, recB.Code, "body: %s", recB.Body.String())
	typesA, payloadsA := parseSSEBody(t, recA.Body.String())
	requireEventSubsequence(t, typesA, []string{stream.EventClarification, stream.EventAgentEnd, stream.EventDone})
	assert.NotContains(t, typesA, stream.EventToolCall)
	assert.NotContains(t, typesA, stream.EventToolResult)
	doneMeta, ok := payloadsA[len(payloadsA)-1]["meta"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, true, doneMeta[stream.MetaAwaitingClarification])

	typesB, _ := parseSSEBody(t, recB.Body.String())
	require.Equal(t, stream.EventQueued, typesB[0])
	requireEventSubsequence(t, typesB, []string{stream.EventQueued, stream.EventAgentStart, stream.EventToken, stream.EventAgentEnd, stream.EventDone})
	assert.NotContains(t, typesB, stream.EventClarification)
	assert.Equal(t, 1, strings.Count(recB.Body.String(), "event: done"))

	require.Eventually(t, func() bool {
		_, entries := env.getQueue(token)
		return len(entries) == 0
	}, 2*time.Second, 20*time.Millisecond)
	runID := recB.Header().Get("X-Run-Id")
	require.NotEmpty(t, runID)
	meta, ok, err := env.redisSvc.RunStore().GetMeta(context.Background(), runID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, run.StatusDone, meta.Status)

	rows, err := env.mysqlFake.ListMessages(context.Background(), defaultSessionID)
	require.NoError(t, err)
	require.Len(t, rows, 5) // user A + assistant/placeholder + user B + assistant
	assert.Equal(t, "A", rows[3].Content)
	assert.Equal(t, "answer B", rows[4].Content)
	calls, err := env.mysqlFake.ListToolCalls(context.Background(), defaultSessionID)
	require.NoError(t, err)
	require.Len(t, calls, 1)
	assert.Equal(t, "clarify-queue", calls[0].ToolCallID)
}

func TestFollowUpsTurn_ProgramDrivenPassIsNeverPersisted(t *testing.T) {
	llm := newScriptedLLMClient(
		scriptedLLMResponse{tokens: []string{"Answer"}, content: "Answer", finishReason: "stop"},
	).withFollowUpResponses(
		scriptedLLMResponse{finishReason: "tool_calls", toolCalls: []agent.ToolCall{{
			ID:       "follow-1",
			Function: agent.ToolCallFunction{Name: agent.SuggestFollowUpsTool, Arguments: `{"questions":[" Next? ","Deeper?"]}`},
		}}},
	)
	env := newTestEnv(t, llm)
	token := authToken(t, defaultUserID)

	// The answer ends naturally; the program then appends one temporary user
	// message that triggers the suggest_follow_ups call.
	first := env.postMessage(`{"content":"Summarize activity"}`, token)
	require.Equal(t, http.StatusOK, first.Code, "body: %s", first.Body.String())
	runID := first.Header().Get("X-Run-Id")
	require.NotEmpty(t, runID)
	types, payloads := parseSSEBody(t, first.Body.String())
	assert.Equal(t, []string{
		stream.EventAgentStart, stream.EventToken, stream.EventFollowUps, stream.EventAgentEnd, stream.EventDone,
	}, types)
	assert.Equal(t, "Answer", payloads[1]["content"])
	assert.Equal(t, `{"questions":["Next?","Deeper?"]}`, payloads[2]["content"])

	// One main-loop round, then one pass on the finished conversation.
	require.Len(t, llm.turnRequests(), 1)
	passes := llm.followUpRequests()
	require.Len(t, passes, 1)
	instruction := passes[0].Messages[len(passes[0].Messages)-1]
	assert.Equal(t, model.RoleUser, instruction.Role)
	assert.Equal(t, agent.FollowUpsInstruction, instruction.Content)
	answer := passes[0].Messages[len(passes[0].Messages)-2]
	assert.Equal(t, model.RoleAssistant, answer.Role)
	assert.Equal(t, "Answer", answer.Content)

	// Nothing of the exchange is stored: no user row for the instruction, no
	// placeholder, no tool_calls row — only the question and the answer.
	env.waitForPersistedTurn(t, defaultSessionID, 2)
	rows, err := env.mysqlFake.ListMessages(context.Background(), defaultSessionID)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "Summarize activity", rows[0].Content)
	assert.Equal(t, model.EventTypeMessage, rows[1].EventType)
	assert.Equal(t, "Answer", rows[1].Content)
	calls, err := env.mysqlFake.ListToolCalls(context.Background(), defaultSessionID)
	require.NoError(t, err)
	assert.Empty(t, calls)

	history := env.getSessionMessages(defaultSessionID, "", token)
	require.Equal(t, http.StatusOK, history.Code, "body: %s", history.Body.String())
	assert.NotContains(t, history.Body.String(), agent.SuggestFollowUpsTool)
	var historyResp struct {
		Messages []json.RawMessage `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(history.Body.Bytes(), &historyResp))
	require.Len(t, historyResp.Messages, 2)

	// The run log holds no tool events either, so a replay shows exactly the
	// live sequence.
	entries, err := env.redisSvc.RunStore().ReadEvents(context.Background(), runID, "", 0)
	require.NoError(t, err)
	require.Len(t, entries, len(types))
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/sessions/"+defaultSessionID+"/turns/"+runID+"/events", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resumed := httptest.NewRecorder()
	env.engine.ServeHTTP(resumed, req)
	require.Equal(t, http.StatusOK, resumed.Code, "body: %s", resumed.Body.String())
	resumeTypes, _ := parseSSEBody(t, resumed.Body.String())
	assert.Equal(t, types, resumeTypes)
}
