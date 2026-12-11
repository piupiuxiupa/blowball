package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/sessionlog"
	"github.com/lush/blowball/pkg/stream"
)

func newPurposeClient(baseURL string) *OpenAIClient {
	return &OpenAIClient{client: openai.NewClient(
		option.WithAPIKey("test-key"), option.WithBaseURL(baseURL+"/v1"), option.WithMaxRetries(0),
	)}
}

func llmRequestPurposes(events []model.SessionLogEvent) []model.SessionLogPurpose {
	var purposes []model.SessionLogPurpose
	for _, event := range events {
		if event.EventType == model.SessionLogEventLLMRequest {
			purposes = append(purposes, event.Purpose)
		}
	}
	return purposes
}

func TestSessionCaptureRetryPurpose(t *testing.T) {
	gateway := newTestGateway(t, func(w http.ResponseWriter, attempt int) {
		if attempt == 1 {
			http.Error(w, `{"error":{"message":"temporary"}}`, http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseSuccessBody))
	})
	ctx, sink := withSessionRecorder(t.Context())
	ctx = sessionlog.WithScope(ctx, sessionlog.Scope{Purpose: model.SessionLogPurposeMain})
	hub := stream.NewHub(16)
	defer hub.Close()
	client := newPurposeClient(gateway.server.URL)

	_, _, err := streamChatWithRetry(ctx, client, hub, "Confucius", LLMRequest{Model: "gpt-test"}, config.AgentRetryConfig{
		Enabled: true, MaxAttempts: 2, InitialBackoff: time.Millisecond,
	}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, []model.SessionLogPurpose{model.SessionLogPurposeMain, model.SessionLogPurposeRetry}, llmRequestPurposes(sink.Events()))
}

func TestSessionCaptureLengthContinuationPurpose(t *testing.T) {
	first := `data: {"id":"chatcmpl-length","created":1700000000,"model":"gpt-test","choices":[{"index":0,"delta":{"content":"part"},"finish_reason":"length"}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}

data: [DONE]

`
	gateway := newTestGateway(t, func(w http.ResponseWriter, attempt int) {
		w.Header().Set("Content-Type", "text/event-stream")
		if attempt == 1 {
			_, _ = w.Write([]byte(first))
			return
		}
		_, _ = w.Write([]byte(sseSuccessBody))
	})
	ctx, sink := withSessionRecorder(t.Context())
	ctx = sessionlog.WithScope(ctx, sessionlog.Scope{Purpose: model.SessionLogPurposeMain})
	hub := stream.NewHub(16)
	defer hub.Close()
	client := newPurposeClient(gateway.server.URL)
	round := []Message{{Role: "user", Content: "hi"}}

	_, err := runLLMRound(ctx, client, hub, "Confucius", LLMRequest{
		Model: "gpt-test", Messages: round, MaxCompletionTokens: 10,
	}, &round, modelcatalog.LengthContinue{ExpandStep: 100, MaxRetries: 1}, config.AgentRetryConfig{},
		func(messages []Message) []Message { return messages }, nil, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, []model.SessionLogPurpose{model.SessionLogPurposeMain, model.SessionLogPurposeLengthContinuation}, llmRequestPurposes(sink.Events()))
}

func TestSessionCaptureWrapUpPurpose(t *testing.T) {
	gateway := newTestGateway(t, func(w http.ResponseWriter, _ int) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseSuccessBody))
	})
	ctx, sink := withSessionRecorder(t.Context())
	hub := stream.NewHub(16)
	defer hub.Close()
	client := newPurposeClient(gateway.server.URL)
	round := []Message{{Role: "user", Content: "hi"}}

	_, _, err := runWrapUpRound(ctx, client, "Confucius", hub, LLMRequest{Model: "gpt-test"}, &round,
		modelcatalog.LengthContinue{}, config.AgentRetryConfig{}, func(messages []Message) []Message { return messages })
	require.NoError(t, err)
	assert.Equal(t, []model.SessionLogPurpose{model.SessionLogPurposeRoundCapWrapUp}, llmRequestPurposes(sink.Events()))
}

func TestSessionCaptureFollowUpsPurpose(t *testing.T) {
	body := `data: {"id":"chatcmpl-follow","created":1700000000,"model":"gpt-test","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call-follow","type":"function","function":{"name":"suggest_follow_ups","arguments":"{\"questions\":[\"next\"]}"}}]},"finish_reason":null}]}

data: {"id":"chatcmpl-follow","created":1700000000,"model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}

data: [DONE]

`
	gateway := newTestGateway(t, func(w http.ResponseWriter, _ int) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(body))
	})
	ctx, sink := withSessionRecorder(t.Context())
	client := newPurposeClient(gateway.server.URL)
	c := &Confucius{
		client: client, turn: ModelOverride{Model: "gpt-test"},
		followUpsTools: []byte(`[{"type":"function","function":{"name":"suggest_follow_ups","parameters":{"type":"object"}}}]`),
	}
	total := Usage{}
	byAgent := map[string]Usage{}

	err := c.collectFollowUps(ctx, []Message{{Role: "user", Content: "question"}}, "answer", &total, byAgent)
	require.NoError(t, err)
	assert.Equal(t, []string{"next"}, c.followUps)
	assert.Equal(t, []model.SessionLogPurpose{model.SessionLogPurposeFollowUps}, llmRequestPurposes(sink.Events()))
}

func TestSessionCaptureArtifactIntentPurpose(t *testing.T) {
	gateway := newTestGateway(t, func(w http.ResponseWriter, _ int) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(idleFrame("chatcmpl-intent", `{"needs_artifact":false}`) + idleStopFrame + "data: [DONE]\n\n"))
	})
	ctx, sink := withSessionRecorder(t.Context())
	c := &Confucius{client: newPurposeClient(gateway.server.URL), turn: ModelOverride{Model: "gpt-test"}}

	needed, _, err := c.callArtifactIntent(ctx, "", []Message{{Role: "user", Content: "question"}})
	require.NoError(t, err)
	assert.False(t, needed)
	assert.Equal(t, []model.SessionLogPurpose{model.SessionLogPurposeArtifactIntent}, llmRequestPurposes(sink.Events()))
}

func TestSessionCaptureWebfetchDigestPurpose(t *testing.T) {
	gateway := newTestGateway(t, func(w http.ResponseWriter, _ int) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseSuccessBody))
	})
	ctx, sink := withSessionRecorder(t.Context())
	client := webfetchPromptClient{
		llm: newPurposeClient(gateway.server.URL), entry: modelcatalog.Entry{Name: "gpt-test"},
	}

	answer, err := client.Prompt(ctx, "system", "user", 100)
	require.NoError(t, err)
	assert.Equal(t, "Hello", answer)
	assert.Equal(t, []model.SessionLogPurpose{model.SessionLogPurposeWebfetchDigest}, llmRequestPurposes(sink.Events()))
}

func TestOpenAISessionCaptureIdleTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer func() {
		close(release)
		srv.CloseClientConnections()
		srv.Close()
	}()
	ctx, sink := withSessionRecorder(t.Context())
	client := newIdleWatchdogClient(nil, srv.URL, 50*time.Millisecond)

	_, err := callStreamChat(t, client, ctx)
	require.ErrorIs(t, err, ErrStreamIdleTimeout)
	events := sink.Events()
	require.Len(t, events, 2)
	terminal := events[1]
	assert.Equal(t, model.SessionLogEventLLMError, terminal.EventType)
	assert.Equal(t, model.SessionLogStatusTimeout, terminal.RequestStatus)
	require.NotNil(t, terminal.HTTPStatus)
	assert.Zero(t, *terminal.HTTPStatus)
	assert.Contains(t, terminal.ErrorMessage, "frames=0")
}

func TestResponsesSessionCaptureIdleTimeoutAndCancellation(t *testing.T) {
	t.Run("idle timeout", func(t *testing.T) {
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		defer func() {
			close(release)
			srv.CloseClientConnections()
			srv.Close()
		}()
		client := &ResponsesClient{client: openai.NewClient(
			option.WithAPIKey("test-key"), option.WithBaseURL(srv.URL+"/v1"), option.WithMaxRetries(0),
		), streamIdleTimeout: 50 * time.Millisecond}
		ctx, sink := withSessionRecorder(t.Context())

		_, err := client.StreamChat(ctx, LLMRequest{Model: "deepseek"}, nil, nil)
		require.ErrorIs(t, err, ErrStreamIdleTimeout)
		events := sink.Events()
		require.Len(t, events, 2)
		assert.Equal(t, model.SessionLogEventLLMError, events[1].EventType)
		assert.Equal(t, model.SessionLogStatusTimeout, events[1].RequestStatus)
	})

	t.Run("cancellation", func(t *testing.T) {
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg-1\",\"delta\":\"partial\"}\n\n"))
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		defer func() {
			close(release)
			srv.CloseClientConnections()
			srv.Close()
		}()
		client := &ResponsesClient{client: openai.NewClient(
			option.WithAPIKey("test-key"), option.WithBaseURL(srv.URL+"/v1"), option.WithMaxRetries(0),
		)}
		ctx, sink := withSessionRecorder(t.Context())
		ctx, cancel := context.WithCancel(ctx)

		_, err := client.StreamChat(ctx, LLMRequest{Model: "deepseek"}, func(string) error {
			cancel()
			return nil
		}, nil)
		require.ErrorIs(t, err, context.Canceled)
		require.Eventually(t, func() bool { return len(sink.Events()) == 2 }, 5*time.Second, 20*time.Millisecond)
		terminal := sink.Events()[1]
		assert.Equal(t, model.SessionLogEventLLMResponse, terminal.EventType)
		assert.Equal(t, model.SessionLogStatusCancelled, terminal.RequestStatus)
		assert.Equal(t, "partial", terminal.Content)
	})
}
