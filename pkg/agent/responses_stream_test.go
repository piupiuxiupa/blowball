package agent

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/stream"
)

func TestResponsesClient_ResponseFailedServerErrorRetries(t *testing.T) {
	gateway := newTestGateway(t, func(w http.ResponseWriter, attempt int) {
		if attempt == 1 {
			writeResponsesGateway(responsesTerminalEvent("failed", []any{}))(w, attempt)
			return
		}
		writeResponsesGateway(
			mustJSON(map[string]any{"type": "response.output_text.delta", "item_id": "msg-recovered", "delta": "recovered"}),
			responsesTerminalEvent("completed", []any{}),
		)(w, attempt)
	})
	client := newResponsesTestClient(gateway, nil, 0)
	hub := stream.NewHub(16)
	defer hub.Close()

	response, _, err := streamChatWithRetry(t.Context(), client, hub, "test", LLMRequest{Model: "deepseek"}, fastRetryPolicy(2), nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "recovered", response.Content)
	assert.Equal(t, "stop", response.FinishReason)
	assert.Equal(t, 2, gateway.callCount(), "stream-level server_error must be transient")
}

func TestResponsesClient_EOFBeforeTerminalRetries(t *testing.T) {
	gateway := newTestGateway(t, func(w http.ResponseWriter, attempt int) {
		if attempt == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "data: %s\n\n", mustJSON(map[string]any{
				"type": "response.output_text.delta", "item_id": "msg-partial", "delta": "partial",
			}))
			return
		}
		writeResponsesGateway(
			mustJSON(map[string]any{"type": "response.output_text.delta", "item_id": "msg-recovered", "delta": "recovered"}),
			responsesTerminalEvent("completed", []any{}),
		)(w, attempt)
	})
	client := newResponsesTestClient(gateway, nil, 0)
	hub := stream.NewHub(16)
	defer hub.Close()

	response, _, err := streamChatWithRetry(t.Context(), client, hub, "test", LLMRequest{Model: "deepseek"}, fastRetryPolicy(2), nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "recovered", response.Content)
	assert.Equal(t, 2, gateway.callCount(), "EOF before a terminal response must be retryable")
}

func TestResponsesClient_RefusalBecomesContent(t *testing.T) {
	for _, tt := range []struct {
		name       string
		streamed   bool
		wantTokens []string
	}{
		{
			name: "delta and terminal do not duplicate", streamed: true,
			wantTokens: []string{"I cannot ", "help with that."},
		},
		{
			name: "terminal refusal without deltas", streamed: false,
			wantTokens: []string{"I cannot help with that."},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			events := make([]string, 0, 3)
			if tt.streamed {
				events = append(events,
					mustJSON(map[string]any{"type": "response.refusal.delta", "item_id": "msg-refusal", "output_index": 0, "delta": "I cannot "}),
					mustJSON(map[string]any{"type": "response.refusal.delta", "item_id": "msg-refusal", "output_index": 0, "delta": "help with that."}),
				)
			}
			events = append(events, responsesTerminalEvent("completed", []any{
				map[string]any{
					"id": "msg-refusal", "type": "message", "role": "assistant", "status": "completed",
					"content": []any{map[string]any{"type": "refusal", "refusal": "I cannot help with that."}},
				},
			}))
			gateway := newResponsesGateway(t, events...)
			client := newResponsesTestClient(gateway, nil, 0)
			var tokens []string

			response, err := client.StreamChat(t.Context(), LLMRequest{Model: "deepseek"}, func(delta string) error {
				tokens = append(tokens, delta)
				return nil
			}, nil)
			require.NoError(t, err)
			assert.Equal(t, "I cannot help with that.", response.Content)
			assert.Equal(t, "stop", response.FinishReason)
			assert.Equal(t, tt.wantTokens, tokens)
		})
	}
}

func TestResponsesClient_RefusalDoneDeduplicatesByContentIndex(t *testing.T) {
	gateway := newResponsesGateway(t,
		mustJSON(map[string]any{
			"type": "response.refusal.done", "item_id": "msg-refusal", "output_index": 0,
			"content_index": 0, "refusal": "I cannot ",
		}),
		mustJSON(map[string]any{
			"type": "response.refusal.done", "item_id": "msg-refusal", "output_index": 0,
			"content_index": 1, "refusal": "help with that.",
		}),
		responsesTerminalEvent("completed", []any{
			map[string]any{
				"id": "msg-refusal", "type": "message", "role": "assistant", "status": "completed",
				"content": []any{
					map[string]any{"type": "refusal", "refusal": "I cannot "},
					map[string]any{"type": "refusal", "refusal": "help with that."},
				},
			},
		}),
	)
	client := newResponsesTestClient(gateway, nil, 0)
	var tokens []string

	response, err := client.StreamChat(t.Context(), LLMRequest{Model: "deepseek"}, func(delta string) error {
		tokens = append(tokens, delta)
		return nil
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "I cannot help with that.", response.Content)
	assert.Equal(t, []string{"I cannot ", "help with that."}, tokens)
}
