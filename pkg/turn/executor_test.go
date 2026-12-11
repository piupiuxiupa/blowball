package turn

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/run"
	"github.com/lush/blowball/pkg/service"
	"github.com/lush/blowball/pkg/sessionlog"
	"github.com/lush/blowball/pkg/stream"
)

type executorMessages struct {
	service.MySQLStore
	service.RedisStore
	rows []model.Message
	raws [][]byte
}

func (s *executorMessages) ListMessages(context.Context, string) ([]model.Message, error) {
	return s.rows, nil
}

func (s *executorMessages) ListToolCalls(context.Context, string) ([]model.ToolCall, error) {
	return []model.ToolCall{}, nil
}

func (s *executorMessages) GetMessages(context.Context, string) ([][]byte, error) {
	return s.raws, nil
}

func (s *executorMessages) SetMessages(_ context.Context, _ string, raws [][]byte) error {
	s.raws = raws
	return nil
}

func (s *executorMessages) AppendMessagesCache(_ context.Context, _ string, raws [][]byte) error {
	s.raws = append(s.raws, raws...)
	return nil
}

func (s *executorMessages) AppendMessages(_ context.Context, rows []model.Message) ([]int64, error) {
	s.rows = append(s.rows, rows...)
	return make([]int64, len(rows)), nil
}

func (s *executorMessages) AppendFinalBatch(_ context.Context, rows []model.Message, _ []model.ToolCall) error {
	s.rows = append(s.rows, rows...)
	return nil
}

func (s *executorMessages) UpdateSessionTime(context.Context, string) error { return nil }

type executorRecorder struct {
	messages    []agent.Message
	preference  agent.ArtifactOutputPreference
	validator   agent.ArtifactValidator
	turnCtx     context.Context
	turnErr     error
	auditEvents []model.SessionLogEvent
	entered     chan struct{}
	release     chan struct{}
}

func (r *executorRecorder) Handle(
	ctx context.Context,
	_, _ string,
	messages []agent.Message,
	hub *stream.Hub,
	hooks TurnHooks,
	_ agent.ModelOverride,
) ([]stream.StreamEvent, map[string]any, error) {
	r.messages = messages
	r.preference = agent.ArtifactOutputPreferenceFromContext(ctx)
	r.validator = agent.ArtifactValidatorFromContext(ctx)
	r.turnCtx = ctx
	if r.entered != nil {
		close(r.entered)
	}
	if r.release != nil {
		<-r.release
	}
	defer hooks.Tap.Close()
	for _, event := range r.auditEvents {
		sessionlog.FromContext(ctx).Record(ctx, event)
	}
	event := stream.TokenEvent(stream.AgentConfucius, "answer")
	hub.Send(event)
	hub.Send(stream.DoneEvent(nil))
	return []stream.StreamEvent{event}, nil, r.turnErr
}

type executorCitationLLM struct {
	requests []agent.LLMRequest
}

func (c *executorCitationLLM) StreamChat(
	_ context.Context,
	req agent.LLMRequest,
	_ func(string) error,
	_ func(string) error,
) (agent.LLMResponse, error) {
	c.requests = append(c.requests, req)
	return agent.LLMResponse{FinishReason: "stop", Content: "answer"}, nil
}

func newExecutorFormatEnv(t *testing.T) (*Executor, *executorMessages, *executorRecorder) {
	t.Helper()
	store := &executorMessages{rows: []model.Message{}, raws: [][]byte{}}
	deps := service.SessionDeps{MySQL: store, Redis: store}
	sessions := service.NewSessionService(deps)
	recorder := &executorRecorder{}
	executor := NewExecutor(Dependencies{
		Sessions: sessions, Messages: service.NewMessageService(deps, sessions.SaveMessage),
		Orchestrator: recorder, DataDir: t.TempDir(), Runs: run.NewManager(run.NewMemStore(), run.NewRegistry()),
	})
	return executor, store, recorder
}

func startFormatTurn(t *testing.T, executor *Executor, req *Request) {
	t.Helper()
	started, err := executor.Start(t.Context(), req)
	require.NoError(t, err)
	select {
	case <-started.TurnDone:
	case <-time.After(3 * time.Second):
		t.Fatal("turn never completed")
	}
	result := <-started.ResultCh
	require.NoError(t, result.Err)
}

func TestExecutor_CiteSourcesReachInteractiveRoot(t *testing.T) {
	for _, tc := range []struct {
		name        string
		citeSources bool
	}{
		{name: "enabled", citeSources: true},
		{name: "disabled", citeSources: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			executor, _, _ := newExecutorFormatEnv(t)
			client := &executorCitationLLM{}
			orchestrator, err := agent.NewOrchestrator(client, &config.Config{
				Agents: config.AgentsConfig{
					Confucius: config.AgentConfig{Name: "Confucius", SystemPrompt: "root"},
					Subagent: config.SubAgentConfig{
						AgentConfig:      config.AgentConfig{Name: "Chongzhi"},
						MaxDepth:         1,
						MaxConcurrent:    1,
						MaxTotalPerTurn:  1,
						MaxSnapshotBytes: 1 << 20,
					},
				},
			}, nil, nil, nil, nil)
			require.NoError(t, err)
			executor.orch = NewOrchestratorAdapter(orchestrator)

			startFormatTurn(t, executor, &Request{
				SessionID: "session", UserID: "user", RunID: "run", Content: "question",
				CiteSources: tc.citeSources, UserMsgTime: time.Now(),
			})

			require.NotEmpty(t, client.requests)
			request := client.requests[0]
			require.NotEmpty(t, request.Messages)
			assert.Equal(t, "system", request.Messages[0].Role)
			assert.Equal(t, tc.citeSources, strings.Contains(request.Messages[0].Content, "## Source Citations"))
			assert.Equal(t, tc.citeSources, strings.Contains(string(request.Tools), `"name":"cite_sources"`))
		})
	}
}

func TestExecutor_OutputFormatLeavesRealUserMessageUnchanged(t *testing.T) {
	for _, tc := range []struct {
		name       string
		prefix     string
		format     OutputFormat
		want       string
		preference agent.ArtifactOutputPreference
	}{
		{name: "prefix and docx", prefix: "resource manifest", format: "docx", want: "resource manifest\n\noriginal question", preference: agent.ArtifactOutputPreference{Format: "docx", Extension: ".docx"}},
		{name: "prefix and pptx", prefix: "resource manifest", format: "pptx", want: "resource manifest\n\noriginal question", preference: agent.ArtifactOutputPreference{Format: "pptx", Extension: ".pptx"}},
		{name: "prefix and auto", prefix: "resource manifest", want: "resource manifest\n\noriginal question"},
		{name: "explicit auto", format: "auto", want: "original question"},
		{name: "no prefix", format: "pdf", want: "original question", preference: agent.ArtifactOutputPreference{Format: "pdf", Extension: ".pdf"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			executor, store, recorder := newExecutorFormatEnv(t)
			startFormatTurn(t, executor, &Request{
				SessionID: "session", UserID: "user", RunID: "run", Content: "original question",
				OutputFormat: tc.format, LLMContextPrefix: tc.prefix, UserMsgTime: time.Now(),
			})
			require.Len(t, recorder.messages, 1)
			assert.Equal(t, tc.want, recorder.messages[0].Content)
			assert.NotContains(t, recorder.messages[0].Content, "artifact_output_preference")
			assert.Equal(t, tc.preference, recorder.preference)
			require.NotEmpty(t, store.rows)
			assert.Equal(t, "original question", store.rows[0].Content)
		})
	}
}

func TestExecutor_OutputFormatImages(t *testing.T) {
	for _, tc := range []struct {
		name    string
		missing bool
	}{
		{name: "inline"},
		{name: "missing file", missing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			executor, store, recorder := newExecutorFormatEnv(t)
			if !tc.missing {
				dir := filepath.Join(executor.dataDir, "user", "attachments", "session")
				require.NoError(t, os.MkdirAll(dir, 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "image.png"), []byte("image bytes"), 0o644))
			}
			startFormatTurn(t, executor, &Request{
				SessionID: "session", UserID: "user", RunID: "run", Content: "describe image", OutputFormat: "md",
				Attachments: []model.MessageAttachmentRef{{ID: "image", Filename: "shot.png", MIME: "image/png"}},
				UserMsgTime: time.Now(),
			})
			require.Len(t, recorder.messages, 1)
			message := recorder.messages[0]
			assert.Contains(t, message.Content, "describe image")
			assert.NotContains(t, message.Content, "artifact_output_preference")
			assert.Equal(t, agent.ArtifactOutputPreference{Format: "md", Extension: ".md"}, recorder.preference)
			if tc.missing {
				assert.Empty(t, message.Images)
				assert.Contains(t, message.Content, "[图片: shot.png]")
			} else {
				require.Len(t, message.Images, 1)
				assert.Equal(t, []byte("image bytes"), message.Images[0].Data)
			}
			assert.Equal(t, "describe image", store.rows[0].Content)
			assert.Len(t, store.rows[0].Attachments, 1)
		})
	}
}

func TestExecutor_OutputFormatHistoryKeepsRealUsersCanonical(t *testing.T) {
	executor, store, recorder := newExecutorFormatEnv(t)
	for i, tc := range []struct {
		name       string
		format     OutputFormat
		content    string
		preference agent.ArtifactOutputPreference
	}{
		{name: "word", format: "docx", content: "first question", preference: agent.ArtifactOutputPreference{Format: "docx", Extension: ".docx"}},
		{name: "slides", format: "pptx", content: "second question", preference: agent.ArtifactOutputPreference{Format: "pptx", Extension: ".pptx"}},
		{name: "auto", content: "third question"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			startFormatTurn(t, executor, &Request{
				SessionID: "session", UserID: "user", RunID: tc.name, Content: tc.content,
				OutputFormat: tc.format, UserMsgTime: time.Now(),
			})
			messages := recorder.messages
			require.Len(t, messages, i*2+1)
			for _, message := range messages {
				assert.NotContains(t, message.Content, "artifact_output_preference")
			}
			assert.Equal(t, tc.content, messages[len(messages)-1].Content)
			assert.Equal(t, tc.preference, recorder.preference)
		})
	}
	require.Len(t, store.rows, 6)
	for _, row := range store.rows {
		assert.NotContains(t, row.Content, "artifact_output_preference")
	}
	for _, raw := range store.raws {
		var row model.Message
		require.NoError(t, json.Unmarshal(raw, &row))
		assert.NotContains(t, row.Content, "artifact_output_preference")
	}
}

func TestExecutor_OutputFormatCompactionOverlay(t *testing.T) {
	for _, tc := range []struct {
		name       string
		summarized bool
		images     bool
	}{
		{name: "retained"},
		{name: "retained image", images: true},
		{name: "summarized", summarized: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			executor, store, recorder := newExecutorFormatEnv(t)
			req := &Request{
				SessionID: "session", UserID: "user", RunID: "run", Content: "current report", OutputFormat: "pdf",
				LLMContextPrefix: "resource manifest", UserMsgTime: time.Now(),
			}
			if tc.images {
				dir := filepath.Join(executor.dataDir, "user", "attachments", "session")
				require.NoError(t, os.MkdirAll(dir, 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "image.png"), []byte("image bytes"), 0o644))
				req.Attachments = []model.MessageAttachmentRef{{ID: "image", Filename: "shot.png", MIME: "image/png"}}
			}
			startFormatTurn(t, executor, req)
			durable, err := MessagesToAgentMessages(store.rows, nil)
			require.NoError(t, err)
			live := recorder.messages[len(recorder.messages)-1]
			assert.NotContains(t, live.Content, "artifact_output_preference")
			anchor := agent.Message{Role: "user", Content: "anchor"}
			summary := agent.Message{Role: "user", Content: agent.FrameCompactedSummary("checkpoint")}
			source := append([]agent.Message{anchor}, durable...)
			projected := []agent.Message{anchor, summary}
			if !tc.summarized {
				projected = append(projected, durable[0])
			}
			projected = append(projected, durable[1])
			got := agent.ApplyLiveOverlay(source, projected, []agent.Message{live})
			require.Len(t, got, 4, "runtime instructions must replace the current stored row, not duplicate or reorder it")
			assert.Equal(t, anchor, got[0])
			assert.Equal(t, summary, got[1])
			assert.Equal(t, live.Content, got[2].Content)
			assert.Equal(t, live.Images, got[2].Images)
			assert.Equal(t, "answer", got[3].Content)
		})
	}
}

func TestExecutor_OutputFormatCompactionMissingImages(t *testing.T) {
	executor, store, recorder := newExecutorFormatEnv(t)
	startFormatTurn(t, executor, &Request{
		SessionID: "session", UserID: "user", RunID: "run", Content: strings.Repeat("x", 3000),
		OutputFormat: "pdf", UserMsgTime: time.Now(),
		Attachments: []model.MessageAttachmentRef{
			{ID: "missing-a", Filename: strings.Repeat("a", 251) + ".png", MIME: "image/png"},
			{ID: "missing-b", Filename: strings.Repeat("b", 251) + ".png", MIME: "image/png"},
		},
	})
	durable, err := MessagesToAgentMessages(store.rows, nil)
	require.NoError(t, err)
	anchor := agent.Message{Role: "user", Content: "anchor"}
	summary := agent.Message{Role: "user", Content: agent.FrameCompactedSummary("checkpoint")}
	source := append([]agent.Message{anchor}, durable...)
	projected := []agent.Message{anchor, summary, durable[1]}
	live := recorder.messages[0]
	got := agent.ApplyLiveOverlay(source, projected, []agent.Message{live})
	require.Len(t, got, 4)
	assert.Equal(t, "answer", got[3].Content)
	assert.Contains(t, got[2].Content, "truncated for replay", "fixture must exercise bounded replay")
	assert.NotContains(t, got[2].Content, "artifact_output_preference")
}

func TestExecutor_OutputFormatDoesNotChangeRealUserRequestShape(t *testing.T) {
	executor, _, recorder := newExecutorFormatEnv(t)
	startFormatTurn(t, executor, &Request{
		SessionID: "session", UserID: "user", RunID: "run", Content: "report", OutputFormat: "xlsx",
		UserMsgTime: time.Now(),
	})
	plain := []agent.Message{{Role: "user", Content: "report"}}
	const system = "answer the user"
	tools := []byte(`[{"type":"function","function":{"name":"write_file"}}]`)
	plainEstimate := agent.EstimateRenderedRequest(system, plain, tools)
	liveEstimate := agent.EstimateRenderedRequest(system, recorder.messages, tools)
	assert.Equal(t, plainEstimate.Tokens, liveEstimate.Tokens)
	assert.Equal(t, agent.ArtifactOutputPreference{Format: "xlsx", Extension: ".xlsx"}, recorder.preference)
}
