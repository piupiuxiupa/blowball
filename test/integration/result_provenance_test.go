package integration

import (
	"context"
	"encoding/json"
	"errors"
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

func TestCitationAcceptedDraft_DoesNotDuplicateStreamOrPersistedAnswer(t *testing.T) {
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
		scriptedLLMResponse{
			tokens: []string{"unreviewed preamble"}, content: "unreviewed preamble", finishReason: "tool_calls",
			toolCalls: []agent.ToolCall{{
				ID: "cite_1", Function: agent.ToolCallFunction{Name: "cite_sources", Arguments: `{"content":"[returned evidence](https://example.com/final)"}`},
			}},
		},
		// The independent reviewer consumes the next request and approves link-1.
		scriptedLLMResponse{content: `{"pass":true,"approved_link_ids":["link-1"],"issues":[]}`, finishReason: "stop"},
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
	assert.Equal(t, linked, streamed.String(), "only the accepted draft reaches SSE")
	assert.NotContains(t, streamed.String(), "unreviewed preamble")
	assert.NotContains(t, response.Body.String(), `"name":"cite_sources"`, "internal citation tools stay out of client events")

	env.waitForPersistedTurn(t, defaultSessionID, 6)
	rows := env.mysqlFake.messagesFor(defaultSessionID)
	require.Len(t, rows, 6)
	var finalAnswers []string
	for _, row := range rows {
		if row.Role == model.RoleAssistant && row.EventType == model.EventTypeMessage && row.Content != "" {
			finalAnswers = append(finalAnswers, row.Content)
		}
		assert.NotContains(t, row.Content, "unreviewed preamble")
	}
	assert.Equal(t, []string{linked}, finalAnswers)

	history := env.getSessionMessages(defaultSessionID, "", authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, history.Code, history.Body.String())
	assert.NotContains(t, history.Body.String(), `"name":"cite_sources"`)
	assert.NotContains(t, history.Body.String(), "unreviewed preamble")
}

func TestCitationReviewerFailure_PublishesFormatOnlyDraft(t *testing.T) {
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
		scriptedLLMResponse{
			tokens: []string{"unreviewed preamble"}, content: "unreviewed preamble", finishReason: "tool_calls",
			toolCalls: []agent.ToolCall{{
				ID: "cite_1", Function: agent.ToolCallFunction{Name: "cite_sources", Arguments: `{"content":"[returned evidence](https://example.com/final)"}`},
			}},
		},
		scriptedLLMResponse{err: errors.New("review unavailable")},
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
	assert.Equal(t, linked, streamed.String(), "the format-only draft reaches SSE without removing its link")
	assert.NotContains(t, streamed.String(), "unreviewed preamble")
	assert.NotContains(t, response.Body.String(), `"name":"cite_sources"`)

	env.waitForPersistedTurn(t, defaultSessionID, 6)
	rows := env.mysqlFake.messagesFor(defaultSessionID)
	require.Len(t, rows, 6)
	var finalAnswers []string
	for _, row := range rows {
		if row.Role == model.RoleAssistant && row.EventType == model.EventTypeMessage && row.Content != "" {
			finalAnswers = append(finalAnswers, row.Content)
		}
		assert.NotContains(t, row.Content, "unreviewed preamble")
	}
	assert.Equal(t, []string{linked}, finalAnswers)

	history := env.getSessionMessages(defaultSessionID, "", authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, history.Code, history.Body.String())
	assert.NotContains(t, history.Body.String(), `"name":"cite_sources"`)
	assert.NotContains(t, history.Body.String(), "unreviewed preamble")
}
