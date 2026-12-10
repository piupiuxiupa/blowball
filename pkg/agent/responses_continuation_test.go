package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/stream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesLengthContinuation_ExpandsActualBudgetAndAccumulates(t *testing.T) {
	gateway := newTestGateway(t, func(w http.ResponseWriter, attempt int) {
		if attempt < 3 {
			writeResponsesGateway(
				mustJSON(map[string]any{"type": "response.output_text.delta", "item_id": "msg", "delta": string(rune('a' + attempt - 1))}),
				responsesTerminalEvent("incomplete", []any{}),
			)(w, attempt)
			return
		}
		writeResponsesGateway(
			`{"type":"response.output_text.delta","item_id":"msg","delta":"c"}`,
			responsesTerminalEvent("completed", []any{}),
		)(w, attempt)
	})
	sink := &fakeCaptureSink{}
	client := newResponsesTestClient(gateway, sink, 0)
	round := []Message{{Role: "user", Content: "write"}}
	req := LLMRequest{Model: "deepseek", Messages: round, MaxCompletionTokens: 8192}
	result, err := runLLMRound(t.Context(), client, stream.NewHub(64), "root", req, &round,
		modelcatalog.LengthContinue{ExpandStep: 8192, MaxRetries: 2}, config.AgentRetryConfig{},
		func(messages []Message) []Message { return messages }, nil, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "abc", result.Content)
	assert.Equal(t, "stop", result.Resp.FinishReason)
	assert.False(t, result.LengthHit)
	assert.Equal(t, 48, result.Usage.TotalTokens)
	assert.Equal(t, 16, result.Resp.Usage.TotalTokens)

	for i, expected := range []int{8192, 16384, 24576} {
		wireReq := gateway.nextRequest(t)
		body := decodeResponsesRequest(t, wireReq)
		assert.Equal(t, float64(expected), body["max_output_tokens"], "attempt %d", i+1)
		assert.NotContains(t, body, "max_tokens")
		assert.NotContains(t, body, "max_completion_tokens")
	}

	records := sink.snapshot()
	require.Len(t, records, 6)
	for i, expected := range []int{8192, 16384, 24576} {
		record := records[i*2]
		assert.Equal(t, rawKindRequest, record.Kind)
		var captured map[string]any
		require.NoError(t, json.Unmarshal([]byte(record.Raw), &captured))
		assert.Equal(t, float64(expected), captured["max_output_tokens"])
	}
}

func TestResponsesLengthContinuation_ToolTriageReplaysEveryCallResult(t *testing.T) {
	gateway := newTestGateway(t, func(w http.ResponseWriter, attempt int) {
		if attempt == 1 {
			writeResponsesGateway(
				`{"type":"response.output_item.added","output_index":0,"item":{"id":"fc-ok","type":"function_call","call_id":"call-ok","name":"lookup","arguments":""}}`,
				`{"type":"response.function_call_arguments.done","item_id":"fc-ok","output_index":0,"name":"lookup","arguments":"{\"q\":\"ok\"}"}`,
				`{"type":"response.output_item.added","output_index":1,"item":{"id":"fc-cut","type":"function_call","call_id":"call-cut","name":"lookup","arguments":""}}`,
				`{"type":"response.function_call_arguments.delta","item_id":"fc-cut","output_index":1,"delta":"{\"q\":"}`,
				responsesTerminalEvent("incomplete", []any{}),
			)(w, attempt)
			return
		}
		writeResponsesGateway(
			`{"type":"response.output_text.delta","item_id":"msg","delta":"done"}`,
			responsesTerminalEvent("completed", []any{}),
		)(w, attempt)
	})
	client := newResponsesTestClient(gateway, nil, 0)
	round := []Message{{Role: "user", Content: "question"}}
	var dispatched []string
	result, err := runLLMRound(t.Context(), client, stream.NewHub(64), "root", LLMRequest{
		Model: "deepseek", Messages: round, MaxCompletionTokens: 100,
	}, &round, modelcatalog.LengthContinue{ExpandStep: 100, MaxRetries: 1}, config.AgentRetryConfig{},
		func(messages []Message) []Message { return messages },
		func(_ context.Context, calls []ToolCall, _ int) {
			for _, call := range calls {
				dispatched = append(dispatched, call.ID)
				round = append(round, Message{Role: "tool", ToolCallID: call.ID, Name: call.Function.Name, Content: "real result"})
			}
		}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "done", result.Content)
	assert.Equal(t, []string{"call-ok"}, dispatched)

	_ = gateway.nextRequest(t) // initial request
	body := decodeResponsesRequest(t, gateway.nextRequest(t))
	input := body["input"].([]any)
	outputs := make(map[string]string)
	calls := make(map[string]string)
	for _, raw := range input {
		item := raw.(map[string]any)
		switch item["type"] {
		case "function_call":
			calls[item["call_id"].(string)] = item["arguments"].(string)
		case "function_call_output":
			outputs[item["call_id"].(string)] = item["output"].(string)
		}
	}
	assert.Equal(t, `{"q":"ok"}`, calls["call-ok"])
	assert.Equal(t, `{"q":`, calls["call-cut"])
	assert.Equal(t, "real result", outputs["call-ok"])
	assert.Contains(t, outputs["call-cut"], "truncated")
}
