package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lush/blowball/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func callResponsesWithGuard(t *testing.T, client *ResponsesClient, ctx context.Context) (LLMResponse, error) {
	t.Helper()
	type result struct {
		resp LLMResponse
		err  error
	}
	done := make(chan result, 1)
	go func() {
		resp, err := client.StreamChat(ctx, LLMRequest{
			Model: "deepseek", Messages: []Message{{Role: "user", Content: "hi"}},
		}, nil, nil)
		done <- result{resp: resp, err: err}
	}()
	select {
	case result := <-done:
		return result.resp, result.err
	case <-time.After(5 * time.Second):
		t.Fatal("Responses StreamChat did not return within 5s")
		return LLMResponse{}, nil
	}
}

func TestResponsesStreamIdleWatchdog_FirstFrameAndMidStream(t *testing.T) {
	tests := []struct {
		name       string
		frames     int
		wantFrames string
	}{
		{name: "first frame never arrives", frames: 0, wantFrames: "frames=0"},
		{name: "mid-stream stall", frames: 1, wantFrames: "frames=1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				for range tt.frames {
					_, _ = w.Write([]byte("data: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg-1\",\"delta\":\"x\"}\n\n"))
				}
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}))
			defer gateway.Close()
			client := NewResponsesClient(config.OpenAIConfig{
				BaseURL: gateway.URL + "/v1", APIKey: "test", StreamIdleTimeout: 120 * time.Millisecond,
			})
			_, err := callResponsesWithGuard(t, client, t.Context())
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrStreamIdleTimeout)
			assert.Contains(t, err.Error(), tt.wantFrames)
			assert.Contains(t, err.Error(), "model=deepseek")
			assert.Contains(t, err.Error(), "120ms")
			assert.True(t, isTransientError(err))
		})
	}
}

func TestResponsesStreamIdleWatchdog_ActiveEmptyFramesResetTimer(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for range 6 {
			_, _ = w.Write([]byte("data: {\"type\":\"response.reasoning_text.delta\",\"item_id\":\"reason-1\",\"delta\":\"\"}\n\n"))
			w.(http.Flusher).Flush()
			time.Sleep(40 * time.Millisecond)
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\n", responsesTerminalEvent("completed", []any{}))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer gateway.Close()
	client := NewResponsesClient(config.OpenAIConfig{
		BaseURL: gateway.URL + "/v1", APIKey: "test", StreamIdleTimeout: 180 * time.Millisecond,
	})
	resp, err := callResponsesWithGuard(t, client, t.Context())
	require.NoError(t, err)
	assert.Equal(t, "stop", resp.FinishReason)
}

func TestResponsesStreamIdleWatchdog_ParentCancelPrecedence(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg-1\",\"delta\":\"partial\"}\n\n"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer gateway.Close()
	sink := &fakeCaptureSink{}
	client := NewResponsesClientWithSink(config.OpenAIConfig{
		BaseURL: gateway.URL + "/v1", APIKey: "test", StreamIdleTimeout: 100 * time.Millisecond,
	}, sink)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	resp, err := callResponsesWithGuard(t, client, ctx)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, ErrStreamIdleTimeout)
	assert.Equal(t, "partial", resp.Content)
	records := sink.snapshot()
	require.Len(t, records, 2)
	assert.Equal(t, rawKindResponse, records[1].Kind)
	assert.NotEqual(t, rawKindError, records[1].Kind)
}
