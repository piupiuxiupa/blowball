package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/tool"
)

func integrationResponsesEvent(eventType string, fields map[string]any) string {
	fields["type"] = eventType
	raw, err := json.Marshal(fields)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func integrationResponsesTerminal(status string, output []any) string {
	return integrationResponsesEvent("response."+status, map[string]any{
		"response": map[string]any{
			"id": "resp-integration", "status": status, "output": output,
			"usage": map[string]any{
				"input_tokens": 5, "output_tokens": 2, "total_tokens": 7,
				"output_tokens_details": map[string]any{"reasoning_tokens": 0},
			},
		},
	})
}

func writeIntegrationResponses(w http.ResponseWriter, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, event := range events {
		_, _ = fmt.Fprintf(w, "data: %s\n\n", event)
	}
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
}

func TestIntegration_ResponsesRootToolLoopAndHistoryReplay(t *testing.T) {
	var mu sync.Mutex
	var rootRequests [][]byte
	toolCalls := 0
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var request struct {
			Model string `json:"model"`
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		}
		require.NoError(t, json.Unmarshal(raw, &request))
		if len(request.Tools) == 1 && request.Tools[0].Name == agent.SuggestFollowUpsTool {
			writeIntegrationResponses(w, integrationResponsesTerminal("completed", []any{}))
			return
		}
		if request.Model == scriptedTitleModel {
			writeIntegrationResponses(w,
				integrationResponsesEvent("response.output_text.delta", map[string]any{"item_id": "title-msg", "delta": "Responses Title"}),
				integrationResponsesTerminal("completed", []any{}),
			)
			return
		}

		mu.Lock()
		rootRequests = append(rootRequests, raw)
		attempt := len(rootRequests)
		mu.Unlock()
		switch attempt {
		case 1:
			writeIntegrationResponses(w, integrationResponsesTerminal("completed", []any{
				map[string]any{
					"id": "fc-integration", "type": "function_call", "call_id": "call-integration",
					"name": "echo", "arguments": `{"input":"hello"}`,
				},
			}))
		case 2:
			writeIntegrationResponses(w,
				integrationResponsesEvent("response.output_text.delta", map[string]any{"item_id": "answer-1", "delta": "result was hello"}),
				integrationResponsesTerminal("completed", []any{}),
			)
		default:
			writeIntegrationResponses(w,
				integrationResponsesEvent("response.output_text.delta", map[string]any{"item_id": "answer-2", "delta": "I remember"}),
				integrationResponsesTerminal("completed", []any{}),
			)
		}
	}))
	defer gateway.Close()

	baseReg := tool.NewRegistry()
	require.NoError(t, baseReg.Register(&tool.ToolSpec{
		Name:           "echo",
		Description:    "echo the input",
		ParametersJSON: json.RawMessage(`{"type":"object","properties":{"input":{"type":"string"}},"required":["input"]}`),
		Execute: func(_ context.Context, args json.RawMessage) (any, error) {
			var input struct {
				Input string `json:"input"`
			}
			if err := json.Unmarshal(args, &input); err != nil {
				return nil, err
			}
			toolCalls++
			return input.Input, nil
		},
	}))
	client := agent.NewResponsesClient(config.OpenAIConfig{BaseURL: gateway.URL + "/v1", APIKey: "test"})
	env := newTestEnvWithRegistry(t, client, baseReg, []string{"echo"})
	token := authToken(t, defaultUserID)

	response := env.postMessage(`{"content":"say hello"}`, token)
	require.Equal(t, http.StatusOK, response.Code, "body: %s", response.Body.String())
	assert.Contains(t, response.Body.String(), "result was hello")
	assert.Equal(t, 1, toolCalls)
	env.waitForPersistedTurn(t, defaultSessionID, 4)
	require.Eventually(t, func() bool {
		env.mysqlFake.mu.Lock()
		defer env.mysqlFake.mu.Unlock()
		return env.mysqlFake.titles[defaultSessionID].Title == "Responses Title"
	}, 2*time.Second, 10*time.Millisecond)

	response = env.postMessage(`{"content":"what did I ask"}`, token)
	require.Equal(t, http.StatusOK, response.Code, "body: %s", response.Body.String())
	assert.Contains(t, response.Body.String(), "I remember")
	env.waitForPersistedTurn(t, defaultSessionID, 6)

	mu.Lock()
	requests := append([][]byte(nil), rootRequests...)
	mu.Unlock()
	require.Equal(t, 3, len(requests), "root request bodies: %s", requests)
	for _, raw := range requests {
		var body map[string]any
		require.NoError(t, json.Unmarshal(raw, &body))
		assert.NotContains(t, body, "previous_response_id")
		assert.NotContains(t, body, "conversation")
	}
	var first map[string]any
	require.NoError(t, json.Unmarshal(requests[0], &first))
	tools := first["tools"].([]any)
	require.NotEmpty(t, tools)
	assert.Equal(t, "echo", tools[0].(map[string]any)["name"])
	assert.NotContains(t, tools[0], "function")

	var secondTurn map[string]any
	require.NoError(t, json.Unmarshal(requests[2], &secondTurn))
	input := secondTurn["input"].([]any)
	var historicalCall, historicalOutput map[string]any
	for _, raw := range input {
		item := raw.(map[string]any)
		if item["call_id"] != "call-integration" {
			continue
		}
		switch item["type"] {
		case "function_call":
			historicalCall = item
		case "function_call_output":
			historicalOutput = item
		}
	}
	require.NotNil(t, historicalCall, "rebuilt history must contain the original function_call")
	require.NotNil(t, historicalOutput, "rebuilt history must contain its function_call_output")
	assert.Equal(t, "echo", historicalCall["name"])
	assert.Equal(t, `{"input":"hello"}`, historicalCall["arguments"])
	assert.JSONEq(t, `{"status":0,"result":"hello"}`, historicalOutput["output"].(string))
}
