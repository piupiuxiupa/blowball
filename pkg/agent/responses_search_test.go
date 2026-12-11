package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/sessionlog"
	"github.com/lush/blowball/pkg/tool"
	"github.com/lush/blowball/pkg/tool/websearch"
)

func responsesSearchMessage(id, text string) map[string]any {
	return map[string]any{
		"id": id, "type": "message", "role": "assistant", "status": "completed",
		"content": []any{map[string]any{"type": "output_text", "text": text}},
	}
}

func responsesSearchCall(id, status, query string, sources ...string) map[string]any {
	sourceItems := make([]any, 0, len(sources))
	for _, source := range sources {
		sourceItems = append(sourceItems, map[string]any{"type": "url", "url": source})
	}
	return map[string]any{
		"id": id, "type": "web_search_call", "status": status,
		"action": map[string]any{"type": "search", "query": query, "sources": sourceItems},
	}
}

func TestResponsesClient_SearchRequestAggregationAndCapture(t *testing.T) {
	const userinfoURL = "https://user:secret@example.com/private"
	gateway := newResponsesGateway(t, responsesTerminalEvent("completed", []any{
		responsesSearchMessage("msg-preface", "I will search"),
		responsesSearchCall("ws-1", "completed", "first actual query",
			"https://example.com/a", "https://example.com/a", userinfoURL),
		responsesSearchMessage("msg-empty", ""),
		responsesSearchCall("ws-2", "completed", "second actual query", "https://example.com/b"),
		responsesSearchMessage("msg-final", "final synthesized answer"),
	}))
	sink := &fakeCaptureSink{}
	client := newResponsesTestClient(gateway, sink, 0)

	response, err := client.Search(WithAgentName(t.Context(), "parent-must-be-overridden"), "deepseek", "user query")
	require.NoError(t, err)
	assert.Equal(t, "final synthesized answer", response.Answer)
	assert.Equal(t, 2, response.SearchCount, "max_tool_calls is a hint, not a local count cap")
	require.Len(t, response.Searches, 2)
	assert.Equal(t, "first actual query", response.Searches[0].Query)
	assert.Equal(t, []string{"https://example.com/a"}, response.Searches[0].Sources)
	assert.Equal(t, "second actual query", response.Searches[1].Query)
	assert.Equal(t, []string{"https://example.com/b"}, response.Searches[1].Sources)

	request := gateway.nextRequest(t)
	body := decodeResponsesRequest(t, request)
	assert.Equal(t, "deepseek", body["model"])
	store, ok := body["store"].(bool)
	require.True(t, ok, "store:false must be explicitly present")
	assert.False(t, store)
	assert.Equal(t, float64(4096), body["max_output_tokens"])
	assert.Equal(t, float64(1), body["max_tool_calls"])
	assert.Equal(t, []any{"web_search_call.action.sources"}, body["include"])
	assert.NotContains(t, body, "previous_response_id")
	assert.NotContains(t, body, "conversation")
	assert.Contains(t, body["instructions"], "search")
	tools, ok := body["tools"].([]any)
	require.True(t, ok)
	require.Len(t, tools, 1)
	assert.Equal(t, "web_search", tools[0].(map[string]any)["type"])
	assert.NotContains(t, tools[0], "name")
	input, ok := body["input"].([]any)
	require.True(t, ok)
	require.Len(t, input, 1, "sidecar input must contain only the current query")
	message := input[0].(map[string]any)
	assert.Equal(t, "user", message["role"])
	content := message["content"].([]any)
	require.Len(t, content, 1)
	assert.Equal(t, "input_text", content[0].(map[string]any)["type"])
	assert.Equal(t, "user query", content[0].(map[string]any)["text"])

	records := sink.snapshot()
	require.Len(t, records, 2)
	assert.Equal(t, rawKindRequest, records[0].Kind)
	assert.Equal(t, rawKindResponse, records[1].Kind)
	assert.Equal(t, "web_search", records[0].Agent)
	assert.Equal(t, "web_search", records[1].Agent)
	assert.Equal(t, records[0].CallID, records[1].CallID)
	assert.Equal(t, records[0].Seq, records[1].Seq)
	assert.Equal(t, 0, records[0].FrameIndex)
	assert.Equal(t, 1, records[1].FrameIndex)
	for _, record := range records {
		assert.NotContains(t, record.Raw, "sk-responses-test")
		assert.NotContains(t, record.Raw, "Authorization")
		assert.NotContains(t, record.Raw, userinfoURL)
		assert.NotContains(t, record.Raw, "user:secret")
		assert.NotEqual(t, "chunk", record.Kind)
	}
	var capturedRequest map[string]any
	require.NoError(t, json.Unmarshal([]byte(records[0].Raw), &capturedRequest))
	assert.Equal(t, body, capturedRequest)
	var capturedResponse struct {
		Status      string             `json:"status"`
		Answer      string             `json:"answer"`
		SearchCount int                `json:"search_count"`
		Searches    []websearch.Search `json:"searches"`
		Usage       struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	require.NoError(t, json.Unmarshal([]byte(records[1].Raw), &capturedResponse))
	assert.Equal(t, "completed", capturedResponse.Status)
	assert.Equal(t, "final synthesized answer", capturedResponse.Answer)
	assert.Equal(t, 2, capturedResponse.SearchCount)
	assert.Len(t, capturedResponse.Searches, 2)
	assert.Equal(t, 16, capturedResponse.Usage.TotalTokens)
}

func TestResponsesSearchSessionCaptureWithoutLegacySink(t *testing.T) {
	gateway := newResponsesGateway(t, responsesTerminalEvent("completed", []any{
		responsesSearchCall("ws-1", "completed", "actual query", "https://example.com/source"),
		responsesSearchMessage("msg-final", "final answer"),
	}))
	ctx, sink := withSessionRecorder(t.Context())
	ctx = sessionlog.WithScope(ctx, sessionlog.Scope{
		Agent: "Confucius", AgentRunID: "root-run", ParentRunID: "parent-run",
	})
	client := newResponsesTestClient(gateway, nil, 0)

	response, err := client.Search(ctx, "deepseek", "user query")
	require.NoError(t, err)
	assert.Equal(t, "final answer", response.Answer)

	events := sink.Events()
	require.Len(t, events, 2)
	request, terminal := events[0], events[1]
	assert.Equal(t, model.SessionLogEventLLMRequest, request.EventType)
	assert.Equal(t, model.SessionLogEventLLMResponse, terminal.EventType)
	assert.NotEmpty(t, request.CallID)
	assert.Equal(t, request.CallID, terminal.CallID)
	require.NotNil(t, request.CallSeq)
	require.NotNil(t, terminal.CallSeq)
	assert.Equal(t, *request.CallSeq, *terminal.CallSeq)
	for _, event := range events {
		assert.Equal(t, websearch.Name, event.Agent)
		assert.Equal(t, "root-run", event.AgentRunID)
		assert.Equal(t, "parent-run", event.ParentRunID)
	}
	assert.Equal(t, "responses", terminal.Protocol)
	assert.Contains(t, request.RequestJSON, "user query")
	assert.Equal(t, model.SessionLogStatusCompleted, terminal.RequestStatus)
	assert.Equal(t, "final answer", terminal.Content)
	assert.Contains(t, terminal.ResponseJSON, `"search_count":1`)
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

func TestResponsesClient_SearchRejectsFailedSuccessConditions(t *testing.T) {
	for _, tt := range []struct {
		name    string
		events  []string
		wantErr string
	}{
		{
			name: "no actual search",
			events: []string{responsesTerminalEvent("completed", []any{
				responsesSearchMessage("msg-final", "answer without search"),
			})},
			wantErr: "no completed search",
		},
		{
			name: "search call failed",
			events: []string{responsesTerminalEvent("completed", []any{
				responsesSearchCall("ws-1", "failed", "query"),
				responsesSearchMessage("msg-final", "partial answer"),
			})},
			wantErr: "not completed",
		},
		{
			name: "search call still in progress",
			events: []string{responsesTerminalEvent("completed", []any{
				responsesSearchCall("ws-1", "in_progress", "query"),
				responsesSearchMessage("msg-final", "partial answer"),
			})},
			wantErr: "not completed",
		},
		{
			name: "response incomplete",
			events: []string{responsesTerminalEvent("incomplete", []any{
				responsesSearchCall("ws-1", "completed", "query"),
				responsesSearchMessage("msg-final", "partial answer"),
			})},
			wantErr: "incomplete",
		},
		{
			name:    "response failed",
			events:  []string{responsesTerminalEvent("failed", []any{})},
			wantErr: "provider failed",
		},
		{
			name: "empty final answer",
			events: []string{responsesTerminalEvent("completed", []any{
				responsesSearchCall("ws-1", "completed", "query"),
				responsesSearchMessage("msg-final", " \n"),
			})},
			wantErr: "answer",
		},
		{name: "stream ends without terminal", wantErr: "without a terminal response"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gateway := newResponsesGateway(t, tt.events...)
			client := newResponsesTestClient(gateway, nil, 0)
			response, err := client.Search(t.Context(), "deepseek", "query")
			require.Error(t, err)
			assert.ErrorContains(t, err, tt.wantErr)
			assert.Empty(t, response.Answer)
			assert.Nil(t, response.Searches)
			assert.Zero(t, response.SearchCount)
		})
	}
}

func TestResponsesSearchSessionCaptureFailureRetainsTerminalPayload(t *testing.T) {
	gateway := newResponsesGateway(t, responsesTerminalEvent("failed", []any{
		responsesSearchCall("ws-1", "completed", "actual query", "https://example.com/source"),
	}))
	ctx, sink := withSessionRecorder(t.Context())
	client := newResponsesTestClient(gateway, nil, 0)

	_, err := client.Search(ctx, "deepseek", "query")
	require.ErrorContains(t, err, "provider failed")

	events := sink.Events()
	require.Len(t, events, 2)
	terminal := events[1]
	assert.Equal(t, model.SessionLogEventLLMError, terminal.EventType)
	assert.Equal(t, model.SessionLogStatusFailed, terminal.RequestStatus)
	var payload rawSearchResponse
	require.NoError(t, json.Unmarshal([]byte(terminal.ResponseJSON), &payload))
	assert.Equal(t, "failed", payload.Status)
	assert.Equal(t, 1, payload.SearchCount)
	assert.Contains(t, payload.Error, "provider failed")
	require.NotNil(t, payload.Usage)
	assert.Equal(t, 16, payload.Usage.TotalTokens)
}

func TestResponsesSearch_TerminalFailureCaptureRetainsUsageAndSearchCount(t *testing.T) {
	tests := []struct {
		name    string
		status  string
		output  []any
		wantErr string
	}{
		{
			name:   "incomplete",
			status: "incomplete",
			output: []any{
				responsesSearchCall("ws-1", "completed", "actual query", "https://example.com/source"),
				responsesSearchMessage("msg-partial", "partial answer"),
			},
			wantErr: "incomplete",
		},
		{
			name:   "failed without final answer",
			status: "failed",
			output: []any{
				responsesSearchCall("ws-1", "completed", "actual query", "https://example.com/source"),
			},
			wantErr: "provider failed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gateway := newResponsesGateway(t, responsesTerminalEvent(tt.status, tt.output))
			sink := &fakeCaptureSink{}
			client := newResponsesTestClient(gateway, sink, 0)

			response, err := client.Search(t.Context(), "deepseek", "query")
			require.Error(t, err)
			assert.ErrorContains(t, err, tt.wantErr)
			assert.Empty(t, response.Answer)
			assert.Nil(t, response.Searches)
			assert.Zero(t, response.SearchCount)

			records := sink.snapshot()
			require.Len(t, records, 2)
			assert.Equal(t, rawKindRequest, records[0].Kind)
			assert.Equal(t, rawKindError, records[1].Kind)
			assert.Equal(t, records[0].CallID, records[1].CallID)
			assert.Equal(t, records[0].Seq, records[1].Seq)

			var captured struct {
				Status      string `json:"status"`
				Error       string `json:"error"`
				SearchCount int    `json:"search_count"`
				Usage       *struct {
					InputTokens     int `json:"prompt_tokens"`
					OutputTokens    int `json:"completion_tokens"`
					TotalTokens     int `json:"total_tokens"`
					ReasoningTokens int `json:"reasoning_tokens"`
				} `json:"usage"`
			}
			require.NoError(t, json.Unmarshal([]byte(records[1].Raw), &captured))
			assert.Equal(t, tt.status, captured.Status)
			assert.Contains(t, captured.Error, tt.wantErr)
			assert.Equal(t, 1, captured.SearchCount)
			require.NotNil(t, captured.Usage)
			assert.Equal(t, 11, captured.Usage.InputTokens)
			assert.Equal(t, 5, captured.Usage.OutputTokens)
			assert.Equal(t, 16, captured.Usage.TotalTokens)
			assert.Equal(t, 3, captured.Usage.ReasoningTokens)
		})
	}
}

func callResponsesSearchWithGuard(t *testing.T, client *ResponsesClient, ctx context.Context) (websearch.SearchResponse, error) {
	t.Helper()
	type result struct {
		response websearch.SearchResponse
		err      error
	}
	done := make(chan result, 1)
	go func() {
		response, err := client.Search(ctx, "deepseek", "query")
		done <- result{response: response, err: err}
	}()
	select {
	case result := <-done:
		return result.response, result.err
	case <-time.After(5 * time.Second):
		t.Fatal("Responses Search did not return within 5s")
		return websearch.SearchResponse{}, nil
	}
}

func TestResponsesSearch_IdleTimeoutBeforeFirstFrame(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer gateway.Close()
	sink := &fakeCaptureSink{}
	client := NewResponsesClientWithSink(config.OpenAIConfig{
		BaseURL: gateway.URL + "/v1", APIKey: "test", StreamIdleTimeout: 30 * time.Millisecond,
	}, sink)

	_, err := callResponsesSearchWithGuard(t, client, t.Context())
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrStreamIdleTimeout)
	records := sink.snapshot()
	require.Len(t, records, 2)
	assert.Equal(t, rawKindError, records[1].Kind)
	assert.Contains(t, records[1].Raw, "no frame")
}

func TestResponsesSearch_CallerCancellationStopsProviderStream(t *testing.T) {
	started := make(chan struct{})
	stopped := make(chan struct{})
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
		close(stopped)
	}))
	defer gateway.Close()
	client := NewResponsesClientWithSink(config.OpenAIConfig{
		BaseURL: gateway.URL + "/v1", APIKey: "test", StreamIdleTimeout: 500 * time.Millisecond,
	}, nil)
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		select {
		case <-started:
			cancel()
		case <-time.After(2 * time.Second):
		}
	}()

	_, err := callResponsesSearchWithGuard(t, client, ctx)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, ErrStreamIdleTimeout)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("provider request context was not canceled")
	}
}

func TestWebSearchRegistryTimeoutCancelsResponsesSidecar(t *testing.T) {
	stopped := make(chan struct{})
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(stopped)
	}))
	defer gateway.Close()
	client := NewResponsesClient(config.OpenAIConfig{BaseURL: gateway.URL + "/v1", APIKey: "test"})
	registry := tool.NewRegistry()
	require.NoError(t, websearch.Register(registry, config.WebSearchConfig{Enabled: true, Model: "deepseek"}, client))
	registry.SetTimeouts(map[string]time.Duration{websearch.Name: 30 * time.Millisecond})

	result, err := registry.Call(t.Context(), websearch.Name, json.RawMessage(`{"query":"query"}`))
	require.Error(t, err)
	assert.Nil(t, result)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("tool timeout did not cancel the Responses request")
	}
}

func TestResponsesSearch_CompletedSearchMayHaveNoSources(t *testing.T) {
	gateway := newResponsesGateway(t, responsesTerminalEvent("completed", []any{
		responsesSearchCall("ws-1", "completed", "query"),
		responsesSearchMessage("msg-final", "no reliable results"),
	}))
	client := newResponsesTestClient(gateway, nil, 0)
	response, err := client.Search(t.Context(), "deepseek", "query")
	require.NoError(t, err)
	assert.Equal(t, 1, response.SearchCount)
	require.Len(t, response.Searches, 1)
	assert.NotNil(t, response.Searches[0].Sources)
	assert.Empty(t, response.Searches[0].Sources)
	assert.False(t, strings.Contains(response.Answer, "http"))
}

func TestResponsesSearch_NormalizesCurrentQueriesArray(t *testing.T) {
	search := responsesSearchCall("ws-1", "completed", "", "https://example.com/source")
	action := search["action"].(map[string]any)
	delete(action, "query")
	action["queries"] = []string{"current first query", "current second query"}
	gateway := newResponsesGateway(t, responsesTerminalEvent("completed", []any{
		search,
		responsesSearchMessage("msg-final", "answer"),
	}))
	sink := &fakeCaptureSink{}
	client := newResponsesTestClient(gateway, sink, 0)

	response, err := client.Search(t.Context(), "deepseek", "query")
	require.NoError(t, err)
	require.Len(t, response.Searches, 1)
	assert.Equal(t, "current first query\ncurrent second query", response.Searches[0].Query)
	assert.Equal(t, 1, response.SearchCount)

	records := sink.snapshot()
	require.Len(t, records, 2)
	var captured struct {
		Searches []websearch.Search `json:"searches"`
	}
	require.NoError(t, json.Unmarshal([]byte(records[1].Raw), &captured))
	require.Len(t, captured.Searches, 1)
	assert.Equal(t, response.Searches[0].Query, captured.Searches[0].Query)
}

func TestResponsesSearch_ExcludesPageReadActionsFromSearches(t *testing.T) {
	openPage := map[string]any{
		"id": "ws-open", "type": "web_search_call", "status": "completed",
		"action": map[string]any{"type": "open_page", "url": "https://example.com/read"},
	}
	findInPage := map[string]any{
		"id": "ws-find", "type": "web_search_call", "status": "completed",
		"action": map[string]any{"type": "find_in_page", "pattern": "needle"},
	}
	gateway := newResponsesGateway(t, responsesTerminalEvent("completed", []any{
		responsesSearchCall("ws-search", "completed", "actual search query", "https://example.com/search"),
		openPage,
		findInPage,
		responsesSearchMessage("msg-final", "answer after reading"),
	}))
	sink := &fakeCaptureSink{}
	client := newResponsesTestClient(gateway, sink, 0)

	response, err := client.Search(t.Context(), "deepseek", "query")
	require.NoError(t, err)
	assert.Equal(t, 1, response.SearchCount, "page reads are not actual search actions")
	require.Len(t, response.Searches, 1)
	assert.Equal(t, "actual search query", response.Searches[0].Query)
	assert.Equal(t, []string{"https://example.com/search"}, response.Searches[0].Sources)
	assert.Equal(t, "answer after reading", response.Answer)

	records := sink.snapshot()
	require.Len(t, records, 2)
	assert.NotContains(t, records[1].Raw, "https://example.com/read")
	assert.NotContains(t, records[1].Raw, "needle")
}
