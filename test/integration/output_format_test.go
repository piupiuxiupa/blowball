package integration

import (
	"context"
	"encoding/json"
	"io"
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
	"github.com/lush/blowball/pkg/artifact"
	"github.com/lush/blowball/pkg/handler"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/run"
	"github.com/lush/blowball/pkg/stream"
	"github.com/lush/blowball/pkg/tool"
	"github.com/lush/blowball/pkg/tool/xizhi"
)

func currentFormatMessage(t *testing.T, req agent.LLMRequest) agent.Message {
	t.Helper()
	for i := len(req.Messages) - 1; i >= 0; i-- {
		message := req.Messages[i]
		if message.Role == "user" && message.RuntimeStatus == "" {
			return message
		}
	}
	t.Fatal("no current user message in model request")
	return agent.Message{}
}

func TestOutputFormat_ImmediateTurns(t *testing.T) {
	llm := newScriptedLLMClient(
		scriptedLLMResponse{tokens: []string{"first answer"}, content: "first answer", finishReason: "stop"},
		scriptedLLMResponse{tokens: []string{"second answer"}, content: "second answer", finishReason: "stop"},
		scriptedLLMResponse{tokens: []string{"third answer"}, content: "third answer", finishReason: "stop"},
	)
	env := newTestEnv(t, llm)
	token := authToken(t, defaultUserID)
	for i, tc := range []struct {
		name    string
		body    string
		content string
		format  string
	}{
		{name: "word", body: `{"content":"first question","output_format":"docx"}`, content: "first question", format: "docx"},
		{name: "pdf", body: `{"content":"second question","output_format":"pdf"}`, content: "second question", format: "pdf"},
		{name: "auto", body: `{"content":"third question","output_format":"auto"}`, content: "third question"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := env.postMessage(tc.body, token)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			requests := llm.turnRequests()
			require.Len(t, requests, i+1)
			request := requests[i]
			current := currentFormatMessage(t, request)
			if tc.format == "" {
				assert.Equal(t, tc.content, current.Content)
			} else {
				assert.Contains(t, current.Content, tc.content+"\n\n<artifact_output_preference>")
				assert.Contains(t, current.Content, "format: "+tc.format+"\n")
				assert.Contains(t, current.Content, "apply_only_when_an_artifact_is_otherwise_needed: true")
			}
			blocks := 0
			for _, message := range request.Messages {
				blocks += strings.Count(message.Content, "<artifact_output_preference>")
			}
			if tc.format == "" {
				assert.Zero(t, blocks, "auto must not replay the earlier docx/pdf block")
			} else {
				assert.Equal(t, 1, blocks, "only the current user carries a format block")
			}
		})
	}
	rows := env.mysqlFake.messagesFor(defaultSessionID)
	require.Len(t, rows, 6)
	assert.Equal(t, "first question", rows[0].Content)
	assert.Equal(t, "second question", rows[2].Content)
	assert.Equal(t, "third question", rows[4].Content)
	cached, err := env.redisSvc.GetMessages(t.Context(), defaultSessionID)
	require.NoError(t, err)
	require.Len(t, cached, 6)
	for _, raw := range cached {
		var row model.Message
		require.NoError(t, json.Unmarshal(raw, &row))
		assert.NotContains(t, row.Content, "artifact_output_preference")
	}
	w := env.getSessionMessages(defaultSessionID, "", token)
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), "artifact_output_preference")
}

func TestOutputFormat_InvalidAdmission(t *testing.T) {
	llm := newScriptedLLMClient()
	env := newQueueEnv(t, llm, queueCatalogConfig(), 8)
	store := env.redisSvc.RunStore()
	_, claimed, err := store.ClaimSession(t.Context(), defaultSessionID, "active")
	require.NoError(t, err)
	require.True(t, claimed)
	w := env.postMessage(`{"content":"report","output_format":"excel"}`, authToken(t, defaultUserID))
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "INVALID_OUTPUT_FORMAT")
	assert.Zero(t, llm.callCount(), "invalid admission must not call the turn or title model")
	assert.Empty(t, env.mysqlFake.messagesFor(defaultSessionID))
	depth, err := store.QueueLen(t.Context(), defaultSessionID)
	require.NoError(t, err)
	assert.Zero(t, depth)
}

func awaitFormatResponse(t *testing.T, response <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case w := <-response:
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return w
	case <-time.After(5 * time.Second):
		t.Fatal("message stream did not complete")
		return nil
	}
}

func TestOutputFormat_QueuedTurns(t *testing.T) {
	llm := newScriptedLLMClient(
		scriptedLLMResponse{tokens: []string{"answer A"}, content: "answer A", finishReason: "stop"},
		scriptedLLMResponse{tokens: []string{"answer B"}, content: "answer B", finishReason: "stop"},
		scriptedLLMResponse{tokens: []string{"answer C"}, content: "answer C", finishReason: "stop"},
	)
	gated := newGatedLLM(llm)
	defer gated.release()
	env := newQueueEnv(t, gated, queueCatalogConfig(), 8)
	token := authToken(t, defaultUserID)
	first := env.postMessageAsync(`{"content":"question A","output_format":"docx"}`, token)
	select {
	case <-gated.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("first turn never reached the model")
	}
	second := env.postMessageAsync(`{"content":"question B","output_format":"xlsx"}`, token)
	store := env.redisSvc.RunStore()
	require.Eventually(t, func() bool {
		depth, err := store.QueueLen(t.Context(), defaultSessionID)
		return err == nil && depth == 1
	}, 2*time.Second, time.Millisecond)
	third := env.postMessageAsync(`{"content":"question C"}`, token)
	require.Eventually(t, func() bool {
		depth, err := store.QueueLen(t.Context(), defaultSessionID)
		return err == nil && depth == 2
	}, 2*time.Second, time.Millisecond)
	entries, err := store.QueueEntries(t.Context(), defaultSessionID)
	require.NoError(t, err)
	require.Len(t, entries, 2)
	assert.Equal(t, "xlsx", entries[0].OutputFormat)
	assert.Equal(t, "question B", entries[0].Content)
	assert.Empty(t, entries[1].OutputFormat)
	assert.Equal(t, "question C", entries[1].Content)
	gated.release()
	awaitFormatResponse(t, first)
	secondReply := awaitFormatResponse(t, second)
	thirdReply := awaitFormatResponse(t, third)
	assert.Contains(t, secondReply.Body.String(), "event: queued")
	assert.Contains(t, thirdReply.Body.String(), "event: queued")
	assert.Equal(t, entries[0].RunID, secondReply.Header().Get("X-Run-Id"))
	requests := llm.turnRequests()
	require.Len(t, requests, 3)
	assert.Contains(t, currentFormatMessage(t, requests[0]).Content, "format: docx\n")
	assert.Contains(t, currentFormatMessage(t, requests[1]).Content, "format: xlsx\n")
	assert.Equal(t, "question C", currentFormatMessage(t, requests[2]).Content)
	for _, message := range requests[2].Messages {
		assert.NotContains(t, message.Content, "<artifact_output_preference>")
	}
	rows := env.mysqlFake.messagesFor(defaultSessionID)
	require.Len(t, rows, 6)
	assert.Equal(t, "question A", rows[0].Content)
	assert.Equal(t, "question B", rows[2].Content)
	assert.Equal(t, "question C", rows[4].Content)
}

func TestOutputFormat_ReconcilerSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name   string
		format string
	}{
		{name: "concrete", format: "pdf"},
		{name: "legacy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			llm := newScriptedLLMClient(scriptedLLMResponse{tokens: []string{"answer"}, content: "answer", finishReason: "stop"})
			env := newQueueEnv(t, llm, queueCatalogConfig(), 8)
			store := env.redisSvc.RunStore()
			_, claimed, err := store.ClaimSession(t.Context(), defaultSessionID, "crashed")
			require.NoError(t, err)
			require.True(t, claimed)
			entry := run.QueueEntry{
				RunID: "restored-run", SessionID: defaultSessionID, UserID: defaultUserID,
				Content: "restored question", OutputFormat: tc.format, Model: "gpt-5", EnqueuedAt: time.Now(),
				Selection: run.QueueSelection{Model: "gpt-5", MaxContextTokens: 400000, MaxCompletionTokens: 512},
			}
			admitted, err := store.AdmitMessage(t.Context(), defaultSessionID, entry, 8)
			require.NoError(t, err)
			require.Equal(t, run.AdmitQueued, admitted.Outcome)
			require.NoError(t, store.ReleaseSession(t.Context(), defaultSessionID, "crashed"))
			reconciler := handler.NewQueueReconciler(env.streamH, 10*time.Millisecond)
			reconciler.Start()
			defer reconciler.Close()
			require.Eventually(t, func() bool {
				meta, ok, err := store.GetMeta(t.Context(), entry.RunID)
				return err == nil && ok && meta.Status == run.StatusDone
			}, 3*time.Second, time.Millisecond)
			requests := llm.turnRequests()
			require.Len(t, requests, 1)
			current := currentFormatMessage(t, requests[0])
			if tc.format == "" {
				assert.Equal(t, "restored question", current.Content)
			} else {
				assert.Contains(t, current.Content, "format: pdf\nextension: .pdf")
			}
			assert.Equal(t, "restored question", env.mysqlFake.messagesFor(defaultSessionID)[0].Content)
		})
	}
}

type formatArtifactIndex struct {
	artifact.Index
	records []model.FileVersion
}

func (i *formatArtifactIndex) InsertVersion(_ context.Context, rec model.FileVersion) error {
	i.records = append(i.records, rec)
	return nil
}

func (i *formatArtifactIndex) LatestVersion(_ context.Context, userID, path string) (*model.FileVersion, error) {
	for n := len(i.records) - 1; n >= 0; n-- {
		rec := i.records[n]
		if rec.UserID == userID && rec.Path == path {
			return &rec, nil
		}
	}
	return nil, nil
}

func TestOutputFormat_ArtifactFinalization(t *testing.T) {
	const path = "reports/report_2026-11-16.md"
	const document = "# Quarterly Report\n\nGeneration date: 2026-11-16\n\n## Summary\n\nA complete report."
	const link = "[report](blowball://workspace/reports/report_2026-11-16.md)"
	llm := newScriptedLLMClient(
		scriptedLLMResponse{tokens: []string{"4"}, content: "4", finishReason: "stop"},
		scriptedLLMResponse{finishReason: "tool_calls", toolCalls: []agent.ToolCall{{
			ID: "write-report", Function: agent.ToolCallFunction{
				Name: xizhi.NameWriteFile, Arguments: mustMarshalWriteArgs(t, path, document),
			},
		}}},
		scriptedLLMResponse{tokens: []string{link}, content: link, finishReason: "stop"},
		scriptedLLMResponse{tokens: []string{link}, content: link, finishReason: "stop"},
	)
	env := newTestEnvWithRegistry(t, llm, tool.NewRegistry(), []string{xizhi.NameWriteFile})
	index := &formatArtifactIndex{records: []model.FileVersion{}}
	uploads := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil || r.Method != http.MethodPost || string(data) != document {
			http.Error(w, "invalid version upload", http.StatusBadRequest)
			return
		}
		uploads <- r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"versionId":"version-1"}`)
	}))
	defer server.Close()
	env.streamH.WithArtifactService(artifact.NewService(artifact.NewOfficeVersStore(server.URL), index, 1<<20))
	workspace := filepath.Join(env.dataDir, defaultUserID, "workspace")
	require.NoError(t, os.MkdirAll(workspace, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(workspace, "unlinked.md"), []byte("old document"), 0o644))
	token := authToken(t, defaultUserID)

	plain := env.postMessage(`{"content":"2+2?","output_format":"pdf"}`, token)
	require.Equal(t, http.StatusOK, plain.Code, plain.Body.String())
	types, _ := parseSSEBody(t, plain.Body.String())
	assert.NotContains(t, types, stream.EventArtifact, "a preference must not force a file or discover existing files")
	assert.Empty(t, index.records)

	for n, tc := range []struct {
		name string
		body string
		op   string
	}{
		{name: "selected markdown", body: `{"content":"generate a quarterly report","output_format":"md"}`, op: "create"},
		// A scripted model may ignore the next preference. The backend must not
		// introduce conversion, extension enforcement, or a generation retry.
		{name: "collector does not enforce format", body: `{"content":"link the report again","output_format":"docx"}`, op: "update"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := env.postMessage(tc.body, token)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			types, payloads := parseSSEBody(t, w.Body.String())
			artifactCount := 0
			for pos, typ := range types {
				if typ != stream.EventArtifact {
					continue
				}
				artifactCount++
				assert.Less(t, pos, len(types)-1, "artifact must precede done")
				var info stream.ArtifactInfo
				content, ok := payloads[pos]["content"].(string)
				require.True(t, ok)
				require.NoError(t, json.Unmarshal([]byte(content), &info))
				assert.Equal(t, path, info.Path)
				assert.Equal(t, "version-1", info.VersionID)
				assert.Equal(t, tc.op, info.Op)
			}
			assert.Equal(t, 1, artifactCount)
			assert.Equal(t, stream.EventDone, types[len(types)-1])
			require.Len(t, index.records, 1, "unchanged content reuses its version regardless of preference")
			assert.Equal(t, defaultUserID, index.records[0].UserID)
			assert.Equal(t, path, index.records[0].Path)
			assert.Equal(t, "version-1", index.records[0].VersionID)
			assert.Len(t, llm.turnRequests(), n+3, "no format-enforcement LLM retry")
		})
	}
	select {
	case uploadedPath := <-uploads:
		assert.Equal(t, "/documents/"+defaultUserID+"/"+path, uploadedPath)
	default:
		t.Fatal("artifact did not reach the existing office-vers snapshot path")
	}
	assert.Empty(t, uploads, "dedup must not write a second snapshot")
	data, err := os.ReadFile(filepath.Join(workspace, path))
	require.NoError(t, err)
	assert.Equal(t, document, string(data))
}
