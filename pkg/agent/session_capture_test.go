package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/sessionlog"
)

type sessionEventSink struct {
	mu     sync.Mutex
	events []model.SessionLogEvent
}

func (s *sessionEventSink) Append(_ context.Context, event model.SessionLogEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, event)
	return nil
}

func (s *sessionEventSink) Events() []model.SessionLogEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.events)
}

func withSessionRecorder(ctx context.Context) (context.Context, *sessionEventSink) {
	sink := &sessionEventSink{}
	recorder := sessionlog.NewRecorder(sessionlog.Identity{
		UserID: "user-cap", SessionID: "sess-cap", TraceID: "trace-cap", Source: model.SessionSourceInteractive,
	}, sink)
	return sessionlog.WithRecorder(ctx, recorder), sink
}

func TestOpenAISessionCaptureSuccess(t *testing.T) {
	body := strings.Replace(sseSuccessBody, `"total_tokens":9}`, `"total_tokens":9,"prompt_tokens_details":{"cached_tokens":5}}`, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	ctx, sink := withSessionRecorder(captureTestCtx())
	ctx = sessionlog.WithScope(ctx, sessionlog.Scope{Purpose: model.SessionLogPurposeMain, RoundNo: 2, StepNo: 4})
	ctx = sessionlog.WithTurnOptions(ctx, sessionlog.TurnOptions{
		MaxContextTokens: 200000, OutputFormat: "markdown", CiteSources: true, MaxTurnDuration: 2 * time.Hour,
		StreamIdleTimeout: 2 * time.Minute,
		Retry: &sessionlog.RetryOptions{
			Enabled: true, MaxAttempts: 3, InitialBackoff: 100 * time.Millisecond,
			MaxBackoff: time.Second, BudgetTokens: 4096,
		},
	})
	client := newCapturingClient(nil, srv.URL)
	client.streamIdleTimeout = 2 * time.Minute
	resp, err := client.StreamChat(ctx, LLMRequest{
		Model: "gpt-test", Messages: []Message{{Role: "user", Content: "hi"}},
		MaxCompletionTokens: 123, Thinking: true, ReasoningEffort: "high",
	}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "Hello", resp.Content)

	events := sink.Events()
	require.Len(t, events, 2)
	request, response := events[0], events[1]
	assert.Equal(t, model.SessionLogEventLLMRequest, request.EventType)
	assert.Equal(t, model.SessionLogEventLLMResponse, response.EventType)
	assert.NotEmpty(t, request.CallID)
	assert.Equal(t, request.CallID, response.CallID)
	require.NotNil(t, request.CallSeq)
	require.NotNil(t, response.CallSeq)
	assert.Equal(t, *request.CallSeq, *response.CallSeq)
	for _, event := range events {
		assert.Equal(t, "Chongzhi", event.Agent)
		assert.Equal(t, model.SessionLogPurposeMain, event.Purpose)
		require.NotNil(t, event.RoundNo)
		assert.Equal(t, 2, *event.RoundNo)
		require.NotNil(t, event.StepNo)
		assert.Equal(t, 4, *event.StepNo)
		assert.Equal(t, "gpt-test", event.Model)
		assert.Equal(t, "chat_completions", event.Protocol)
		assert.NotContains(t, event.RequestJSON+event.ResponseJSON+event.ConfigJSON, "test-key")
	}
	assert.Contains(t, request.RequestJSON, `"content":"hi"`)
	assert.Contains(t, response.ResponseJSON, "Hello")
	assert.Contains(t, response.ResponseJSON, `"cached_tokens":5`)
	assert.Equal(t, model.SessionLogStatusCompleted, response.RequestStatus)
	assert.Equal(t, "stop", response.FinishReason)
	assert.Equal(t, "Hello", response.Content)
	require.NotNil(t, response.InputTokens)
	assert.Equal(t, int64(7), *response.InputTokens)
	require.NotNil(t, response.CacheReadTokens)
	assert.Equal(t, int64(5), *response.CacheReadTokens)
	require.NotNil(t, response.OutputTokens)
	assert.Equal(t, int64(2), *response.OutputTokens)
	require.NotNil(t, response.TotalTokens)
	assert.Equal(t, int64(9), *response.TotalTokens)
	require.NotNil(t, response.UsageComplete)
	assert.True(t, *response.UsageComplete)
	require.NotNil(t, response.ToolCallCount)
	assert.Zero(t, *response.ToolCallCount)
	require.NotNil(t, response.StartTime)
	require.NotNil(t, response.FirstOutputTime)
	require.NotNil(t, response.EndTime)
	require.NotNil(t, response.DurationMS)
	require.NotNil(t, response.TTFTMS)
	require.NotNil(t, response.GenerationMS)

	var config map[string]any
	require.NoError(t, json.Unmarshal([]byte(response.ConfigJSON), &config))
	assert.Equal(t, float64(123), config["max_completion_tokens"])
	assert.Equal(t, true, config["thinking"])
	assert.Equal(t, "high", config["reasoning_effort"])
	assert.Equal(t, "markdown", response.OutputFormat)
	assert.Equal(t, float64(200000), config["max_context_tokens"])
	assert.Equal(t, "markdown", config["output_format"])
	assert.Equal(t, true, config["cite_sources"])
	assert.Equal(t, float64(2*time.Hour/time.Millisecond), config["max_turn_duration_ms"])
	assert.Equal(t, float64(2*time.Minute/time.Millisecond), config["stream_idle_timeout_ms"])
	retry := config["retry"].(map[string]any)
	assert.Equal(t, true, retry["enabled"])
	assert.Equal(t, float64(3), retry["max_attempts"])
	assert.Equal(t, float64(100), retry["initial_backoff_ms"])
	assert.Equal(t, float64(1000), retry["max_backoff_ms"])
	assert.Equal(t, float64(4096), retry["budget_tokens"])
}

func TestOpenAISessionCaptureToolOnlyOutput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`data: {"id":"chatcmpl-tool","created":1700000000,"model":"gpt-test","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}

data: {"id":"chatcmpl-tool","created":1700000000,"model":"gpt-test","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call-1","type":"function","function":{"name":"lookup","arguments":"{\"x\":"}}]},"finish_reason":null}]}

data: {"id":"chatcmpl-tool","created":1700000000,"model":"gpt-test","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]},"finish_reason":null}]}

data: {"id":"chatcmpl-tool","created":1700000000,"model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}

data: [DONE]

`))
	}))
	defer srv.Close()

	ctx, sink := withSessionRecorder(captureTestCtx())
	client := newCapturingClient(nil, srv.URL)
	resp, err := client.StreamChat(ctx, LLMRequest{Model: "gpt-test"}, nil, nil)
	require.NoError(t, err)
	require.Len(t, resp.ToolCalls, 1)

	events := sink.Events()
	require.Len(t, events, 2)
	response := events[1]
	assert.Equal(t, model.SessionLogEventLLMResponse, response.EventType)
	assert.Equal(t, "tool_calls", response.FinishReason)
	assert.Equal(t, model.SessionLogStatusCompleted, response.RequestStatus)
	require.NotNil(t, response.ToolCallCount)
	assert.Equal(t, 1, *response.ToolCallCount)
	require.NotNil(t, response.FirstOutputTime)
	require.NotNil(t, response.TTFTMS)
	assert.Contains(t, response.ResponseJSON, `"arguments":"{\"x\":1}"`)
}

func TestOpenAISessionCaptureGatewayError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"thinking budget too large"}}`))
	}))
	defer srv.Close()

	ctx, sink := withSessionRecorder(captureTestCtx())
	client := newCapturingClient(nil, srv.URL)
	_, err := client.StreamChat(ctx, LLMRequest{Model: "gpt-test"}, nil, nil)
	require.Error(t, err)

	events := sink.Events()
	require.Len(t, events, 2)
	response := events[1]
	assert.Equal(t, model.SessionLogEventLLMError, response.EventType)
	assert.Equal(t, model.SessionLogStatusFailed, response.RequestStatus)
	require.NotNil(t, response.HTTPStatus)
	assert.Equal(t, http.StatusBadRequest, *response.HTTPStatus)
	assert.Contains(t, response.ErrorMessage, "thinking budget too large")
	assert.Nil(t, response.FirstOutputTime)
	assert.Nil(t, response.TTFTMS)
	assert.Nil(t, response.GenerationMS)
	assert.Nil(t, response.TokensPerSecond)
	require.NotNil(t, response.DurationMS)
	assert.Equal(t, model.SessionLogPurposeUnspecified, response.Purpose)
}

func TestOpenAISessionCaptureCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`data: {"id":"chatcmpl-cap","created":1700000000,"model":"gpt-test","choices":[{"index":0,"delta":{"content":"partial"},"finish_reason":null}]}

`))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, sink := withSessionRecorder(captureTestCtx())
	ctx, cancel := context.WithCancel(ctx)
	client := newCapturingClient(nil, srv.URL)
	_, err := client.StreamChat(ctx, LLMRequest{Model: "gpt-test"}, func(string) error {
		cancel()
		return nil
	}, nil)
	require.ErrorIs(t, err, context.Canceled)
	require.Eventually(t, func() bool { return len(sink.Events()) == 2 }, 5*time.Second, 20*time.Millisecond)

	response := sink.Events()[1]
	assert.Equal(t, model.SessionLogEventLLMResponse, response.EventType)
	assert.Equal(t, model.SessionLogStatusCancelled, response.RequestStatus)
	assert.Equal(t, "partial", response.Content)
	assert.NotNil(t, response.FirstOutputTime)
}

func TestSessionCaptureTimingMetrics(t *testing.T) {
	start := time.Date(2026, time.December, 10, 8, 0, 0, 0, time.UTC)
	capture := &sessionCapture{start: start, firstOutput: start.Add(time.Second)}
	event := model.SessionLogEvent{}
	capture.applyTerminalMetrics(&event, Usage{CompletionTokens: 800}, true, start.Add(5*time.Second))

	require.NotNil(t, event.DurationMS)
	assert.Equal(t, int64(5000), *event.DurationMS)
	require.NotNil(t, event.TTFTMS)
	assert.Equal(t, int64(1000), *event.TTFTMS)
	require.NotNil(t, event.GenerationMS)
	assert.Equal(t, int64(4000), *event.GenerationMS)
	require.NotNil(t, event.TokensPerSecond)
	assert.Equal(t, 200.0, *event.TokensPerSecond)
	require.NotNil(t, event.OutputTokens)
	assert.Equal(t, int64(800), *event.OutputTokens)
}

func TestSessionCaptureTimingWithoutOutput(t *testing.T) {
	start := time.Date(2026, time.December, 10, 8, 0, 0, 0, time.UTC)
	capture := &sessionCapture{start: start}
	event := model.SessionLogEvent{}
	capture.applyTerminalMetrics(&event, Usage{}, false, start.Add(5*time.Second))

	require.NotNil(t, event.DurationMS)
	assert.Equal(t, int64(5000), *event.DurationMS)
	assert.Nil(t, event.FirstOutputTime)
	assert.Nil(t, event.TTFTMS)
	assert.Nil(t, event.GenerationMS)
	assert.Nil(t, event.TokensPerSecond)
	assert.Nil(t, event.InputTokens)
	assert.Nil(t, event.CacheReadTokens)
	assert.Nil(t, event.OutputTokens)
	assert.Nil(t, event.TotalTokens)
	require.NotNil(t, event.UsageComplete)
	assert.False(t, *event.UsageComplete)
}

func TestResponsesSessionCaptureSuccess(t *testing.T) {
	terminal := mustJSON(map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"id": "resp-audit", "created_at": 1700000000, "model": "deepseek", "status": "completed", "output": []any{},
			"usage": map[string]any{
				"input_tokens": 11, "output_tokens": 5, "total_tokens": 16,
				"input_tokens_details":  map[string]any{"cached_tokens": 4},
				"output_tokens_details": map[string]any{"reasoning_tokens": 3},
			},
		},
	})
	gateway := newResponsesGateway(t,
		`{"type":"response.reasoning_text.delta","item_id":"reason-1","delta":"think"}`,
		`{"type":"response.output_text.delta","item_id":"msg-1","output_index":0,"delta":"answer"}`,
		terminal,
	)
	ctx, sink := withSessionRecorder(WithAgentName(t.Context(), "Confucius"))
	ctx = sessionlog.WithScope(ctx, sessionlog.Scope{Purpose: model.SessionLogPurposeMain})
	client := newResponsesTestClient(gateway, nil, 0)

	resp, err := client.StreamChat(ctx, LLMRequest{
		Model: "deepseek",
		Messages: []Message{{Role: "user", Content: "look", Images: []MessageImage{{
			AttachmentID: "att-1", MIMEType: "image/png", Data: []byte("image-bytes"),
		}}}},
	}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "answer", resp.Content)

	events := sink.Events()
	require.Len(t, events, 2)
	request, response := events[0], events[1]
	assert.Equal(t, model.SessionLogEventLLMRequest, request.EventType)
	assert.Equal(t, model.SessionLogEventLLMResponse, response.EventType)
	assert.Equal(t, request.CallID, response.CallID)
	assert.Equal(t, "responses", response.Protocol)
	assert.Equal(t, "Confucius", response.Agent)
	assert.Equal(t, model.SessionLogPurposeMain, response.Purpose)
	assert.NotContains(t, request.RequestJSON, "image-bytes")
	assert.NotContains(t, request.RequestJSON, "aW1hZ2UtYnl0ZXM=")
	assert.Contains(t, request.RequestJSON, "image_url_redacted")
	assert.Contains(t, response.ResponseJSON, "answer")
	assert.Contains(t, response.ResponseJSON, `"cached_tokens":4`)
	require.NotNil(t, response.CacheReadTokens)
	assert.Equal(t, int64(4), *response.CacheReadTokens)
	require.NotNil(t, response.ReasoningTokens)
	assert.Equal(t, int64(3), *response.ReasoningTokens)
	require.NotNil(t, response.UsageComplete)
	assert.True(t, *response.UsageComplete)
	require.NotNil(t, response.FirstOutputTime)
	require.NotNil(t, response.TTFTMS)
}

func TestResponsesSessionCaptureToolOnlyOutput(t *testing.T) {
	gateway := newResponsesGateway(t,
		`{"type":"response.output_item.added","output_index":0,"item":{"id":"fc-1","type":"function_call","call_id":"call-1","name":"alpha","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","item_id":"fc-1","output_index":0,"delta":"{\"x\":"}`,
		`{"type":"response.function_call_arguments.delta","item_id":"fc-1","output_index":0,"delta":""}`,
		`{"type":"response.function_call_arguments.delta","item_id":"fc-1","output_index":0,"delta":"1}"}`,
		`{"type":"response.function_call_arguments.done","item_id":"fc-1","output_index":0,"name":"alpha","arguments":"{\"x\":1}"}`,
		responsesTerminalEvent("completed", []any{}),
	)
	ctx, sink := withSessionRecorder(t.Context())
	client := newResponsesTestClient(gateway, nil, 0)

	resp, err := client.StreamChat(ctx, LLMRequest{Model: "deepseek"}, nil, nil)
	require.NoError(t, err)
	require.Len(t, resp.ToolCalls, 1)
	events := sink.Events()
	require.Len(t, events, 2)
	response := events[1]
	require.NotNil(t, response.FirstOutputTime)
	require.NotNil(t, response.TTFTMS)
	require.NotNil(t, response.ToolCallCount)
	assert.Equal(t, 1, *response.ToolCallCount)
	assert.Equal(t, "tool_calls", response.FinishReason)
}

func TestResponsesSessionCaptureFailurePreservesUsage(t *testing.T) {
	gateway := newResponsesGateway(t, responsesTerminalEvent("failed", []any{}))
	ctx, sink := withSessionRecorder(t.Context())
	client := newResponsesTestClient(gateway, nil, 0)

	_, err := client.StreamChat(ctx, LLMRequest{Model: "deepseek"}, nil, nil)
	require.Error(t, err)

	events := sink.Events()
	require.Len(t, events, 2)
	terminal := events[1]
	assert.Equal(t, model.SessionLogEventLLMError, terminal.EventType)
	assert.Equal(t, model.SessionLogStatusFailed, terminal.RequestStatus)
	require.NotNil(t, terminal.InputTokens)
	assert.Equal(t, int64(11), *terminal.InputTokens)
	require.NotNil(t, terminal.OutputTokens)
	assert.Equal(t, int64(5), *terminal.OutputTokens)
	require.NotNil(t, terminal.TotalTokens)
	assert.Equal(t, int64(16), *terminal.TotalTokens)
	require.NotNil(t, terminal.ReasoningTokens)
	assert.Equal(t, int64(3), *terminal.ReasoningTokens)
	assert.Nil(t, terminal.CacheReadTokens)
	require.NotNil(t, terminal.UsageComplete)
	assert.False(t, *terminal.UsageComplete)
}

func TestResponsesSessionCaptureTerminalFailures(t *testing.T) {
	tests := []struct {
		name       string
		events     []string
		wantType   model.SessionLogEventType
		wantStatus model.SessionLogRequestStatus
		wantFinish string
		wantError  string
	}{
		{
			name: "length is a completed request", events: []string{
				`{"type":"response.output_text.delta","item_id":"msg-1","delta":"partial"}`,
				responsesTerminalEvent("incomplete", []any{}),
			},
			wantType: model.SessionLogEventLLMResponse, wantStatus: model.SessionLogStatusCompleted, wantFinish: "length",
		},
		{
			name: "provider failed", events: []string{responsesTerminalEvent("failed", []any{})},
			wantType: model.SessionLogEventLLMError, wantStatus: model.SessionLogStatusFailed, wantError: "provider failed",
		},
		{
			name: "EOF before terminal", events: []string{
				`{"type":"response.output_text.delta","item_id":"msg-1","delta":"partial"}`,
			},
			wantType: model.SessionLogEventLLMError, wantStatus: model.SessionLogStatusFailed, wantError: "without a terminal response",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gateway := newResponsesGateway(t, tt.events...)
			ctx, sink := withSessionRecorder(t.Context())
			client := newResponsesTestClient(gateway, nil, 0)
			_, _ = client.StreamChat(ctx, LLMRequest{Model: "deepseek"}, nil, nil)

			events := sink.Events()
			require.Len(t, events, 2)
			terminal := events[1]
			assert.Equal(t, tt.wantType, terminal.EventType)
			assert.Equal(t, tt.wantStatus, terminal.RequestStatus)
			assert.Equal(t, tt.wantFinish, terminal.FinishReason)
			if tt.wantError != "" {
				assert.Contains(t, terminal.ErrorMessage, tt.wantError)
			}
		})
	}
}
