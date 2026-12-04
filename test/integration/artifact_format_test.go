package integration

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/artifact"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/stream"
	"github.com/lush/blowball/pkg/tool"
	"github.com/lush/blowball/pkg/tool/xizhi"
)

type artifactFormatStore struct {
	mu    sync.Mutex
	blobs map[string][]byte
	puts  int
}

func (s *artifactFormatStore) Put(_ context.Context, userID, path string, data []byte) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.puts++
	version := fmt.Sprintf("version-%d", s.puts)
	s.blobs[userID+"/"+path+"/"+version] = append([]byte(nil), data...)
	return version, nil
}

func (s *artifactFormatStore) Get(_ context.Context, userID, path, version string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.blobs[userID+"/"+path+"/"+version]...), nil
}

func (s *artifactFormatStore) putCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.puts
}

func installArtifactFormatService(env *testEnv) (*formatArtifactIndex, *artifactFormatStore, string) {
	index := &formatArtifactIndex{records: []model.FileVersion{}}
	store := &artifactFormatStore{blobs: map[string][]byte{}}
	env.streamH.WithArtifactService(artifact.NewService(store, index, 1<<20))
	workspace := filepath.Join(env.dataDir, defaultUserID, "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		panic(err)
	}
	return index, store, workspace
}

func newArtifactFormatEnv(t *testing.T, llm agent.LLMClient) (*testEnv, *formatArtifactIndex, *artifactFormatStore, string) {
	t.Helper()
	env := newTestEnvWithRegistry(t, llm, tool.NewRegistry(), []string{xizhi.NameWriteFile})
	index, store, workspace := installArtifactFormatService(env)
	return env, index, store, workspace
}

func artifactTextResponse(content string) scriptedLLMResponse {
	return scriptedLLMResponse{tokens: []string{content}, content: content, finishReason: "stop"}
}

func writeSelectedFileResponse(t *testing.T, id, path, content string) scriptedLLMResponse {
	t.Helper()
	return scriptedLLMResponse{finishReason: "tool_calls", toolCalls: []agent.ToolCall{{
		ID: id, Function: agent.ToolCallFunction{
			Name: xizhi.NameWriteFile, Arguments: mustMarshalWriteArgs(t, path, content),
		},
	}}}
}

func artifactDone(t *testing.T, payloads []map[string]any) (map[string]any, map[string]any) {
	t.Helper()
	require.NotEmpty(t, payloads)
	meta, ok := payloads[len(payloads)-1]["meta"].(map[string]any)
	require.True(t, ok)
	usage, ok := meta[stream.MetaUsage].(map[string]any)
	require.True(t, ok)
	return meta, usage
}

func mismatchPayloads(payloads []map[string]any) []map[string]any {
	var out []map[string]any
	for _, payload := range payloads {
		meta, _ := payload["meta"].(map[string]any)
		if meta[stream.MetaCode] == agent.ArtifactFormatMismatchCode {
			out = append(out, payload)
		}
	}
	return out
}

func TestArtifactFormatIntegration_AutoHasZeroValidationOverhead(t *testing.T) {
	llm := newScriptedLLMClient(artifactTextResponse("answer"))
	env, _, store, _ := newArtifactFormatEnv(t, llm)
	response := env.postMessage(`{"content":"question","output_format":"auto"}`, authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	types, payloads := parseSSEBody(t, response.Body.String())
	assert.Equal(t, 1, len(llm.turnRequests()))
	assert.NotContains(t, types, stream.EventAgentError)
	meta, usage := artifactDone(t, payloads)
	assert.NotContains(t, meta, stream.MetaArtifactValidationSkipped)
	assert.NotContains(t, usage, "error")
	assert.Zero(t, store.putCount())
}

func TestArtifactFormatIntegration_IntentFalsePreservesOrdinaryAnswer(t *testing.T) {
	llm := newScriptedLLMClient(
		scriptedLLMResponse{tokens: []string{"4"}, content: "4", finishReason: "stop", usage: agent.Usage{PromptTokens: 10, CompletionTokens: 1, TotalTokens: 11}},
		scriptedLLMResponse{content: `{"needs_artifact":false}`, finishReason: "stop", usage: agent.Usage{PromptTokens: 20, CompletionTokens: 1, TotalTokens: 21}},
	)
	env, _, store, _ := newArtifactFormatEnv(t, llm)
	response := env.postMessage(`{"content":"2+2?","output_format":"pdf"}`, authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	types, payloads := parseSSEBody(t, response.Body.String())
	assert.NotContains(t, types, stream.EventAgentError)
	meta, usage := artifactDone(t, payloads)
	assert.NotContains(t, meta, stream.MetaArtifactValidationSkipped)
	assert.NotContains(t, usage, "error")
	assert.Equal(t, 2, len(llm.turnRequests()))
	assert.Equal(t, 128, llm.turnRequests()[1].MaxCompletionTokens)
	assert.Nil(t, llm.turnRequests()[1].Tools)
	assert.Zero(t, store.putCount())
	env.waitForPersistedTurn(t, defaultSessionID, 2)
	rows := env.mysqlFake.messagesFor(defaultSessionID)
	require.Len(t, rows, 2)
	assert.Equal(t, "2+2?", rows[0].Content)
	assert.Equal(t, "4", rows[1].Content)
}

func TestArtifactFormatIntegration_MissingDocumentCorrectsThenFinalizesOnce(t *testing.T) {
	const path = "reports/report.docx"
	const link = "[report](blowball://workspace/" + path + ")"
	llm := newScriptedLLMClient(
		artifactTextResponse("report body only"),
		scriptedLLMResponse{content: `{"needs_artifact":true}`, finishReason: "stop"},
		writeSelectedFileResponse(t, "write-docx", path, "docx bytes"),
		artifactTextResponse(link),
	)
	env, index, store, _ := newArtifactFormatEnv(t, llm)
	response := env.postMessage(`{"content":"write a quarterly report","output_format":"docx"}`, authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	types, payloads := parseSSEBody(t, response.Body.String())
	requireEventSubsequence(t, types, []string{
		stream.EventToken, stream.EventAgentError, stream.EventToolCall,
		stream.EventToolResult, stream.EventToken, stream.EventArtifact, stream.EventDone,
	})
	mismatches := mismatchPayloads(payloads)
	require.Len(t, mismatches, 1)
	meta := mismatches[0]["meta"].(map[string]any)
	assert.Equal(t, true, meta[stream.MetaRetry])
	assert.Equal(t, ".docx", meta[stream.MetaExpectedExtension])
	_, usage := artifactDone(t, payloads)
	assert.NotContains(t, usage, "error")
	assert.Equal(t, 4, len(llm.turnRequests()))
	assert.Equal(t, 1, store.putCount())
	assert.Len(t, index.records, 1)
	assert.Equal(t, path, index.records[0].Path)

	entries, err := env.redisSvc.RunStore().ReadEvents(t.Context(), response.Header().Get("X-Run-Id"), "", 0)
	require.NoError(t, err)
	foundRetry := false
	for _, entry := range entries {
		if entry.Event.Meta[stream.MetaCode] == agent.ArtifactFormatMismatchCode {
			foundRetry = foundRetry || entry.Event.Meta[stream.MetaRetry] == true
		}
	}
	assert.True(t, foundRetry, "the resumable event log must preserve retry metadata")

	env.waitForPersistedTurn(t, defaultSessionID, 7)
	rows := env.mysqlFake.messagesFor(defaultSessionID)
	require.Len(t, rows, 7) // includes the durable artifact marker after the corrected reply
	userRows := 0
	for _, row := range rows {
		if row.Role == model.RoleUser {
			userRows++
			assert.Equal(t, "write a quarterly report", row.Content)
		}
		assert.NotContains(t, row.Content, "Required format extension")
	}
	assert.Equal(t, 1, userRows)
	assert.Equal(t, "report body only", rows[1].Content)
	assert.Equal(t, model.MessageStatusArtifactFormatRetry, rows[2].Status)
	assert.Equal(t, link, rows[5].Content)
	assert.Equal(t, model.EventTypeArtifact, rows[6].EventType)
	for _, request := range llm.requests() {
		if request.Model == scriptedTitleModel {
			assert.NotContains(t, fmt.Sprint(request.Messages), "Required format extension")
		}
	}
}

func TestArtifactFormatIntegration_WrongFormatSkipsIntentAndCorrects(t *testing.T) {
	const htmlPath = "draft.html"
	const docxPath = "reports/report.docx"
	htmlLink := "[draft](blowball://workspace/" + htmlPath + ")"
	docxLink := "[report](blowball://workspace/" + docxPath + ")"
	llm := newScriptedLLMClient(
		artifactTextResponse(htmlLink),
		writeSelectedFileResponse(t, "write-docx", docxPath, "docx bytes"),
		artifactTextResponse(docxLink),
	)
	env, index, store, workspace := newArtifactFormatEnv(t, llm)
	require.NoError(t, os.WriteFile(filepath.Join(workspace, htmlPath), []byte("html bytes"), 0o644))

	response := env.postMessage(`{"content":"write report","output_format":"docx"}`, authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	_, payloads := parseSSEBody(t, response.Body.String())
	require.Len(t, mismatchPayloads(payloads), 1)
	_, usage := artifactDone(t, payloads)
	assert.NotContains(t, usage, "error")
	assert.Equal(t, 3, len(llm.turnRequests()), "an existing wrong-format link must not trigger intent classification")
	assert.Equal(t, 2, store.putCount(), "both actually linked valid files finalize after the successful correction")
	require.Len(t, index.records, 2)
	paths := []string{index.records[0].Path, index.records[1].Path}
	assert.ElementsMatch(t, []string{htmlPath, docxPath}, paths)
}

func TestArtifactFormatIntegration_InvalidTargetFailsAfterOneCorrection(t *testing.T) {
	const link = "[missing](blowball://workspace/missing.docx)"
	llm := newScriptedLLMClient(
		artifactTextResponse(link),
		artifactTextResponse(link),
	)
	env, index, store, _ := newArtifactFormatEnv(t, llm)
	response := env.postMessage(`{"content":"write report","output_format":"docx"}`, authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	_, payloads := parseSSEBody(t, response.Body.String())
	mismatches := mismatchPayloads(payloads)
	require.Len(t, mismatches, 2)
	assert.Equal(t, true, mismatches[0]["meta"].(map[string]any)[stream.MetaRetry])
	assert.NotContains(t, mismatches[1]["meta"], stream.MetaRetry)
	_, usage := artifactDone(t, payloads)
	assert.Contains(t, usage["error"], "artifact format mismatch")
	assert.Equal(t, 2, len(llm.turnRequests()))
	assert.Zero(t, store.putCount())
	assert.Empty(t, index.records)
	env.waitForPersistedTurn(t, defaultSessionID, 5)
	for _, row := range env.mysqlFake.messagesFor(defaultSessionID) {
		assert.NotContains(t, row.Content, "Required format extension")
	}
}

func TestArtifactFormatIntegration_TerminalFailureStillAnnouncesActualArtifact(t *testing.T) {
	const path = "draft.html"
	const link = "[draft](blowball://workspace/" + path + ")"
	llm := newScriptedLLMClient(
		artifactTextResponse(link),
		artifactTextResponse(link),
	)
	env, index, store, workspace := newArtifactFormatEnv(t, llm)
	require.NoError(t, os.WriteFile(filepath.Join(workspace, path), []byte("html bytes"), 0o644))

	response := env.postMessage(`{"content":"write report","output_format":"docx"}`, authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	types, payloads := parseSSEBody(t, response.Body.String())
	assert.Contains(t, types, stream.EventArtifact)
	_, usage := artifactDone(t, payloads)
	assert.Contains(t, usage["error"], "artifact format mismatch")
	assert.Equal(t, 1, store.putCount())
	require.Len(t, index.records, 1)
	assert.Equal(t, path, index.records[0].Path)
}

func TestArtifactFormatIntegration_IntentFailureFailsOpen(t *testing.T) {
	llm := newScriptedLLMClient(
		artifactTextResponse("ordinary answer"),
		scriptedLLMResponse{content: `{"needs_artifact":false,"unknown":true}`, finishReason: "stop"},
	)
	env, _, store, _ := newArtifactFormatEnv(t, llm)
	response := env.postMessage(`{"content":"question","output_format":"docx"}`, authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	types, payloads := parseSSEBody(t, response.Body.String())
	assert.NotContains(t, types, stream.EventAgentError)
	meta, usage := artifactDone(t, payloads)
	assert.Equal(t, true, meta[stream.MetaArtifactValidationSkipped])
	assert.NotContains(t, usage, "error")
	assert.Equal(t, 2, len(llm.turnRequests()))
	assert.Zero(t, store.putCount())
}

type blockingArtifactIntent struct {
	inner   *scriptedLLMClient
	entered chan struct{}
	once    sync.Once
}

func (c *blockingArtifactIntent) StreamChat(ctx context.Context, req agent.LLMRequest, onToken func(string) error, onReasoning func(string) error) (agent.LLMResponse, error) {
	if req.MaxCompletionTokens == 128 {
		c.once.Do(func() { close(c.entered) })
		<-ctx.Done()
		return agent.LLMResponse{}, ctx.Err()
	}
	return c.inner.StreamChat(ctx, req, onToken, onReasoning)
}

func TestArtifactFormatIntegration_CancellationSkipsFailOpenAndCorrection(t *testing.T) {
	scripted := newScriptedLLMClient(artifactTextResponse("answer"))
	client := &blockingArtifactIntent{inner: scripted, entered: make(chan struct{})}
	env, _, _, _ := newArtifactFormatEnv(t, client)
	token := authToken(t, defaultUserID)
	responseCh := env.postMessageAsync(`{"content":"write report","output_format":"docx"}`, token)
	select {
	case <-client.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("turn never reached intent classification")
	}
	runID := busyRunID(t, env, token)
	cancelResponse := env.turnRequest(http.MethodPost, runID, token)
	require.Equal(t, http.StatusOK, cancelResponse.Code, cancelResponse.Body.String())
	response := awaitFormatResponse(t, responseCh)
	assert.NotContains(t, response.Body.String(), agent.ArtifactFormatMismatchCode)
	assert.NotContains(t, response.Body.String(), stream.MetaArtifactValidationSkipped)
	require.Eventually(t, func() bool {
		return env.miniRedis.HGet("run:"+runID+":meta", "status") == "cancelled"
	}, 5*time.Second, 20*time.Millisecond)
	assert.Len(t, scripted.turnRequests(), 1, "cancellation must not launch intent retry or a correction model round")
	env.waitForPersistedTurn(t, defaultSessionID, 2)
}

func TestArtifactFormatIntegration_RoundCapDoesNotPermitCorrection(t *testing.T) {
	llm := newScriptedLLMClient(
		writeSelectedFileResponse(t, "write-html", "draft.html", "html bytes"),
		artifactTextResponse("wrap up without a link"),
		scriptedLLMResponse{content: `{"needs_artifact":true}`, finishReason: "stop"},
	)
	agents := agentConfigWithTools([]string{xizhi.NameWriteFile})
	agents.Confucius.MaxRounds = 1
	env := newTestEnvWithAgents(t, llm, agents)
	installArtifactFormatService(env)

	response := env.postMessage(`{"content":"write report","output_format":"docx"}`, authToken(t, defaultUserID))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	_, payloads := parseSSEBody(t, response.Body.String())
	mismatches := mismatchPayloads(payloads)
	require.Len(t, mismatches, 1)
	assert.NotContains(t, mismatches[0]["meta"], stream.MetaRetry)
	_, usage := artifactDone(t, payloads)
	assert.Contains(t, usage["error"], "artifact format mismatch")
	usageMeta := usage["meta"].(map[string]any)
	assert.Equal(t, true, usageMeta["round_capped"])
	assert.Equal(t, 3, len(llm.turnRequests()), "round cap allows wrap-up and intent only, never an extra correction round")
}
