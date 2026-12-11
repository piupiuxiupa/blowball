package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/stream"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func responsesTerminalEvent(status string, output []any) string {
	response := map[string]any{
		"id": "resp-test", "created_at": 1700000000, "model": "deepseek", "status": status,
		"output": output,
		"usage": map[string]any{
			"input_tokens": 11, "output_tokens": 5, "total_tokens": 16,
			"output_tokens_details": map[string]any{"reasoning_tokens": 3},
		},
	}
	if status == "failed" {
		response["error"] = map[string]any{"code": "server_error", "message": "provider failed"}
	}
	if status == "incomplete" {
		response["incomplete_details"] = map[string]any{"reason": "max_output_tokens"}
	}
	return mustJSON(map[string]any{"type": "response." + status, "response": response})
}

func writeResponsesGateway(events ...string) func(http.ResponseWriter, int) {
	return func(w http.ResponseWriter, _ int) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range events {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", event)
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}
}

func newResponsesGateway(t *testing.T, events ...string) *testGateway {
	t.Helper()
	return newTestGateway(t, writeResponsesGateway(events...))
}

func newResponsesTestClient(gateway *testGateway, sink RawCaptureSink, idle time.Duration) *ResponsesClient {
	return &ResponsesClient{
		client: openai.NewClient(
			option.WithAPIKey("sk-responses-test"),
			option.WithBaseURL(gateway.server.URL+"/v1"),
			option.WithMaxRetries(0),
		),
		sink: sink, streamIdleTimeout: idle,
	}
}

func decodeResponsesRequest(t *testing.T, req gatewayRequest) map[string]any {
	t.Helper()
	require.NoError(t, req.err)
	var body map[string]any
	require.NoError(t, json.Unmarshal(req.body, &body))
	return body
}

func TestResponsesClient_RequestConversionAndTextStreaming(t *testing.T) {
	gateway := newResponsesGateway(t,
		`{"type":"response.reasoning_text.delta","item_id":"reason-1","delta":"think"}`,
		`{"type":"response.reasoning_text.delta","item_id":"reason-1","delta":"ing"}`,
		`{"type":"response.output_text.delta","item_id":"msg-1","output_index":0,"delta":"first "}`,
		`{"type":"response.output_text.delta","item_id":"msg-2","output_index":1,"delta":"second"}`,
		responsesTerminalEvent("completed", []any{}),
	)
	sink := &fakeCaptureSink{}
	client := newResponsesTestClient(gateway, sink, 0)
	var tokens, reasoning []string
	resp, err := client.StreamChat(t.Context(), LLMRequest{
		Model: "deepseek",
		Messages: []Message{
			{Role: "system", Content: "follow rules"},
			{Role: "assistant", Content: "prior answer", ReasoningContent: "not a native reasoning item"},
			{Role: "user", Content: "look", Images: []MessageImage{{
				AttachmentID: "att-1", MIMEType: "image/png", Data: []byte("image-bytes"),
			}}},
		},
		Tools:               []byte(`[{"type":"function","function":{"name":"lookup","description":"find data","strict":true,"parameters":{"type":"object","properties":{"q":{"type":"string"}}}}}]`),
		MaxCompletionTokens: 1234,
		Thinking:            true,
		ReasoningEffort:     "high",
		ResponseFormat:      json.RawMessage(`{"type":"json_schema","json_schema":{"name":"answer","strict":true,"schema":{"type":"object","properties":{"ok":{"type":"boolean"}}}}}`),
	}, func(token string) error {
		tokens = append(tokens, token)
		return nil
	}, func(token string) error {
		reasoning = append(reasoning, token)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, "stop", resp.FinishReason)
	assert.Equal(t, "first second", resp.Content)
	assert.Equal(t, "thinking", resp.ReasoningContent)
	assert.Equal(t, []string{"first ", "second"}, tokens)
	assert.Equal(t, []string{"think", "ing"}, reasoning)
	assert.Equal(t, Usage{PromptTokens: 11, CompletionTokens: 5, TotalTokens: 16, ReasoningTokens: 3}, resp.Usage)

	wireReq := gateway.nextRequest(t)
	assert.Equal(t, "/v1/responses", wireReq.path)
	assert.Equal(t, "Bearer sk-responses-test", wireReq.authorization)
	body := decodeResponsesRequest(t, wireReq)
	assert.Equal(t, "deepseek", body["model"])
	assert.Equal(t, "follow rules", body["instructions"])
	assert.Equal(t, float64(1234), body["max_output_tokens"])
	assert.NotContains(t, body, "max_tokens")
	assert.NotContains(t, body, "max_completion_tokens")
	assert.NotContains(t, body, "previous_response_id")
	assert.Equal(t, "high", body["reasoning"].(map[string]any)["effort"])
	format := body["text"].(map[string]any)["format"].(map[string]any)
	assert.Equal(t, "json_schema", format["type"])
	assert.Equal(t, "answer", format["name"])
	assert.Equal(t, true, format["strict"])
	assert.Contains(t, format["schema"], "properties")
	tools := body["tools"].([]any)
	require.Len(t, tools, 1)
	tool := tools[0].(map[string]any)
	assert.Equal(t, "function", tool["type"])
	assert.Equal(t, "lookup", tool["name"])
	assert.Equal(t, "find data", tool["description"])
	assert.NotContains(t, tool, "function")
	assert.Contains(t, tool["parameters"], "properties")

	input := body["input"].([]any)
	require.Len(t, input, 2)
	assistant := input[0].(map[string]any)
	assert.Equal(t, "assistant", assistant["role"])
	assert.Equal(t, "output_text", assistant["content"].([]any)[0].(map[string]any)["type"])
	user := input[1].(map[string]any)
	parts := user["content"].([]any)
	require.Len(t, parts, 2)
	assert.Equal(t, "input_text", parts[0].(map[string]any)["type"])
	assert.Equal(t, "look", parts[0].(map[string]any)["text"])
	assert.Equal(t, "input_image", parts[1].(map[string]any)["type"])
	assert.Contains(t, parts[1].(map[string]any)["image_url"], ";base64,")
	assert.NotContains(t, body, "encrypted_content")
	assert.NotContains(t, body, "reasoning_content")

	records := sink.snapshot()
	require.Len(t, records, 2)
	assert.Equal(t, rawKindRequest, records[0].Kind)
	assert.Equal(t, rawKindResponse, records[1].Kind)
	assert.NotContains(t, records[0].Raw, "image-bytes")
	assert.NotContains(t, records[0].Raw, "aW1hZ2UtYnl0ZXM=")
	assert.Contains(t, records[0].Raw, "image_url_redacted")
	assert.Contains(t, records[0].Raw, "att-1")
	assert.Contains(t, records[1].Raw, "first second")
	for _, record := range records {
		assert.NotEqual(t, "chunk", record.Kind)
		assert.NotContains(t, record.Raw, "sk-responses-test")
		assert.NotContains(t, record.Raw, "Authorization")
	}
}

func TestResponsesClient_ToolStrictMode(t *testing.T) {
	tests := []struct {
		name   string
		strict string
		want   bool
	}{
		{name: "unspecified defaults to non-strict", want: false},
		{name: "explicit true is preserved", strict: `,"strict":true`, want: true},
		{name: "explicit false is preserved", strict: `,"strict":false`, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gateway := newResponsesGateway(t, responsesTerminalEvent("completed", []any{}))
			client := newResponsesTestClient(gateway, nil, 0)
			tools := []byte(`[{"type":"function","function":{"name":"scheduled_task_update","description":"update only supplied fields"` + tt.strict + `,"parameters":{"type":"object","properties":{"status":{"type":"string"}},"required":[]}}}]`)

			_, err := client.StreamChat(t.Context(), LLMRequest{Model: "deepseek", Tools: tools}, nil, nil)
			require.NoError(t, err)

			body := decodeResponsesRequest(t, gateway.nextRequest(t))
			wireTools, ok := body["tools"].([]any)
			require.True(t, ok)
			require.Len(t, wireTools, 1)
			function, ok := wireTools[0].(map[string]any)
			require.True(t, ok)
			strict, ok := function["strict"].(bool)
			require.True(t, ok, "strict must be sent explicitly")
			assert.Equal(t, tt.want, strict)
		})
	}
}

func TestResponsesClient_StatelessToolReplay(t *testing.T) {
	gateway := newResponsesGateway(t, responsesTerminalEvent("completed", []any{}))
	client := newResponsesTestClient(gateway, nil, 0)
	_, err := client.StreamChat(t.Context(), LLMRequest{
		Model: "deepseek",
		Messages: []Message{
			{Role: "system", Content: "rules"},
			{Role: "user", Content: "question"},
			{Role: "assistant", Content: "checking", ReasoningContent: "display only", ToolCalls: []ToolCall{{
				ID: "call-9", Function: ToolCallFunction{Name: "lookup", Arguments: `{"q":"answer"}`},
			}}},
			{Role: "tool", ToolCallID: "call-9", Name: "lookup", Content: `{"result":42}`},
			{Role: "user", Content: "continue"},
		},
	}, nil, nil)
	require.NoError(t, err)
	body := decodeResponsesRequest(t, gateway.nextRequest(t))
	assert.NotContains(t, body, "previous_response_id")
	assert.NotContains(t, body, "conversation")
	input := body["input"].([]any)
	require.Len(t, input, 5)
	assert.Equal(t, "message", input[0].(map[string]any)["type"])
	assert.Equal(t, "message", input[1].(map[string]any)["type"])
	call := input[2].(map[string]any)
	assert.Equal(t, "function_call", call["type"])
	assert.Equal(t, "call-9", call["call_id"])
	assert.Equal(t, "lookup", call["name"])
	assert.Equal(t, `{"q":"answer"}`, call["arguments"])
	output := input[3].(map[string]any)
	assert.Equal(t, "function_call_output", output["type"])
	assert.Equal(t, "call-9", output["call_id"])
	assert.Equal(t, `{"result":42}`, output["output"])
	assert.Equal(t, "continue", input[4].(map[string]any)["content"].([]any)[0].(map[string]any)["text"])
	assert.NotContains(t, body, "reasoning_content")
}

func TestResponsesClient_RejectsUnrepresentableRequest(t *testing.T) {
	tests := []struct {
		name string
		req  LLMRequest
		want string
	}{
		{name: "unknown role", req: LLMRequest{Messages: []Message{{Role: "moderator", Content: "x"}}}, want: "unsupported message role"},
		{name: "images on assistant", req: LLMRequest{Messages: []Message{{Role: "assistant", Images: []MessageImage{{Data: []byte("x")}}}}}, want: "cannot carry images"},
		{name: "non-function tool", req: LLMRequest{Tools: []byte(`[{"type":"web_search"}]`)}, want: "unsupported type"},
		{name: "missing tool type", req: LLMRequest{Tools: []byte(`[{"function":{"name":"x"}}]`)}, want: "unsupported type"},
		{name: "invalid tool JSON", req: LLMRequest{Tools: []byte(`{`)}, want: "parse tools"},
		{name: "tool result without call id", req: LLMRequest{Messages: []Message{{Role: "tool", Content: "x"}}}, want: "requires tool_call_id"},
		{name: "assistant call without id", req: LLMRequest{Messages: []Message{{Role: "assistant", ToolCalls: []ToolCall{{Function: ToolCallFunction{Name: "x"}}}}}}, want: "requires call_id"},
		{name: "unsupported response format", req: LLMRequest{ResponseFormat: json.RawMessage(`{"type":"json_object"}`)}, want: "response_format"},
		{name: "non-object schema", req: LLMRequest{ResponseFormat: json.RawMessage(`{"type":"json_schema","json_schema":{"name":"x","schema":true}}`)}, want: "must be an object"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := buildResponsesRequest(tt.req)
			require.Error(t, err)
			assert.ErrorContains(t, err, tt.want)
		})
	}
}

func TestResponsesClient_NonThinkingOmitsReasoning(t *testing.T) {
	gateway := newResponsesGateway(t, responsesTerminalEvent("completed", []any{}))
	client := newResponsesTestClient(gateway, nil, 0)
	_, err := client.StreamChat(t.Context(), LLMRequest{
		Model: "deepseek", Messages: []Message{{Role: "user", Content: "hi"}},
		MaxCompletionTokens: 99, ReasoningEffort: "high",
	}, nil, nil)
	require.NoError(t, err)
	body := decodeResponsesRequest(t, gateway.nextRequest(t))
	assert.NotContains(t, body, "reasoning")
	assert.Equal(t, float64(99), body["max_output_tokens"])
	assert.NotContains(t, body, "max_tokens")
	assert.NotContains(t, body, "max_completion_tokens")
}

func TestResponsesClient_FunctionCallAggregation(t *testing.T) {
	gateway := newResponsesGateway(t,
		`{"type":"response.output_item.added","output_index":0,"item":{"id":"fc-1","type":"function_call","call_id":"call-1","name":"alpha","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","item_id":"fc-1","output_index":0,"delta":"{\"x\":"}`,
		`{"type":"response.function_call_arguments.delta","item_id":"fc-1","output_index":0,"delta":""}`,
		`{"type":"response.function_call_arguments.delta","item_id":"fc-1","output_index":0,"delta":"1}"}`,
		`{"type":"response.function_call_arguments.done","item_id":"fc-1","output_index":0,"name":"alpha","arguments":"{\"x\":1}"}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"id":"fc-2","type":"function_call","call_id":"call-2","name":"beta","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","item_id":"fc-2","output_index":1,"delta":"{\"y\":2}"}`,
		`{"type":"response.output_item.done","output_index":1,"item":{"id":"fc-2","type":"function_call","call_id":"call-2","name":"beta","arguments":"{\"y\":2}"}}`,
		responsesTerminalEvent("completed", []any{}),
	)
	client := newResponsesTestClient(gateway, nil, 0)
	resp, err := client.StreamChat(t.Context(), LLMRequest{Model: "deepseek"}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "tool_calls", resp.FinishReason)
	require.Len(t, resp.ToolCalls, 2)
	assert.Equal(t, "call-1", resp.ToolCalls[0].ID)
	assert.Equal(t, "alpha", resp.ToolCalls[0].Function.Name)
	assert.JSONEq(t, `{"x":1}`, resp.ToolCalls[0].Function.Arguments)
	assert.Equal(t, "call-2", resp.ToolCalls[1].ID)
	assert.Equal(t, "beta", resp.ToolCalls[1].Function.Name)
	assert.JSONEq(t, `{"y":2}`, resp.ToolCalls[1].Function.Arguments)
}

func TestResponsesClient_CompletedOutputFunctionCall(t *testing.T) {
	gateway := newResponsesGateway(t, responsesTerminalEvent("completed", []any{
		map[string]any{
			"id": "fc-terminal", "type": "function_call", "call_id": "call-terminal",
			"name": "lookup", "arguments": `{"q":"answer"}`,
		},
	}))
	client := newResponsesTestClient(gateway, nil, 0)
	resp, err := client.StreamChat(t.Context(), LLMRequest{Model: "deepseek"}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "tool_calls", resp.FinishReason)
	require.Len(t, resp.ToolCalls, 1)
	assert.Equal(t, "call-terminal", resp.ToolCalls[0].ID)
	assert.Equal(t, "lookup", resp.ToolCalls[0].Function.Name)
	assert.JSONEq(t, `{"q":"answer"}`, resp.ToolCalls[0].Function.Arguments)
}

func TestResponsesClient_IncompleteLengthRetainsPartialOutputAndCall(t *testing.T) {
	gateway := newResponsesGateway(t,
		`{"type":"response.output_text.delta","item_id":"msg-1","delta":"partial"}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"id":"fc-1","type":"function_call","call_id":"call-1","name":"alpha","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","item_id":"fc-1","output_index":1,"delta":"{\"x\":"}`,
		responsesTerminalEvent("incomplete", []any{}),
	)
	client := newResponsesTestClient(gateway, nil, 0)
	resp, err := client.StreamChat(t.Context(), LLMRequest{Model: "deepseek"}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "length", resp.FinishReason)
	assert.Equal(t, "partial", resp.Content)
	assert.Equal(t, Usage{PromptTokens: 11, CompletionTokens: 5, TotalTokens: 16, ReasoningTokens: 3}, resp.Usage)
	require.Len(t, resp.ToolCalls, 1)
	assert.Equal(t, "call-1", resp.ToolCalls[0].ID)
	assert.Equal(t, `{"x":`, resp.ToolCalls[0].Function.Arguments)
	assert.False(t, json.Valid([]byte(resp.ToolCalls[0].Function.Arguments)))
	assert.False(t, shouldDispatchToolCalls(t.Context(), resp))
}

func TestResponsesClient_FailedResponseIsAnError(t *testing.T) {
	sink := &fakeCaptureSink{}
	gateway := newResponsesGateway(t,
		`{"type":"response.output_text.delta","item_id":"msg-1","delta":"partial"}`,
		responsesTerminalEvent("failed", []any{}),
	)
	client := newResponsesTestClient(gateway, sink, 0)
	resp, err := client.StreamChat(t.Context(), LLMRequest{Model: "deepseek"}, nil, nil)
	require.Error(t, err)
	assert.ErrorContains(t, err, "server_error")
	assert.ErrorContains(t, err, "provider failed")
	assert.Empty(t, resp.FinishReason)
	assert.Equal(t, "partial", resp.Content)
	assert.Equal(t, 16, resp.Usage.TotalTokens)
	records := sink.snapshot()
	require.Len(t, records, 2)
	assert.Equal(t, rawKindError, records[1].Kind)
	assert.Contains(t, records[1].Raw, "provider failed")
}

func TestResponsesClient_IncompleteContentFilterIsAnError(t *testing.T) {
	terminal := mustJSON(map[string]any{
		"type": "response.incomplete",
		"response": map[string]any{
			"id": "resp-filter", "status": "incomplete", "output": []any{},
			"incomplete_details": map[string]any{"reason": "content_filter"},
		},
	})
	gateway := newResponsesGateway(t, terminal)
	client := newResponsesTestClient(gateway, nil, 0)
	_, err := client.StreamChat(t.Context(), LLMRequest{Model: "deepseek"}, nil, nil)
	require.Error(t, err)
	assert.ErrorContains(t, err, "content_filter")
}

func TestResponsesClient_StreamErrorEventIsAnError(t *testing.T) {
	gateway := newResponsesGateway(t, `{"type":"error","code":"rate_limit_exceeded","message":"slow down"}`)
	client := newResponsesTestClient(gateway, nil, 0)
	_, err := client.StreamChat(t.Context(), LLMRequest{Model: "deepseek"}, nil, nil)
	require.Error(t, err)
	assert.ErrorContains(t, err, "rate_limit_exceeded")
	assert.ErrorContains(t, err, "slow down")
}

func TestResponsesClient_GatewayErrorClassificationAndCapture(t *testing.T) {
	tests := []struct {
		name          string
		status        int
		message       string
		wantOverflow  bool
		wantTransient bool
	}{
		{name: "context overflow", status: http.StatusBadRequest, message: "input tokens exceed the model context limit", wantOverflow: true},
		{name: "semantic error", status: http.StatusBadRequest, message: "unknown parameter", wantTransient: false},
		{name: "transient error", status: http.StatusServiceUnavailable, message: "temporary upstream failure", wantTransient: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sink := &fakeCaptureSink{}
			gateway := newTestGateway(t, func(w http.ResponseWriter, _ int) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(mustJSON(map[string]any{"error": map[string]any{"message": tt.message}})))
			})
			client := newResponsesTestClient(gateway, sink, 0)
			_, err := client.StreamChat(t.Context(), LLMRequest{Model: "deepseek"}, nil, nil)
			require.Error(t, err)
			assert.Equal(t, tt.wantOverflow, errors.Is(err, ErrContextOverflow))
			assert.Equal(t, tt.wantTransient, isTransientError(err))
			records := sink.snapshot()
			require.Len(t, records, 2)
			assert.Equal(t, rawKindError, records[1].Kind)
			assert.Equal(t, tt.status, records[1].HTTPStatus)
			assert.Contains(t, records[1].Raw, tt.message)
		})
	}
}

func TestResponsesClient_TransientRetryKeepsProtocolAndConnection(t *testing.T) {
	gateway := newTestGateway(t, func(w http.ResponseWriter, attempt int) {
		if attempt == 1 {
			http.Error(w, `{"error":{"message":"temporary upstream failure"}}`, http.StatusServiceUnavailable)
			return
		}
		writeResponsesGateway(responsesTerminalEvent("completed", []any{}))(w, attempt)
	})
	client := newResponsesTestClient(gateway, nil, 0)
	hub := stream.NewHub(16)
	defer hub.Close()
	resp, _, err := streamChatWithRetry(t.Context(), client, hub, "test", LLMRequest{Model: "deepseek"}, config.AgentRetryConfig{
		Enabled: true, MaxAttempts: 2, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond,
	}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "stop", resp.FinishReason)
	assert.Equal(t, 2, gateway.callCount())
	for range 2 {
		req := gateway.nextRequest(t)
		assert.Equal(t, "/v1/responses", req.path)
		assert.Equal(t, "Bearer sk-responses-test", req.authorization)
		assert.Equal(t, "deepseek", req.model)
	}
}
