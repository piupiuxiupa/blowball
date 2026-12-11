package integration

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/sessionlog"
	dorisstore "github.com/lush/blowball/pkg/store/doris"
	localstore "github.com/lush/blowball/pkg/store/local"
)

type auditGateway struct {
	server     *httptest.Server
	httpClient *http.Client
	respond    func(string) string
	mu         sync.Mutex
	toolSent   bool
}

func auditJSON(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func auditDirectBody(content string) string {
	first := `{"id":"chatcmpl-audit","created":1700000000,"model":"gpt-5","choices":[{"index":0,"delta":{"content":` + auditJSON(content) + `},"finish_reason":null}]}`
	last := `{"id":"chatcmpl-audit","created":1700000000,"model":"gpt-5","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":2,"total_tokens":10,"prompt_tokens_details":{"cached_tokens":4}}}`
	return "data: " + first + "\n\ndata: " + last + "\n\ndata: [DONE]\n\n"
}

func auditToolBody() string {
	frame := `{"id":"chatcmpl-audit-tool","created":1700000000,"model":"gpt-5","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call-unknown","type":"function","function":{"name":"missing_tool","arguments":"{\"reason\":\"full input\"}"}}]},"finish_reason":null}]}`
	last := `{"id":"chatcmpl-audit-tool","created":1700000000,"model":"gpt-5","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":8,"completion_tokens":2,"total_tokens":10}}`
	return "data: " + frame + "\n\ndata: " + last + "\n\ndata: [DONE]\n\n"
}

func newAuditGateway(t *testing.T, toolFirst bool) *auditGateway {
	t.Helper()
	var gateway *auditGateway
	gateway = newAuditGatewayWithResponder(t, func(text string) string {
		if internal, ok := auditInternalResponse(text); ok {
			return internal
		}
		gateway.mu.Lock()
		sendTool := toolFirst && !gateway.toolSent
		gateway.toolSent = gateway.toolSent || sendTool
		gateway.mu.Unlock()
		if sendTool {
			return auditToolBody()
		}
		return auditDirectBody("final answer")
	})
	return gateway
}

func newAuditGatewayWithResponder(t *testing.T, respond func(string) string) *auditGateway {
	t.Helper()
	gateway := &auditGateway{respond: respond}
	gateway.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(gateway.respond(string(body))))
	}))
	t.Cleanup(gateway.close)
	return gateway
}

func auditInternalResponse(text string) (string, bool) {
	if strings.Contains(text, "Create a concise title") || strings.Contains(text, "Suggest 1-3 concise follow-up") {
		return auditDirectBody("internal"), true
	}
	return "", false
}

func newRealAuditLLM(gateway *auditGateway) agent.LLMClient {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	gateway.httpClient = &http.Client{Transport: transport}
	return agent.NewOpenAIClientFromClient(openai.NewClient(
		option.WithAPIKey("test-key"), option.WithBaseURL(gateway.server.URL+"/v1"), option.WithMaxRetries(0),
		option.WithHTTPClient(gateway.httpClient),
	), 0)
}

func (g *auditGateway) close() {
	if g.httpClient != nil {
		g.httpClient.CloseIdleConnections()
	}
	g.server.Close()
}

func readAuditEvents(t *testing.T, path string) []model.SessionLogEvent {
	t.Helper()
	file, err := os.Open(path)
	require.NoError(t, err)
	defer file.Close()
	var events []model.SessionLogEvent
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 16*1024*1024)
	for scanner.Scan() {
		var event model.SessionLogEvent
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &event))
		events = append(events, event)
	}
	require.NoError(t, scanner.Err())
	return events
}

func requireEventType(events []model.SessionLogEvent, eventType model.SessionLogEventType) model.SessionLogEvent {
	for _, event := range events {
		if event.EventType == eventType {
			return event
		}
	}
	return model.SessionLogEvent{}
}

func requireMainLLMResponse(events []model.SessionLogEvent) model.SessionLogEvent {
	for _, event := range events {
		if event.EventType == model.SessionLogEventLLMResponse && event.Purpose == model.SessionLogPurposeMain {
			return event
		}
	}
	return model.SessionLogEvent{}
}

func TestSessionAuditLocalDirectTurnIntegration(t *testing.T) {
	gateway := newAuditGateway(t, false)
	env := newTestEnvWithConfig(t, newRealAuditLLM(gateway), modelCatalogConfig(), testCatalogSnapshot(t))
	// The harness installs goleak after constructing the gateway; this later
	// cleanup therefore runs first and closes HTTP/server goroutines in order.
	t.Cleanup(gateway.close)
	writer, err := localstore.NewSessionLogWriter(env.dataDir)
	require.NoError(t, err)
	writer.Start()
	env.streamH.WithSessionLogSink(writer)

	response := env.postMessage(`{"content":"hello audit"}`, authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Eventually(t, func() bool {
		files, _ := filepath.Glob(filepath.Join(env.dataDir, "logs", "sessions", defaultUserID, defaultSessionID, "*.jsonl"))
		if len(files) != 1 {
			return false
		}
		events := readAuditEvents(t, files[0])
		return requireEventType(events, model.SessionLogEventTurnFinished).EventID != ""
	}, 5*time.Second, 20*time.Millisecond)
	writer.Close()

	files, err := filepath.Glob(filepath.Join(env.dataDir, "logs", "sessions", defaultUserID, defaultSessionID, "*.jsonl"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	events := readAuditEvents(t, files[0])
	for _, eventType := range []model.SessionLogEventType{
		model.SessionLogEventTurnStarted, model.SessionLogEventUserMessage,
		model.SessionLogEventLLMRequest, model.SessionLogEventLLMResponse, model.SessionLogEventTurnFinished,
	} {
		assert.NotEmpty(t, requireEventType(events, eventType).EventID, eventType)
	}
	assert.Equal(t, "hello audit", requireEventType(events, model.SessionLogEventUserMessage).Content)
	responseEvent := requireMainLLMResponse(events)
	assert.Equal(t, "final answer", responseEvent.Content)
	require.NotNil(t, responseEvent.TTFTMS)
	require.NotNil(t, responseEvent.DurationMS)
	require.NotNil(t, responseEvent.CacheReadTokens)
	assert.Equal(t, int64(4), *responseEvent.CacheReadTokens)
	assert.NotContains(t, response.Body.String(), "context_injected")

	messages := env.getSessionMessages(defaultSessionID, "", authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, messages.Code)
	assert.Contains(t, messages.Body.String(), "hello audit")
	assert.Contains(t, messages.Body.String(), "final answer")
}

func TestSessionAuditLocalMultiRoundToolIntegration(t *testing.T) {
	gateway := newAuditGateway(t, true)
	env := newTestEnvWithConfig(t, newRealAuditLLM(gateway), modelCatalogConfig(), testCatalogSnapshot(t))
	// The harness installs goleak after constructing the gateway; this later
	// cleanup therefore runs first and closes HTTP/server goroutines in order.
	t.Cleanup(gateway.close)
	writer, err := localstore.NewSessionLogWriter(env.dataDir)
	require.NoError(t, err)
	writer.Start()
	env.streamH.WithSessionLogSink(writer)

	response := env.postMessage(`{"content":"multi-round audit"}`, authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Eventually(t, func() bool {
		files, _ := filepath.Glob(filepath.Join(env.dataDir, "logs", "sessions", defaultUserID, defaultSessionID, "*.jsonl"))
		return len(files) == 1 && requireEventType(readAuditEvents(t, files[0]), model.SessionLogEventTurnFinished).EventID != ""
	}, 5*time.Second, 20*time.Millisecond)
	writer.Close()

	files, _ := filepath.Glob(filepath.Join(env.dataDir, "logs", "sessions", defaultUserID, defaultSessionID, "*.jsonl"))
	require.Len(t, files, 1)
	events := readAuditEvents(t, files[0])
	toolResult := requireEventType(events, model.SessionLogEventToolResult)
	assert.NotEmpty(t, toolResult.EventID)
	assert.Equal(t, "call-unknown", toolResult.ToolCallID)
	assert.Equal(t, "missing_tool", toolResult.ToolName)
	assert.Contains(t, toolResult.ToolOutput, "unknown tool")
	assert.Contains(t, requireEventType(events, model.SessionLogEventContextInjected).Content, "system")
	assert.Contains(t, response.Body.String(), "final answer")
}

type auditDorisServer struct {
	server *httptest.Server
	mu     sync.Mutex
	events []model.SessionLogEvent
}

func decodeDorisAuditEvent(raw []byte) (model.SessionLogEvent, error) {
	var row map[string]any
	if err := json.Unmarshal(raw, &row); err != nil {
		return model.SessionLogEvent{}, err
	}
	for _, key := range []string{"event_time", "start_time", "first_output_time", "end_time"} {
		text, ok := row[key].(string)
		if !ok || text == "" {
			continue
		}
		parsed, err := time.Parse("2006-01-02 15:04:05.000", text)
		if err != nil {
			return model.SessionLogEvent{}, err
		}
		row[key] = parsed.UTC().Format(time.RFC3339Nano)
	}
	normalized, err := json.Marshal(row)
	if err != nil {
		return model.SessionLogEvent{}, err
	}
	var event model.SessionLogEvent
	if err := json.Unmarshal(normalized, &event); err != nil {
		return model.SessionLogEvent{}, err
	}
	return event, nil
}

func newAuditDorisServer(t *testing.T) *auditDorisServer {
	t.Helper()
	capture := &auditDorisServer{}
	capture.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		assert.True(t, ok)
		assert.Equal(t, "writer", user)
		assert.Equal(t, "secret", password)
		scanner := bufio.NewScanner(r.Body)
		for scanner.Scan() {
			event, err := decodeDorisAuditEvent(scanner.Bytes())
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			capture.mu.Lock()
			capture.events = append(capture.events, event)
			capture.mu.Unlock()
		}
		if err := scanner.Err(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, `{"Status":"Success"}`)
	}))
	t.Cleanup(capture.server.Close)
	return capture
}

func (s *auditDorisServer) Events() []model.SessionLogEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]model.SessionLogEvent(nil), s.events...)
}

func TestSessionAuditDorisPipelineIntegration(t *testing.T) {
	gateway := newAuditGateway(t, false)
	env := newTestEnvWithConfig(t, newRealAuditLLM(gateway), modelCatalogConfig(), testCatalogSnapshot(t))
	// The harness installs goleak after constructing the gateway; this later
	// cleanup therefore runs first and closes HTTP/server goroutines in order.
	t.Cleanup(gateway.close)
	capture := newAuditDorisServer(t)
	notify := make(chan struct{}, 1)
	loader := dorisstore.NewStreamLoader(dorisstore.Config{
		Endpoint: capture.server.URL, Database: "audit", Username: "writer", Password: "secret",
	})
	flusher := sessionlog.NewDorisFlusher(env.redisSvc, loader, "integration-consumer", notify)
	flusher.Start()
	defer flusher.Close()
	env.streamH.WithSessionLogSink(sessionlog.SinkFunc(func(ctx context.Context, event model.SessionLogEvent) error {
		if err := env.redisSvc.PushSessionLog(ctx, event); err != nil {
			return err
		}
		select {
		case notify <- struct{}{}:
		default:
		}
		return nil
	}))

	response := env.postMessage(`{"content":"doris audit"}`, authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Eventually(t, func() bool {
		return requireEventType(capture.Events(), model.SessionLogEventTurnFinished).EventID != ""
	}, 5*time.Second, 20*time.Millisecond)
	require.Eventually(t, func() bool {
		length, err := env.redisSvc.SessionLogQueueLen(t.Context())
		return err == nil && length == 0
	}, 5*time.Second, 20*time.Millisecond)

	events := capture.Events()
	assert.Equal(t, "doris audit", requireEventType(events, model.SessionLogEventUserMessage).Content)
	responseEvent := requireMainLLMResponse(events)
	assert.Equal(t, "final answer", responseEvent.Content)
	assert.NotNil(t, responseEvent.TTFTMS)
	assert.NotEmpty(t, requireEventType(events, model.SessionLogEventTurnFinished).EventID)
}
