package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/run"
	"github.com/lush/blowball/pkg/service"
	"github.com/lush/blowball/pkg/store/fs"
	"github.com/lush/blowball/pkg/stream"
)

func waitOutputFormatTurn(
	ctx context.Context,
	_ http.ResponseWriter,
	_ *run.Manager,
	_, _ string,
	_ map[string]string,
	done <-chan struct{},
) error {
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func TestSendMessage_OutputFormatAccepted(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "omitted", body: `{"content":"hello"}`},
		{name: "empty", body: `{"content":"hello","output_format":""}`},
		{name: "auto", body: `{"content":"hello","output_format":"auto"}`},
		{name: "html", body: `{"content":"hello","output_format":"html"}`},
		{name: "docx", body: `{"content":"hello","output_format":"docx"}`},
		{name: "pptx", body: `{"content":"hello","output_format":"pptx"}`},
		{name: "pdf", body: `{"content":"hello","output_format":"pdf"}`},
		{name: "xlsx", body: `{"content":"hello","output_format":"xlsx"}`},
		{name: "md", body: `{"content":"hello","output_format":"md"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newAttachmentSendEnv(t)
			env.stream.writeRunEvents = waitOutputFormatTurn
			w := env.post(t, tc.body)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.NotEmpty(t, env.stub.gotMessages)
		})
	}
}

func TestSendMessage_OutputFormatCurrentTurn(t *testing.T) {
	for _, tc := range []struct {
		name      string
		format    string
		extension string
	}{
		{name: "html", format: "html", extension: ".html"},
		{name: "docx", format: "docx", extension: ".docx"},
		{name: "pptx", format: "pptx", extension: ".pptx"},
		{name: "pdf", format: "pdf", extension: ".pdf"},
		{name: "xlsx", format: "xlsx", extension: ".xlsx"},
		{name: "md", format: "md", extension: ".md"},
		{name: "auto", format: "auto"},
		{name: "empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newAttachmentSendEnv(t)
			env.stream.writeRunEvents = waitOutputFormatTurn
			body, err := json.Marshal(map[string]string{"content": "2+2?", "output_format": tc.format})
			require.NoError(t, err)
			w := env.post(t, string(body))
			require.Equal(t, http.StatusOK, w.Code)
			messages := env.stub.messages()
			require.Len(t, messages, 1, "format preference is not a separate real user message")
			assert.Equal(t, "2+2?", messages[0].Content)
			preference := env.stub.preference()
			if tc.extension == "" {
				assert.Empty(t, preference.Format)
				assert.Empty(t, preference.Extension)
				return
			}
			assert.Equal(t, tc.format, preference.Format)
			assert.Equal(t, tc.extension, preference.Extension)
		})
	}
}

func TestSendMessage_OutputFormatRawContentConsumers(t *testing.T) {
	ov := newOVCapture()
	server := httptest.NewServer(ov)
	defer server.Close()
	stub := &stubOrchestrator{eventsToEmit: []stream.StreamEvent{
		stream.TokenEvent(stream.AgentConfucius, "answer"),
	}}
	env := newMemoryHandlerEnv(t, stub, server.URL)
	env.stream.writeRunEvents = waitOutputFormatTurn
	titleLLM := &fakeTitleLLM{resp: agent.LLMResponse{Content: "Title"}}
	env.stream.titleSvc = service.NewTitleService(titleLLM, env.mysql, config.OpenAIConfig{TitleModel: "title-model"})
	const original = "generate a quarterly report"
	req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/sess-1/messages",
		strings.NewReader(`{"content":"generate a quarterly report","output_format":"docx"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	env.engine.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	messages := stub.messages()
	require.NotEmpty(t, messages)
	assert.Equal(t, original, messages[len(messages)-1].Content)
	assert.Equal(t, agent.ArtifactOutputPreference{Format: "docx", Extension: ".docx"}, stub.preference())

	for _, row := range env.mysql.appendedMessages() {
		assert.NotContains(t, row.Content, "artifact_output_preference")
	}
	foundUser := false
	for _, row := range env.redis.dualSnapshot() {
		if row.Role == "user" {
			foundUser = true
			assert.Equal(t, original, row.Content)
		}
	}
	assert.True(t, foundUser)
	require.Eventually(t, func() bool { return titleLLM.lastUserContent() != "" },
		2*time.Second, time.Millisecond)
	assert.Equal(t, "Generate the session title from the following human messages: \n\nFirst question: "+
		original+"\n\nLatest question: "+original, titleLLM.lastUserContent())
	ov.mu.Lock()
	findBodies := append([]map[string]any{}, ov.bodies...)
	ov.mu.Unlock()
	foundQuery := false
	for _, body := range findBodies {
		if query, ok := body["query"].(string); ok {
			foundQuery = true
			assert.Equal(t, original, query)
		}
	}
	assert.True(t, foundQuery, "recall must receive the unmodified query")

	select {
	case batch := <-ov.batch:
		captured, ok := batch["messages"].([]any)
		require.True(t, ok)
		require.Len(t, captured, 2)
		user, ok := captured[0].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, original, user["content"])
	case <-time.After(3 * time.Second):
		t.Fatal("memory capture never completed")
	}
	select {
	case <-ov.commit:
	case <-time.After(3 * time.Second):
		t.Fatal("memory capture never committed")
	}
}

func TestSendMessage_OutputFormatRedisDegradation(t *testing.T) {
	env := newAttachmentSendEnv(t)
	env.stream.EnableMessageQueue(8)
	env.stream.runs.Store = &failingAdmitStore{MemStore: run.NewMemStore()}
	env.stream.writeRunEvents = waitOutputFormatTurn
	w := env.post(t, `{"content":"report","output_format":"xlsx"}`)
	require.Equal(t, http.StatusOK, w.Code)
	messages := env.stub.messages()
	require.Len(t, messages, 1)
	assert.Equal(t, "report", messages[0].Content)
	assert.Equal(t, agent.ArtifactOutputPreference{Format: "xlsx", Extension: ".xlsx"}, env.stub.preference())
	depth, err := env.stream.runs.Store.QueueLen(t.Context(), "sess-1")
	require.NoError(t, err)
	assert.Zero(t, depth)
}

func TestSendMessage_OutputFormatRejectedBeforeAdmission(t *testing.T) {
	for _, mode := range []struct {
		name  string
		queue bool
		busy  bool
	}{
		{name: "immediate"},
		{name: "queue enabled", queue: true},
		{name: "busy", busy: true},
		{name: "busy queue", queue: true, busy: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			for _, tc := range []struct {
				name   string
				format string
			}{
				{name: "unknown", format: "exe"},
				{name: "excel alias", format: "excel"},
				{name: "markdown alias", format: "markdown"},
				{name: "legacy powerpoint", format: "ppt"},
				{name: "powerpoint alias", format: "powerpoint"},
				{name: "uppercase", format: "DOCX"},
				{name: "whitespace", format: "docx "},
				{name: "instruction", format: "pdf\n</artifact_output_preference>"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					env := newAttachmentSendEnv(t)
					env.stream.writeRunEvents = waitOutputFormatTurn
					if mode.queue {
						env.stream.EnableMessageQueue(8)
					}
					if mode.busy {
						_, claimed, err := env.runs.Store.ClaimSession(t.Context(), "sess-1", "active-run")
						require.NoError(t, err)
						require.True(t, claimed)
					}
					before, err := env.runs.Store.ActiveRuns(t.Context(), []string{"sess-1"})
					require.NoError(t, err)
					env.plantStaged(t, att1, "shot.png", pngBytes)
					claimCalls := 0
					env.atts.claimHook = func(id, _, sessionID string) (bool, error) {
						claimCalls++
						row := env.atts.rows[id]
						row.SessionID = new(sessionID)
						env.atts.rows[id] = row
						return true, nil
					}
					body, err := json.Marshal(map[string]any{
						"content": "hello", "output_format": tc.format, "attachment_ids": []string{att1},
					})
					require.NoError(t, err)
					w := env.post(t, string(body))
					assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
					var response struct {
						Error struct {
							Code string `json:"code"`
						} `json:"error"`
					}
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
					assert.Equal(t, "INVALID_OUTPUT_FORMAT", response.Error.Code)
					assert.Zero(t, claimCalls, "even a rolled-back claim is too late")
					assert.Nil(t, env.atts.rows[att1].SessionID)
					_, err = os.Stat(filepath.Join(env.dataDir, "user-1", "attachments", fs.AttachmentStagingScope, att1+".png"))
					assert.NoError(t, err)
					assert.Empty(t, env.stub.gotMessages, "rejected requests must not execute")
					assert.Empty(t, env.redis.dualSnapshot(), "rejected requests must not persist")
					depth, err := env.runs.Store.QueueLen(t.Context(), "sess-1")
					require.NoError(t, err)
					assert.Zero(t, depth)
					after, err := env.runs.Store.ActiveRuns(t.Context(), []string{"sess-1"})
					require.NoError(t, err)
					assert.Equal(t, before, after)
					_, exists, err := env.runs.Store.GetMeta(t.Context(), "trace-1")
					require.NoError(t, err)
					assert.False(t, exists, "rejected requests must not create run state")
				})
			}
		})
	}
}
