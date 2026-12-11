package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/stream"
	"github.com/lush/blowball/pkg/tool"
	"github.com/lush/blowball/pkg/tool/webfetch"
)

func TestCitationAdoptionCorrection_DoesNotDuplicateStreamOrPersistedAnswer(t *testing.T) {
	const linked = "[returned evidence](https://example.com/final)"
	registry := tool.NewRegistry()
	require.NoError(t, registry.Register(&tool.ToolSpec{
		Name: webfetch.Name,
		Execute: func(context.Context, json.RawMessage) (any, error) {
			return map[string]any{"url": "https://example.com/final", "body": "returned evidence"}, nil
		},
	}))
	llm := newScriptedLLMClient(
		scriptedLLMResponse{finishReason: "tool_calls", toolCalls: []agent.ToolCall{{
			ID: "web_1", Function: agent.ToolCallFunction{Name: webfetch.Name, Arguments: `{"url":"https://example.com/start"}`},
		}}},
		scriptedLLMResponse{finishReason: "tool_calls", toolCalls: []agent.ToolCall{{
			ID: "cite_1", Function: agent.ToolCallFunction{Name: "cite_sources", Arguments: `{"citations":[{"markdown":"[returned evidence](https://example.com/final)"}]}`},
		}}},
		scriptedLLMResponse{tokens: []string{"returned evidence"}, content: "returned evidence", finishReason: "stop"},
		scriptedLLMResponse{tokens: []string{linked}, content: linked, finishReason: "stop"},
	)
	env := newTestEnvWithRegistry(t, llm, registry, []string{webfetch.Name})
	response := env.postMessage(`{"content":"question","cite_sources":true}`, authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	types, payloads := parseSSEBody(t, response.Body.String())
	var streamed strings.Builder
	for i, eventType := range types {
		if eventType == stream.EventToken {
			streamed.WriteString(payloads[i]["content"].(string))
		}
	}
	assert.Equal(t, linked, streamed.String(), "the rejected draft must not reach SSE")

	env.waitForPersistedTurn(t, defaultSessionID, 6)
	rows := env.mysqlFake.messagesFor(defaultSessionID)
	require.Len(t, rows, 6)
	var finalAnswers []string
	for _, row := range rows {
		if row.Role == model.RoleAssistant && row.EventType == model.EventTypeMessage && row.Content != "" {
			finalAnswers = append(finalAnswers, row.Content)
		}
		assert.NotContains(t, row.Content, "returned evidence"+linked)
	}
	assert.Equal(t, []string{linked}, finalAnswers)
}
